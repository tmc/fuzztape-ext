package temporaltest_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"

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

// Layer 2 proving workflows: v1 sleeps then runs Ship; v2_broken inserts Charge
// before the timer without workflow.GetVersion (causing an NDE on replay);
// v2_fixed gates Charge with workflow.GetVersion.
func versionedV1(ctx workflow.Context) error {
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second}
	actCtx := workflow.WithActivityOptions(ctx, ao)
	if err := workflow.Sleep(ctx, 50*time.Millisecond); err != nil {
		return err
	}
	return workflow.ExecuteActivity(actCtx, "Ship").Get(ctx, nil)
}

func versionedV2Broken(ctx workflow.Context) error {
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second}
	actCtx := workflow.WithActivityOptions(ctx, ao)
	// Inserting an activity before the existing timer without GetVersion causes NDE.
	if err := workflow.ExecuteActivity(actCtx, "Charge").Get(ctx, nil); err != nil {
		return err
	}
	if err := workflow.Sleep(ctx, 50*time.Millisecond); err != nil {
		return err
	}
	return workflow.ExecuteActivity(actCtx, "Ship").Get(ctx, nil)
}

func versionedV2Fixed(ctx workflow.Context) error {
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second}
	actCtx := workflow.WithActivityOptions(ctx, ao)
	if workflow.GetVersion(ctx, "add-charge", workflow.DefaultVersion, 1) == 1 {
		if err := workflow.ExecuteActivity(actCtx, "Charge").Get(ctx, nil); err != nil {
			return err
		}
	}
	if err := workflow.Sleep(ctx, 50*time.Millisecond); err != nil {
		return err
	}
	return workflow.ExecuteActivity(actCtx, "Ship").Get(ctx, nil)
}

func TestReplayCompatV1ToV2(t *testing.T) {
	if os.Getenv("TEMPORAL_CLI") == "" {
		t.Skip("TEMPORAL_CLI not set; skipping live Layer 2 replay compatibility test")
	}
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

	if err := temporaltest.ReplayCompat(ctx, srv, versionedV1, versionedV2Broken, temporaltest.Schedule{}, opts); err == nil {
		t.Fatal("expected non-determinism error replaying v1 history on v2_broken, got nil")
	}
	if err := temporaltest.ReplayCompat(ctx, srv, versionedV1, versionedV2Fixed, temporaltest.Schedule{}, opts); err != nil {
		t.Fatalf("expected v2_fixed to replay v1 history cleanly, got: %v", err)
	}
}
