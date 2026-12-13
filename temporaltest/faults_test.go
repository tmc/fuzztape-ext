package temporaltest_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape/exp/prop"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/temporaltest"
)

func idempotencyWorkflow(ctx workflow.Context, key string) error {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 5 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    50 * time.Millisecond,
			BackoffCoefficient: 1.0,
			MaximumAttempts:    5,
		},
	}
	actCtx := workflow.WithActivityOptions(ctx, ao)
	return workflow.ExecuteActivity(actCtx, "WriteLedger", key).Get(ctx, nil)
}

// TestActivityIdempotencyUnderRetry proves that SideEffectLog catches a
// non-idempotent activity when a post-write timeout triggers a retry, while an
// idempotent activity applies its side effect exactly once.
func TestActivityIdempotencyUnderRetry(t *testing.T) {
	if mode := os.Getenv("TEMPORALTEST_IDEM_CHILD"); mode != "" {
		t.Chdir(t.TempDir())
		idempotent := mode == "fixed"
		prop.Check(t, 40, func(ft *fuzztape.T) {
			n := 1 + ft.IntN(3) // 1..3 attempts
			fails := make([]bool, n)
			for i := range n - 1 {
				fails[i] = ft.Bool()
			}
			slog := temporaltest.NewSideEffectLog(fails)
			out := temporaltest.Run(idempotencyWorkflow, temporaltest.Schedule{}, temporaltest.Options{
				Args: []any{"order-1"},
				Setup: func(env *testsuite.TestWorkflowEnvironment) {
					env.RegisterActivityWithOptions(func(ctx context.Context, key string) error {
						return slog.Apply(key, idempotent)
					}, activity.RegisterOptions{Name: "WriteLedger"})
				},
			})
			if !out.Completed || out.Err != nil {
				ft.Fatalf("workflow failed: completed=%v err=%v", out.Completed, out.Err)
			}
			if got := slog.Count("order-1"); got != 1 {
				ft.Fatalf("duplicate side effect: count=%d attempts=%d fails=%v", got, slog.Attempts(), fails)
			}
		})
		return
	}

	// 1. Non-idempotent activity must fail under post-write retry fault.
	cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestActivityIdempotencyUnderRetry$", "-fuzztape.seed=1")
	cmd.Env = append(os.Environ(), "TEMPORALTEST_IDEM_CHILD=buggy")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "duplicate side effect:") {
		t.Fatalf("expected non-idempotent activity to fail with duplicate side effect (err=%v):\n%s", err, out)
	}

	// 2. Idempotent activity must pass all 40 cases with 0 false positives.
	cmd = exec.Command(os.Args[0], "-test.v", "-test.run=^TestActivityIdempotencyUnderRetry$", "-fuzztape.seed=1")
	cmd.Env = append(os.Environ(), "TEMPORALTEST_IDEM_CHILD=fixed")
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected idempotent activity to pass (err=%v):\n%s", err, out)
	}
}

func crashWorkflow(ctx workflow.Context, msg string) (string, error) {
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second}
	actCtx := workflow.WithActivityOptions(ctx, ao)
	if err := workflow.ExecuteActivity(actCtx, "Charge").Get(ctx, nil); err != nil {
		return "", err
	}
	if err := workflow.Sleep(ctx, 120*time.Millisecond); err != nil {
		return "", err
	}
	if err := workflow.ExecuteActivity(actCtx, "Ship").Get(ctx, nil); err != nil {
		return "", err
	}
	return "done:" + msg, nil
}

// TestWorkerCrashAndRestart draws the worker crash point from the fuzztape
// tape (spanning Charge, the 120ms timer, and Ship) and verifies that a
// restarted worker completes the workflow with the same result.
func TestWorkerCrashAndRestart(t *testing.T) {
	if os.Getenv("TEMPORAL_CLI") == "" {
		t.Skip("TEMPORAL_CLI not set; skipping live Layer 3 worker crash test")
	}
	ctx := context.Background()
	srv, err := temporaltest.StartDevServerFromEnv(ctx)
	if err != nil {
		t.Fatalf("StartDevServerFromEnv: %v", err)
	}
	defer func() { _ = srv.Stop() }()

	var crashPoints []time.Duration
	prop.Check(t, 6, func(ft *fuzztape.T) {
		crashAfter := time.Duration(1+ft.IntN(4)) * 40 * time.Millisecond // 40ms, 80ms, 120ms, 160ms
		restartAfter := time.Duration(1+ft.IntN(2)) * 20 * time.Millisecond
		crashPoints = append(crashPoints, crashAfter)

		var got string
		err := temporaltest.RunWithWorkerCrash(ctx, srv, crashWorkflow, temporaltest.Schedule{}, temporaltest.WorkerCrashOptions{
			Args: []any{"ok"},
			Activities: map[string]any{
				"Charge": actCharge,
				"Ship":   actShip,
			},
			CrashAfter:   crashAfter,
			RestartAfter: restartAfter,
		}, &got)
		if err != nil {
			ft.Fatalf("RunWithWorkerCrash(crash=%v restart=%v): %v", crashAfter, restartAfter, err)
		}
		if got != "done:ok" {
			ft.Fatalf("got %q, want %q (crash=%v)", got, "done:ok", crashAfter)
		}
	})
	t.Logf("CRASH_POINTS (%d cases): %s", len(crashPoints), fmt.Sprint(crashPoints))
}
