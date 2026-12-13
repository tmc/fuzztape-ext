package temporaltest_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmc/fuzztape/exp/prop"

	"go.temporal.io/sdk/workflow"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/temporaltest"
)

func TestStartDevServerFailsClosedWithoutCLI(t *testing.T) {
	if _, err := temporaltest.StartDevServer(context.Background(), ""); !errors.Is(err, temporaltest.ErrNoTemporalCLI) {
		t.Fatalf("StartDevServer(\"\") err = %v, want ErrNoTemporalCLI", err)
	}
	t.Setenv("TEMPORAL_CLI", "")
	if _, err := temporaltest.StartDevServerFromEnv(context.Background()); !errors.Is(err, temporaltest.ErrNoTemporalCLI) {
		t.Fatalf("StartDevServerFromEnv() err = %v, want ErrNoTemporalCLI", err)
	}
}

// Schedule-dependent versioning workflows:
//   - branchV1 waits up to 200ms for an addItem signal, then runs Ship.
//   - branchV2Broken is compatible whenever the timer fires first, but inserts
//     a Charge activity without workflow.GetVersion when addItem arrived before
//     the 200ms timer (causing an NDE only on those schedules).
//   - branchV2Fixed gates the Charge activity with workflow.GetVersion.
func branchV1(ctx workflow.Context) error {
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second}
	actCtx := workflow.WithActivityOptions(ctx, ao)

	sigCh := workflow.GetSignalChannel(ctx, "addItem")
	timerCtx, cancelTimer := workflow.WithCancel(ctx)
	timerFut := workflow.NewTimer(timerCtx, 200*time.Millisecond)
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(sigCh, func(c workflow.ReceiveChannel, more bool) {
		var item string
		c.Receive(ctx, &item)
		cancelTimer()
	})
	sel.AddFuture(timerFut, func(f workflow.Future) {})
	sel.Select(ctx)
	cancelTimer()

	return workflow.ExecuteActivity(actCtx, "Ship").Get(ctx, nil)
}

func branchV2Broken(ctx workflow.Context) error {
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second}
	actCtx := workflow.WithActivityOptions(ctx, ao)

	gotItem := false
	sigCh := workflow.GetSignalChannel(ctx, "addItem")
	timerCtx, cancelTimer := workflow.WithCancel(ctx)
	timerFut := workflow.NewTimer(timerCtx, 200*time.Millisecond)
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(sigCh, func(c workflow.ReceiveChannel, more bool) {
		var item string
		c.Receive(ctx, &item)
		gotItem = true
		cancelTimer()
	})
	sel.AddFuture(timerFut, func(f workflow.Future) {})
	sel.Select(ctx)
	cancelTimer()

	if gotItem {
		// Unversioned activity inserted only on the signal-before-timer path.
		if err := workflow.ExecuteActivity(actCtx, "Charge").Get(ctx, nil); err != nil {
			return err
		}
	}
	return workflow.ExecuteActivity(actCtx, "Ship").Get(ctx, nil)
}

func branchV2Fixed(ctx workflow.Context) error {
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second}
	actCtx := workflow.WithActivityOptions(ctx, ao)

	gotItem := false
	sigCh := workflow.GetSignalChannel(ctx, "addItem")
	timerCtx, cancelTimer := workflow.WithCancel(ctx)
	timerFut := workflow.NewTimer(timerCtx, 200*time.Millisecond)
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(sigCh, func(c workflow.ReceiveChannel, more bool) {
		var item string
		c.Receive(ctx, &item)
		gotItem = true
		cancelTimer()
	})
	sel.AddFuture(timerFut, func(f workflow.Future) {})
	sel.Select(ctx)
	cancelTimer()

	if gotItem {
		if workflow.GetVersion(ctx, "charge-on-item", workflow.DefaultVersion, 1) == 1 {
			if err := workflow.ExecuteActivity(actCtx, "Charge").Get(ctx, nil); err != nil {
				return err
			}
		}
	}
	return workflow.ExecuteActivity(actCtx, "Ship").Get(ctx, nil)
}

func replayBranchSpec() temporaltest.Spec {
	return temporaltest.Spec{
		MaxEvents: 3,
		MaxStep:   300 * time.Millisecond,
		Signals: []temporaltest.SignalSpec{
			{
				Name: "addItem",
				Arg: func(ft *fuzztape.T) any {
					return sagaItems[ft.IntN(len(sagaItems))]
				},
			},
		},
	}
}

func TestReplayCompatV1ToV2(t *testing.T) {
	if mode := os.Getenv("TEMPORALTEST_REPLAY_CHILD"); mode != "" {
		t.Chdir(t.TempDir())
		ctx := context.Background()
		srv, err := temporaltest.StartDevServerFromEnv(ctx)
		if err != nil {
			t.Fatalf("StartDevServerFromEnv: %v", err)
		}
		defer func() { _ = srv.Stop() }()

		opts := temporaltest.ReplayOptions{
			Activities: map[string]any{
				"Charge": actCharge,
				"Ship":   actShip,
			},
			DisableStickyCache: true,
		}

		v2 := any(branchV2Broken)
		iters := 16
		if mode == "fixed" {
			v2 = branchV2Fixed
			iters = 8
		}

		var total, clean, firstNDE atomic.Int64
		prop.Check(t, iters, func(ft *fuzztape.T) {
			sched := temporaltest.Draw(ft, replayBranchSpec())
			n := total.Add(1)
			if err := temporaltest.ReplayCompat(ctx, srv, branchV1, v2, sched, opts); err != nil {
				firstNDE.CompareAndSwap(0, n)
				ft.Fatalf("NDE on schedule:\n%s\nerr: %v", sched, err)
			}
			clean.Add(1)
		})
		t.Logf("REPLAY_STATS mode=%s total=%d clean=%d first_nde=%d", mode, total.Load(), clean.Load(), firstNDE.Load())
		return
	}

	if os.Getenv("TEMPORAL_CLI") == "" {
		t.Skip("TEMPORAL_CLI not set; skipping live Layer 2 replay compatibility test")
	}

	// 1. Verify schedule-dependent NDE: timer-first schedules replay cleanly,
	//    while fuzztape discovers and shrinks a signal-before-timer schedule.
	t.Run("broken_v2_drawn", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestReplayCompatV1ToV2$", "-fuzztape.seed=1")
		cmd.Env = append(os.Environ(), "TEMPORALTEST_REPLAY_CHILD=broken")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected broken v2 to fail on signal-before-timer schedule, but passed:\n%s", out)
		}
		s := string(out)
		if !strings.Contains(s, "NDE on schedule:") || !strings.Contains(s, "signal addItem(") {
			t.Fatalf("expected shrunk NDE with addItem signal, got:\n%s", s)
		}
		t.Logf("broken_v2_drawn output:\n%s", strings.TrimSpace(s))
	})

	// 2. Verify fixed v2 (with GetVersion) replays all drawn schedules cleanly.
	t.Run("fixed_v2_drawn", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestReplayCompatV1ToV2$", "-fuzztape.seed=1")
		cmd.Env = append(os.Environ(), "TEMPORALTEST_REPLAY_CHILD=fixed")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("expected fixed v2 to replay all drawn schedules cleanly (err=%v):\n%s", err, out)
		}
		t.Logf("fixed_v2_drawn output:\n%s", strings.TrimSpace(string(out)))
	})
}
