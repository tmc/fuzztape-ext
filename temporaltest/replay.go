package temporaltest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// ErrNoTemporalCLI is returned by [StartDevServer] and [StartDevServerFromEnv]
// when no local Temporal CLI path is provided. temporaltest never downloads
// the CLI automatically.
var ErrNoTemporalCLI = errors.New("temporaltest: TEMPORAL_CLI not set (will not download)")

// DevServer wraps a local Temporal dev server started from an existing CLI
// binary for Layer 2 replay compatibility and Layer 3 fault tests.
type DevServer struct {
	srv *testsuite.DevServer
}

// StartDevServer starts a local Temporal dev server using the existing CLI
// binary at cliPath. It fails closed with [ErrNoTemporalCLI] if cliPath is
// empty so tests never download binaries over the network.
func StartDevServer(ctx context.Context, cliPath string) (*DevServer, error) {
	if cliPath == "" {
		return nil, ErrNoTemporalCLI
	}
	if _, err := os.Stat(cliPath); err != nil {
		return nil, fmt.Errorf("temporaltest: cli %q: %w", cliPath, err)
	}
	srv, err := testsuite.StartDevServer(ctx, testsuite.DevServerOptions{
		ExistingPath: cliPath,
		LogLevel:     "error",
	})
	if err != nil {
		return nil, fmt.Errorf("temporaltest: start dev server: %w", err)
	}
	return &DevServer{srv: srv}, nil
}

// StartDevServerFromEnv starts a local dev server using the path in the
// TEMPORAL_CLI environment variable, returning [ErrNoTemporalCLI] if unset.
func StartDevServerFromEnv(ctx context.Context) (*DevServer, error) {
	return StartDevServer(ctx, os.Getenv("TEMPORAL_CLI"))
}

// Client returns the Temporal SDK client connected to the dev server.
func (d *DevServer) Client() client.Client { return d.srv.Client() }

// Stop shuts down the dev server.
func (d *DevServer) Stop() error {
	if d == nil || d.srv == nil {
		return nil
	}
	return d.srv.Stop()
}

// ReplayOptions configures [ReplayCompat].
type ReplayOptions struct {
	WorkflowName       string         // shared registered name for v1 and v2; defaults to "temporaltest-wf"
	Args               []any          // arguments passed to v1
	Activities         map[string]any // activities registered on the v1 worker
	Timeout            time.Duration  // overall execution timeout; defaults to 15s
	DisableStickyCache bool           // sets worker sticky cache size to 0 during v1 execution
}

var taskQueueSeq atomic.Uint64

func nextTaskQueue(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), taskQueueSeq.Add(1))
}

// ReplayCompat runs workflow v1 on srv under sched, fetches its recorded event
// history, and replays that history against workflow v2 using
// [worker.WorkflowReplayer]. A non-determinism error indicates that deploying
// v2 would break in-flight v1 executions.
func ReplayCompat(ctx context.Context, srv *DevServer, v1, v2 any, sched Schedule, opts ReplayOptions) error {
	if srv == nil || srv.srv == nil {
		return errors.New("temporaltest: nil DevServer")
	}
	wfName := opts.WorkflowName
	if wfName == "" {
		wfName = "temporaltest-wf"
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if opts.DisableStickyCache {
		worker.SetStickyWorkflowCacheSize(0)
	}

	tq := nextTaskQueue("temporaltest-replay")
	c := srv.Client()
	w := worker.New(c, tq, worker.Options{})
	w.RegisterWorkflowWithOptions(v1, workflow.RegisterOptions{Name: wfName})
	for name, fn := range opts.Activities {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	if err := w.Start(); err != nil {
		return fmt.Errorf("temporaltest: start worker: %w", err)
	}
	defer w.Stop()

	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		TaskQueue: tq,
	}, wfName, opts.Args...)
	if err != nil {
		return fmt.Errorf("temporaltest: start workflow: %w", err)
	}

	injectEventsLive(ctx, c, run.GetID(), run.GetRunID(), sched.Events)

	// Wait for v1 execution to finish (error or success; history is still recorded).
	_ = run.Get(ctx, nil)

	hist, err := fetchHistory(ctx, c, run.GetID(), run.GetRunID())
	if err != nil {
		return fmt.Errorf("temporaltest: fetch history: %w", err)
	}

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(v2, workflow.RegisterOptions{Name: wfName})
	if err := replayer.ReplayWorkflowHistory(noopLogger{}, hist); err != nil {
		return fmt.Errorf("temporaltest: replay v2: %w", err)
	}
	return nil
}

func injectEventsLive(ctx context.Context, c client.Client, wfID, runID string, events []Event) {
	var prev time.Duration
	for _, ev := range events {
		if wait := ev.At - prev; wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		prev = ev.At
		switch ev.Kind {
		case KindSignal:
			_ = c.SignalWorkflow(ctx, wfID, runID, ev.Name, ev.Arg)
		case KindCancel:
			_ = c.CancelWorkflow(ctx, wfID, runID)
		case KindQuery:
			if ev.Arg != nil {
				_, _ = c.QueryWorkflow(ctx, wfID, runID, ev.Name, ev.Arg)
			} else {
				_, _ = c.QueryWorkflow(ctx, wfID, runID, ev.Name)
			}
		case KindUpdate:
			uopts := client.UpdateWorkflowOptions{
				WorkflowID:   wfID,
				RunID:        runID,
				UpdateName:   ev.Name,
				WaitForStage: client.WorkflowUpdateStageAccepted,
			}
			if ev.Arg != nil {
				uopts.Args = []any{ev.Arg}
			}
			_, _ = c.UpdateWorkflow(ctx, uopts)
		}
	}
}

func fetchHistory(ctx context.Context, c client.Client, wfID, runID string) (*historypb.History, error) {
	iter := c.GetWorkflowHistory(ctx, wfID, runID, false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	var events []*historypb.HistoryEvent
	for iter.HasNext() {
		ev, err := iter.Next()
		if err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return &historypb.History{Events: events}, nil
}
