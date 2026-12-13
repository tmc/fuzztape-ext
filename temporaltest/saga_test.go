package temporaltest_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape/exp/prop"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/temporaltest"
)

// --- Order Saga workflow + activities ---

type sagaConfig struct {
	FixLostSignal   bool
	FixCancelRefund bool
}

type orderResult struct {
	Items    []string
	Charged  bool
	Shipped  bool
	Refunded bool
}

func actCharge(ctx context.Context) error { return nil }
func actShip(ctx context.Context) error   { return nil }
func actRefund(ctx context.Context) error { return nil }

func orderSagaWorkflow(ctx workflow.Context, cfg sagaConfig) (orderResult, error) {
	var res orderResult
	_ = workflow.SetQueryHandler(ctx, "state", func() (orderResult, error) {
		return res, nil
	})

	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 5 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    200 * time.Millisecond,
			BackoffCoefficient: 1.0,
			MaximumAttempts:    3,
		},
	}
	actCtx := workflow.WithActivityOptions(ctx, ao)

	if err := workflow.ExecuteActivity(actCtx, "Charge").Get(ctx, nil); err != nil {
		return res, err
	}
	res.Charged = true

	// Wait 1s for addItem signals while allowing cancellation.
	sigCh := workflow.GetSignalChannel(ctx, "addItem")
	timerDone := false
	timerCtx, cancelTimer := workflow.WithCancel(ctx)
	timerFut := workflow.NewTimer(timerCtx, time.Second)
	for !timerDone && ctx.Err() == nil {
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(sigCh, func(c workflow.ReceiveChannel, more bool) {
			var item string
			c.Receive(ctx, &item)
			res.Items = append(res.Items, item)
		})
		sel.AddFuture(timerFut, func(f workflow.Future) {
			timerDone = true
		})
		sel.AddReceive(ctx.Done(), func(c workflow.ReceiveChannel, more bool) {
			cancelTimer()
			timerDone = true
		})
		sel.Select(ctx)
	}
	cancelTimer()

	// Drain any signals that arrived at the same instant as the timer.
	if cfg.FixLostSignal {
		for {
			var item string
			if !sigCh.ReceiveAsync(&item) {
				break
			}
			res.Items = append(res.Items, item)
		}
	}

	// If cancelled before shipping, compensate by refunding.
	if ctx.Err() != nil {
		refundCtx := actCtx
		if cfg.FixCancelRefund {
			discCtx, _ := workflow.NewDisconnectedContext(ctx)
			refundCtx = workflow.WithActivityOptions(discCtx, ao)
		}
		if err := workflow.ExecuteActivity(refundCtx, "Refund").Get(refundCtx, nil); err == nil {
			res.Refunded = true
		}
		return res, ctx.Err()
	}

	// Ship the order; if Ship fails or is cancelled during retry, refund.
	if err := workflow.ExecuteActivity(actCtx, "Ship").Get(ctx, nil); err != nil {
		refundCtx := actCtx
		if cfg.FixCancelRefund {
			discCtx, _ := workflow.NewDisconnectedContext(ctx)
			refundCtx = workflow.WithActivityOptions(discCtx, ao)
		}
		if rerr := workflow.ExecuteActivity(refundCtx, "Refund").Get(refundCtx, nil); rerr == nil {
			res.Refunded = true
		}
		return res, err
	}
	res.Shipped = true

	// Drain any addItem signals that arrived while Ship was running.
	if cfg.FixLostSignal {
		for {
			var item string
			if !sigCh.ReceiveAsync(&item) {
				break
			}
			res.Items = append(res.Items, item)
		}
	}
	return res, nil
}

// --- Schedule spec & oracle ---

var sagaItems = []string{"book", "pen", "mug"}

func sagaSpec() temporaltest.Spec {
	return temporaltest.Spec{
		MaxEvents:   6,
		MaxStep:     1200 * time.Millisecond,
		AllowCancel: true,
		Signals: []temporaltest.SignalSpec{
			{
				Name: "addItem",
				Arg: func(ft *fuzztape.T) any {
					return sagaItems[ft.IntN(len(sagaItems))]
				},
			},
		},
		Queries: []string{"state"},
		Activities: []temporaltest.ActivitySpec{
			{
				Name:     "Ship",
				MaxCalls: 3,
				Draw: func(ft *fuzztape.T) temporaltest.ActivityOutcome {
					switch ft.IntN(3) {
					case 0:
						return temporaltest.ActivityOutcome{}
					case 1:
						return temporaltest.ActivityOutcome{
							Err:   temporal.NewApplicationError("transient ship error", "Transient"),
							Delay: time.Duration(ft.IntN(500)) * time.Millisecond,
						}
					default:
						return temporaltest.ActivityOutcome{
							Delay: time.Duration(ft.IntN(600)) * time.Millisecond,
						}
					}
				},
			},
		},
	}
}

func checkSaga(ft *fuzztape.T, cfg sagaConfig) {
	sched := temporaltest.Draw(ft, sagaSpec())
	out := temporaltest.Run(orderSagaWorkflow, sched, temporaltest.Options{
		Args: []any{cfg},
		Activities: map[string]any{
			"Charge": actCharge,
			"Ship":   actShip,
			"Refund": actRefund,
		},
	})
	if !out.Completed {
		ft.Fatalf("workflow did not complete\n%s", sched)
	}

	// Count signals sent strictly before workflow completion (or before cancel).
	var cancelled bool
	for _, ev := range sched.Events {
		if ev.Kind == temporaltest.KindCancel {
			cancelled = true
		}
	}

	if out.Err != nil {
		// Workflow failed or was cancelled: if Charge ran and Ship did not succeed,
		// Refund must have been executed cleanly (compensation invariant).
		if out.Calls["Charge"] > 0 && out.Calls["Refund"] == 0 {
			ft.Fatalf("charged without refund on error/cancel (err=%v, calls=%v)\n%s", out.Err, out.Calls, sched)
		}
		return
	}

	var res orderResult
	if err := out.Decode(&res); err != nil {
		ft.Fatalf("decode result: %v\n%s", err, sched)
	}
	if !res.Charged || !res.Shipped {
		ft.Fatalf("completed without Charge+Ship: %+v\n%s", res, sched)
	}
	if res.Refunded {
		ft.Fatalf("refunded a shipped order: %+v\n%s", res, sched)
	}

	// Lost-signal oracle: any addItem sent before the workflow completed
	// (including while Ship was running or at the exact timer instant) must be
	// present in res.Items.
	var wantItems []string
	if !cancelled {
		for _, ev := range sched.Events {
			if ev.Kind == temporaltest.KindSignal && ev.Name == "addItem" && ev.At < out.Duration {
				wantItems = append(wantItems, ev.Arg.(string))
			}
		}
	}
	if len(res.Items) < len(wantItems) {
		ft.Fatalf("lost signal: got items=%v, expected at least %v (all signals < %v)\n%s", res.Items, wantItems, out.Duration, sched)
	}
}

var replayTokenRe = regexp.MustCompile(`-fuzztape\.replay=(ft1_[A-Za-z0-9_-]+)`)

func TestSagaProvingCase(t *testing.T) {
	if mode := os.Getenv("TEMPORALTEST_SAGA_CHILD"); mode != "" {
		t.Chdir(t.TempDir())
		var cfg sagaConfig
		switch mode {
		case "bug_lost_signal":
			cfg = sagaConfig{FixLostSignal: false, FixCancelRefund: true}
		case "bug_cancel_refund":
			cfg = sagaConfig{FixLostSignal: true, FixCancelRefund: false}
		case "fixed":
			cfg = sagaConfig{FixLostSignal: true, FixCancelRefund: true}
		default:
			t.Fatalf("unknown mode %q", mode)
		}
		iters := 100
		start := time.Now()
		prop.Check(t, iters, func(ft *fuzztape.T) {
			checkSaga(ft, cfg)
		})
		t.Logf("mode=%s iters=%d elapsed=%v (%.2fms/schedule)", mode, iters, time.Since(start), float64(time.Since(start).Milliseconds())/float64(iters))
		return
	}

	// 1. Buggy lost-signal variant must be caught and replay deterministically.
	for _, tc := range []struct {
		mode    string
		wantErr string
	}{
		{"bug_lost_signal", "lost signal:"},
		{"bug_cancel_refund", "charged without refund"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestSagaProvingCase$", "-fuzztape.seed=1")
			cmd.Env = append(os.Environ(), "TEMPORALTEST_SAGA_CHILD="+tc.mode)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("expected %s to fail, but it passed:\n%s", tc.mode, out)
			}
			if !strings.Contains(string(out), tc.wantErr) {
				t.Fatalf("expected %q in output, got:\n%s", tc.wantErr, out)
			}
			m := replayTokenRe.FindStringSubmatch(string(out))
			if len(m) < 2 {
				t.Fatalf("missing replay token in output:\n%s", out)
			}
			token := m[1]
			t.Logf("%s caught; replay token=%s", tc.mode, token)

			// Replay the token twice and verify deterministic reproduction.
			for i := range 2 {
				rcmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestSagaProvingCase$", "-fuzztape.replay="+token)
				rcmd.Env = append(os.Environ(), "TEMPORALTEST_SAGA_CHILD="+tc.mode)
				rout, rerr := rcmd.CombinedOutput()
				if rerr == nil || !strings.Contains(string(rout), tc.wantErr) {
					t.Fatalf("replay %d of %s failed to reproduce %q (err=%v):\n%s", i, tc.mode, tc.wantErr, rerr, rout)
				}
			}
		})
	}

	// 2. Fixed twin must pass 100 schedules with 0 false positives.
	t.Run("fixed", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestSagaProvingCase$", "-fuzztape.seed=1")
		cmd.Env = append(os.Environ(), "TEMPORALTEST_SAGA_CHILD=fixed")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixed twin failed (err=%v):\n%s", err, out)
		}
		t.Logf("fixed twin passed:\n%s", strings.TrimSpace(string(out)))
	})
}

func TestActivityErrorFallback(t *testing.T) {
	// Verify ActivityOutcome.String formats ok, err, and delay cleanly.
	o := temporaltest.ActivityOutcome{Err: errors.New("boom"), Delay: 100 * time.Millisecond}
	if got := o.String(); got != "err=boom delay=100ms" {
		t.Fatalf("ActivityOutcome.String() = %q", got)
	}
	if got := fmt.Sprint(temporaltest.KindSignal, temporaltest.KindUpdate, temporaltest.KindQuery, temporaltest.KindCancel); got != "signal update query cancel" {
		t.Fatalf("Kind.String() = %q", got)
	}
}
