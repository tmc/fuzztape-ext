package temporaltest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// WorkerCrashOptions configures [RunWithWorkerCrash].
type WorkerCrashOptions struct {
	WorkflowName string         // optional registered workflow name
	Args         []any          // arguments passed to wf
	Activities   map[string]any // activities registered on both workers
	CrashAfter   time.Duration  // how long worker 1 runs before stopping; defaults to 50ms
	RestartAfter time.Duration  // downtime before worker 2 starts; defaults to 20ms
	Timeout      time.Duration  // overall timeout; defaults to 15s
}

// RunWithWorkerCrash executes wf on srv, stops the first worker after
// opts.CrashAfter to simulate a mid-workflow worker crash, starts a fresh
// worker after opts.RestartAfter on the same task queue, and decodes the
// completed workflow result into dst (if non-nil).
func RunWithWorkerCrash(ctx context.Context, srv *DevServer, wf any, sched Schedule, opts WorkerCrashOptions, dst any) error {
	if srv == nil || srv.srv == nil {
		return errors.New("temporaltest: nil DevServer")
	}
	wfName := opts.WorkflowName
	if wfName == "" {
		wfName = "temporaltest-crash-wf"
	}
	crashAfter := opts.CrashAfter
	if crashAfter <= 0 {
		crashAfter = 50 * time.Millisecond
	}
	restartAfter := opts.RestartAfter
	if restartAfter <= 0 {
		restartAfter = 20 * time.Millisecond
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tq := nextTaskQueue("temporaltest-crash")
	c := srv.Client()

	newWorker := func() worker.Worker {
		w := worker.New(c, tq, worker.Options{})
		w.RegisterWorkflowWithOptions(wf, workflow.RegisterOptions{Name: wfName})
		for name, fn := range opts.Activities {
			w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
		}
		return w
	}

	w1 := newWorker()
	if err := w1.Start(); err != nil {
		return fmt.Errorf("temporaltest: start worker 1: %w", err)
	}

	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		TaskQueue: tq,
	}, wfName, opts.Args...)
	if err != nil {
		w1.Stop()
		return fmt.Errorf("temporaltest: start workflow: %w", err)
	}

	go injectEventsLive(ctx, c, run.GetID(), run.GetRunID(), sched.Events)

	select {
	case <-ctx.Done():
		w1.Stop()
		return ctx.Err()
	case <-time.After(crashAfter):
	}
	w1.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(restartAfter):
	}

	w2 := newWorker()
	if err := w2.Start(); err != nil {
		return fmt.Errorf("temporaltest: start worker 2: %w", err)
	}
	defer w2.Stop()

	return run.Get(ctx, dst)
}

// SideEffectLog tracks activity side effects across retries and can inject
// post-write retryable errors (simulating an activity that commits a side
// effect and then times out before reporting completion to Temporal).
type SideEffectLog struct {
	mu           sync.Mutex
	failAfterRun []bool // per-attempt: true means return retryable error AFTER recording effect
	attempts     int
	effects      map[string]int
}

// NewSideEffectLog creates a [SideEffectLog] where attempt i fails after
// recording its side effect whenever failAfterRun[i] is true.
func NewSideEffectLog(failAfterRun []bool) *SideEffectLog {
	cp := append([]bool(nil), failAfterRun...)
	return &SideEffectLog{
		failAfterRun: cp,
		effects:      make(map[string]int),
	}
}

// Apply records one side effect for key (unless already applied when
// idempotent is true) and returns a retryable Temporal application error if
// this attempt was scheduled to fail after the side effect.
func (l *SideEffectLog) Apply(key string, idempotent bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	attempt := l.attempts
	l.attempts++
	if !idempotent || l.effects[key] == 0 {
		l.effects[key]++
	}
	if attempt < len(l.failAfterRun) && l.failAfterRun[attempt] {
		return temporal.NewApplicationError("simulated post-write timeout", "PostWriteTimeout")
	}
	return nil
}

// Count returns how many times a side effect was applied for key.
func (l *SideEffectLog) Count(key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.effects[key]
}

// Attempts returns the total number of Apply calls observed.
func (l *SideEffectLog) Attempts() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.attempts
}
