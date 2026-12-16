package controllertest_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmc/fuzztape-ext/controllertest"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var (
	demo   = types.NamespacedName{Namespace: "default", Name: "demo"}
	errBad = errors.New("bad write")
)

func configMap(name string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name}}
}

// hookOptions returns Options for a ConfigMap target demo, with a Foo demo
// that has a status subresource.
func hookOptions() controllertest.Options {
	return controllertest.Options{
		Scheme:        newFooScheme(),
		StatusObjects: []client.Object{&Foo{}},
		InitialObjects: []client.Object{
			configMap("demo"),
			&Foo{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "demo"}},
		},
		Target:            demo,
		NewTarget:         func() client.Object { return &corev1.ConfigMap{} },
		MaxConvergeRounds: 3,
	}
}

// runCalls runs sched with a reconciler that calls f with the 1-based
// number of each Reconcile call, and returns the outcome and the clock.
func runCalls(sched controllertest.Schedule, opts controllertest.Options, f func(ctx context.Context, c client.Client, call int) (reconcile.Result, error)) (controllertest.Outcome, *controllertest.Clock) {
	var clk *controllertest.Clock
	out := controllertest.Run(context.Background(), func(c client.Client, k *controllertest.Clock) reconcile.Reconciler {
		clk = k
		call := 0
		return reconcile.Func(func(ctx context.Context, _ reconcile.Request) (reconcile.Result, error) {
			call++
			return f(ctx, c, call)
		})
	}, sched, opts)
	return out, clk
}

func steps(ss ...controllertest.Step) controllertest.Schedule {
	return controllertest.Schedule{Steps: ss}
}

var (
	fresh = controllertest.Step{Kind: controllertest.KindReconcile, Target: demo}
	stale = controllertest.Step{Kind: controllertest.KindReconcile, Target: demo, Stale: true}
)

// setMode writes mode to the target's data.
func setMode(ctx context.Context, c client.Client, mode string) error {
	var cm corev1.ConfigMap
	if err := c.Get(ctx, demo, &cm); err != nil {
		return err
	}
	cm.Data = map[string]string{"mode": mode}
	return c.Update(ctx, &cm)
}

func TestCheckWriteTransient(t *testing.T) {
	opts := hookOptions()
	var seen []string
	opts.CheckWrite = func(ctx context.Context, live client.Reader) error {
		var cm corev1.ConfigMap
		if err := live.Get(ctx, demo, &cm); err != nil {
			return err
		}
		mode := cm.Data["mode"]
		seen = append(seen, mode)
		if strings.HasPrefix(mode, "bad") {
			return fmt.Errorf("%w: %s", errBad, mode)
		}
		return nil
	}
	var writeErrs []error
	out, _ := runCalls(steps(), opts, func(ctx context.Context, c client.Client, call int) (reconcile.Result, error) {
		if call == 1 {
			for _, m := range []string{"bad1", "bad2", "ok"} {
				writeErrs = append(writeErrs, setMode(ctx, c, m))
			}
		}
		return reconcile.Result{}, nil
	})
	if !errors.Is(out.Err, errBad) || !strings.HasSuffix(out.Err.Error(), "bad1") {
		t.Fatalf("Err = %v, want the first failure (bad1)", out.Err)
	}
	if msg := out.Err.Error(); !strings.HasPrefix(msg, "controllertest: ") || !strings.Contains(msg, "converge") {
		t.Errorf("Err = %q, want controllertest: prefix and phase", msg)
	}
	if got := strings.Join(seen, ","); got != "bad1,bad2,ok" {
		t.Errorf("check saw %s, want bad1,bad2,ok", got)
	}
	if err := errors.Join(writeErrs...); err != nil || len(writeErrs) != 3 {
		t.Errorf("writes returned %v (%d writes), want nil (3 writes)", err, len(writeErrs))
	}
	if len(out.Trace) != 1 || out.Reconciles != 1 {
		t.Fatalf("Trace = %+v, Reconciles = %d, want one reconcile", out.Trace, out.Reconciles)
	}
	if e := out.Trace[0]; e.Phase != "converge" || e.ReconcileErr != nil || e.Writes != 3 {
		t.Errorf("trace entry = %+v, want converge, nil error, 3 writes", e)
	}
}

func TestCheckWriteCalls(t *testing.T) {
	foo := func(ctx context.Context, c client.Client) (*Foo, client.Patch, error) {
		var f Foo
		err := c.Get(ctx, demo, &f)
		return &f, client.MergeFrom(f.DeepCopyObject().(*Foo)), err
	}
	tests := []struct {
		name     string
		sched    controllertest.Schedule
		write    func(ctx context.Context, c client.Client) error
		checked  bool
		notFound bool
	}{
		{name: "create", checked: true, write: func(ctx context.Context, c client.Client) error {
			return c.Create(ctx, configMap("other"))
		}},
		{name: "update", checked: true, write: func(ctx context.Context, c client.Client) error {
			return setMode(ctx, c, "x")
		}},
		{name: "patch", checked: true, write: func(ctx context.Context, c client.Client) error {
			cm := configMap("demo")
			return c.Patch(ctx, cm, client.RawPatch(types.MergePatchType, []byte(`{"data":{"mode":"x"}}`)))
		}},
		{name: "delete", checked: true, notFound: true, write: func(ctx context.Context, c client.Client) error {
			return c.Delete(ctx, configMap("demo"))
		}},
		{name: "status-update", checked: true, write: func(ctx context.Context, c client.Client) error {
			f, _, err := foo(ctx, c)
			if err != nil {
				return err
			}
			f.Status.ReadyReplicas = 1
			return c.Status().Update(ctx, f)
		}},
		{name: "status-patch", checked: true, write: func(ctx context.Context, c client.Client) error {
			f, p, err := foo(ctx, c)
			if err != nil {
				return err
			}
			f.Status.ReadyReplicas = 2
			return c.Status().Patch(ctx, f, p)
		}},
		{name: "create-exists", write: func(ctx context.Context, c client.Client) error {
			return c.Create(ctx, configMap("demo"))
		}},
		{name: "update-missing", write: func(ctx context.Context, c client.Client) error {
			return c.Update(ctx, configMap("missing"))
		}},
		{name: "patch-missing", write: func(ctx context.Context, c client.Client) error {
			return c.Patch(ctx, configMap("missing"), client.RawPatch(types.MergePatchType, []byte(`{}`)))
		}},
		{name: "delete-missing", write: func(ctx context.Context, c client.Client) error {
			return c.Delete(ctx, configMap("missing"))
		}},
		{name: "status-update-missing", write: func(ctx context.Context, c client.Client) error {
			return c.Status().Update(ctx, &Foo{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "missing"}})
		}},
		{
			name: "create-faulted",
			sched: controllertest.Schedule{
				Steps:  []controllertest.Step{fresh},
				Faults: []controllertest.Fault{{Op: controllertest.OpCreate, Kind: controllertest.FaultTransient}},
			},
			write: func(ctx context.Context, c client.Client) error {
				return c.Create(ctx, configMap("other"))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := hookOptions()
			calls := 0
			opts.CheckWrite = func(ctx context.Context, live client.Reader) error {
				calls++
				if err := live.Get(ctx, demo, &corev1.ConfigMap{}); err != nil {
					return err
				}
				return errBad
			}
			var writeErr error
			out, _ := runCalls(tt.sched, opts, func(ctx context.Context, c client.Client, call int) (reconcile.Result, error) {
				if call == 1 {
					writeErr = tt.write(ctx, c)
				}
				return reconcile.Result{}, nil
			})
			if (writeErr == nil) != tt.checked {
				t.Fatalf("write returned %v", writeErr)
			}
			if !tt.checked {
				if out.Err != nil || calls != 0 {
					t.Errorf("Err = %v, %d check calls, want nil, 0", out.Err, calls)
				}
				return
			}
			if calls != 1 {
				t.Errorf("%d check calls, want 1", calls)
			}
			if tt.notFound && !apierrors.IsNotFound(out.Err) || !tt.notFound && !errors.Is(out.Err, errBad) {
				t.Errorf("Err = %v, want check failure (NotFound %v)", out.Err, tt.notFound)
			}
		})
	}
}

func TestCheckWriteNotInReconcile(t *testing.T) {
	opts := hookOptions()
	opts.Apply = func(ctx context.Context, live client.Client, _ controllertest.Step) error {
		return live.Create(ctx, configMap("applied"))
	}
	calls := 0
	opts.CheckWrite = func(context.Context, client.Reader) error {
		calls++
		return errBad
	}
	sched := steps(fresh, controllertest.Step{Kind: controllertest.KindApply, Action: "create"},
		controllertest.Step{Kind: controllertest.KindDelete, Target: demo})
	out, _ := runCalls(sched, opts, func(context.Context, client.Client, int) (reconcile.Result, error) {
		return reconcile.Result{}, nil
	})
	if out.Err != nil || calls != 0 {
		t.Errorf("Err = %v, %d check calls, want nil, 0", out.Err, calls)
	}
}

func TestCheckWritePhases(t *testing.T) {
	tests := []struct {
		phase   string
		sched   controllertest.Schedule
		writeOn int
		first   reconcile.Result
	}{
		{"step", steps(fresh), 1, reconcile.Result{}},
		{"converge", steps(fresh), 2, reconcile.Result{Requeue: true}},
		{"idempotency", steps(), 2, reconcile.Result{}},
	}
	for _, tt := range tests {
		t.Run(tt.phase, func(t *testing.T) {
			opts := hookOptions()
			opts.CheckWrite = func(context.Context, client.Reader) error { return errBad }
			out, _ := runCalls(tt.sched, opts, func(ctx context.Context, c client.Client, call int) (reconcile.Result, error) {
				switch call {
				case tt.writeOn:
					// The check failure takes precedence over the error.
					return reconcile.Result{}, errors.Join(c.Create(ctx, configMap("w")), errors.New("reconcile failed"))
				case 1:
					return tt.first, nil
				}
				return reconcile.Result{}, nil
			})
			if !errors.Is(out.Err, errBad) || !strings.Contains(out.Err.Error(), tt.phase) {
				t.Fatalf("Err = %v, want check failure in %s", out.Err, tt.phase)
			}
			last := out.Trace[len(out.Trace)-1]
			if out.Reconciles != tt.writeOn || last.Phase != tt.phase || last.ReconcileErr == nil {
				t.Errorf("Reconciles = %d, last = %+v, want %d, %s with its error", out.Reconciles, last, tt.writeOn, tt.phase)
			}
		})
	}
}

func TestCheckWriteReadsLive(t *testing.T) {
	// The check's reads take no scheduled faults and ignore the stale cache.
	for _, st := range []controllertest.Step{fresh, stale} {
		t.Run(fmt.Sprintf("stale=%v", st.Stale), func(t *testing.T) {
			opts := hookOptions()
			opts.WatchedLists = []func() client.ObjectList{func() client.ObjectList { return &corev1.ConfigMapList{} }}
			var checkErrs []error
			opts.CheckWrite = func(ctx context.Context, live client.Reader) error {
				checkErrs = append(checkErrs, live.Get(ctx, types.NamespacedName{Namespace: "default", Name: "b"}, &corev1.ConfigMap{}))
				if len(checkErrs) == 2 {
					return errBad
				}
				return nil
			}
			sched := controllertest.Schedule{
				Steps: []controllertest.Step{st},
				Faults: []controllertest.Fault{
					{Op: controllertest.OpCreate, Kind: controllertest.FaultTransient},
					{Op: controllertest.OpGet, Kind: controllertest.FaultNotFound},
				},
			}
			var errs []error
			out, _ := runCalls(sched, opts, func(ctx context.Context, c client.Client, _ int) (reconcile.Result, error) {
				errs = append(errs, c.Create(ctx, configMap("a")), c.Create(ctx, configMap("b")))
				errs = append(errs, c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "b"}, &corev1.ConfigMap{}))
				errs = append(errs, c.Create(ctx, configMap("c")))
				return reconcile.Result{}, nil
			})
			// The Get fault reaches a fresh reconciler; a stale one reads
			// the snapshot, which lacks b.
			if !apierrors.IsInternalError(errs[0]) || errs[1] != nil || !apierrors.IsNotFound(errs[2]) || errs[3] != nil {
				t.Errorf("reconciler saw %v", errs)
			}
			if err := errors.Join(checkErrs...); err != nil || len(checkErrs) != 2 {
				t.Errorf("check reads = %v, want 2 successful", checkErrs)
			}
			wantFaults := 2
			if st.Stale {
				wantFaults = 1
			}
			if !errors.Is(out.Err, errBad) || out.FaultsInjected != wantFaults || out.Trace[0].Writes != 3 {
				t.Errorf("Err = %v, FaultsInjected = %d, Writes = %d, want check failure, %d, 3", out.Err, out.FaultsInjected, out.Trace[0].Writes, wantFaults)
			}
		})
	}
}

func TestCheckWriteConcurrent(t *testing.T) {
	const writers = 8
	opts := hookOptions()
	var calls, inflight, overlaps atomic.Int32
	opts.CheckWrite = func(ctx context.Context, live client.Reader) error {
		if inflight.Add(1) > 1 {
			overlaps.Add(1)
		}
		defer inflight.Add(-1)
		calls.Add(1)
		time.Sleep(100 * time.Microsecond)
		return errors.Join(live.List(ctx, &corev1.ConfigMapList{}), errBad)
	}
	out, _ := runCalls(steps(), opts, func(ctx context.Context, c client.Client, _ int) (reconcile.Result, error) {
		var wg sync.WaitGroup
		errs := make([]error, writers)
		for i := range writers {
			wg.Go(func() { errs[i] = c.Create(ctx, configMap(fmt.Sprint("c", i))) })
		}
		wg.Wait()
		return reconcile.Result{}, errors.Join(errs...)
	})
	if calls.Load() != writers || overlaps.Load() != 0 {
		t.Errorf("%d check calls, %d overlapping, want %d, 0", calls.Load(), overlaps.Load(), writers)
	}
	if !errors.Is(out.Err, errBad) || out.Trace[0].Writes != writers || out.Trace[0].ReconcileErr != nil {
		t.Errorf("Err = %v, Trace[0] = %+v, want check failure after %d writes", out.Err, out.Trace[0], writers)
	}
}

var (
	always = func(int) bool { return true }
	first  = func(call int) bool { return call == 1 }
	second = func(call int) bool { return call == 2 }
)

func TestPollInterval(t *testing.T) {
	const d = 4 * time.Second
	poll := reconcile.Result{RequeueAfter: d}
	tests := []struct {
		name     string
		interval time.Duration
		sched    controllertest.Schedule
		results  []reconcile.Result // per call, last repeats
		errOn    func(call int) bool
		writeOn  func(call int) bool
		wantErr  string // prefix; "" means nil
		rounds   int
		advance  time.Duration // of the clock
	}{
		{name: "unset", results: []reconcile.Result{poll}, wantErr: "controllertest: did not converge within 3 rounds", rounds: 3, advance: 3 * d},
		{name: "unset-idempotency", results: []reconcile.Result{{}, poll}, wantErr: "controllertest: idempotency reconcile requested requeue", rounds: 1},
		{name: "unset-idempotency-requeue", results: []reconcile.Result{{}, {Requeue: true}}, wantErr: "controllertest: idempotency reconcile requested requeue", rounds: 1},
		{name: "unset-idempotency-error", results: []reconcile.Result{{}}, errOn: second, wantErr: "controllertest: idempotency reconcile error", rounds: 1},
		{name: "unset-idempotency-requeue-writes", results: []reconcile.Result{{}, poll}, writeOn: second, wantErr: "controllertest: idempotency reconcile requested requeue", rounds: 1},
		{name: "no-steps", interval: d, results: []reconcile.Result{poll}, rounds: 1},
		{name: "fresh-step", interval: d, sched: steps(fresh), results: []reconcile.Result{poll}, rounds: 0},
		{name: "stale-step", interval: d, sched: steps(stale), results: []reconcile.Result{poll}, rounds: 1},
		{name: "step-error", interval: d, sched: steps(fresh), results: []reconcile.Result{poll}, errOn: first, rounds: 1},
		{name: "step-requeue", interval: d, sched: steps(fresh), results: []reconcile.Result{{Requeue: true, RequeueAfter: d}, poll}, rounds: 1},
		{name: "step-shorter", interval: d, sched: steps(fresh), results: []reconcile.Result{{RequeueAfter: d / 2}, poll}, rounds: 1},
		{name: "step-livelock", interval: d, sched: steps(fresh), results: []reconcile.Result{poll}, writeOn: always, wantErr: "controllertest: did not converge within 3 rounds", rounds: 3, advance: 3 * d},
		{name: "longer", interval: d, results: []reconcile.Result{{RequeueAfter: 2 * d}}, wantErr: "controllertest: did not converge", rounds: 3, advance: 6 * d},
		{name: "shorter", interval: d, results: []reconcile.Result{{RequeueAfter: d / 2}}, wantErr: "controllertest: did not converge", rounds: 3, advance: 3 * d / 2},
		{name: "error", interval: d, results: []reconcile.Result{poll}, errOn: always, wantErr: "controllertest: did not converge", rounds: 3, advance: 3 * d},
		{name: "requeue", interval: d, results: []reconcile.Result{{Requeue: true, RequeueAfter: d}}, wantErr: "controllertest: did not converge", rounds: 3, advance: 3 * d},
		{name: "livelock", interval: d, results: []reconcile.Result{poll}, writeOn: always, wantErr: "controllertest: did not converge within 3 rounds", rounds: 3, advance: 3 * d},
		{name: "idempotency-shorter", interval: d, results: []reconcile.Result{poll, {RequeueAfter: d / 2}}, wantErr: "controllertest: idempotency reconcile requested requeue", rounds: 1},
		{name: "idempotency-longer", interval: d, results: []reconcile.Result{poll, {RequeueAfter: 2 * d}}, wantErr: "controllertest: idempotency reconcile requested requeue", rounds: 1},
		{name: "idempotency-writes", interval: d, results: []reconcile.Result{poll}, writeOn: second, wantErr: "controllertest: idempotency violation: fixed-point reconcile performed 1 write(s)", rounds: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := hookOptions()
			opts.PollInterval = tt.interval
			out, clk := runCalls(tt.sched, opts, func(ctx context.Context, c client.Client, call int) (reconcile.Result, error) {
				if tt.writeOn != nil && tt.writeOn(call) {
					if err := c.Create(ctx, configMap(fmt.Sprint("w", call))); err != nil {
						return reconcile.Result{}, err
					}
				}
				var err error
				if tt.errOn != nil && tt.errOn(call) {
					err = errBad
				}
				return tt.results[min(call, len(tt.results))-1], err
			})
			if tt.wantErr == "" && out.Err != nil || tt.wantErr != "" && (out.Err == nil || !strings.HasPrefix(out.Err.Error(), tt.wantErr)) {
				t.Fatalf("Err = %v, want %q", out.Err, tt.wantErr)
			}
			if out.ConvergeRounds != tt.rounds || out.Reconciles > len(tt.sched.Steps)+tt.rounds+1 {
				t.Errorf("ConvergeRounds = %d, Reconciles = %d, want %d rounds", out.ConvergeRounds, out.Reconciles, tt.rounds)
			}
			if got := clk.Now().Sub(controllertest.NewClock(time.Time{}).Now()); got != tt.advance {
				t.Errorf("clock advanced %v, want %v", got, tt.advance)
			}
			if tt.wantErr != "" {
				return
			}
			if !out.Converged || !out.Idempotent {
				t.Errorf("Converged = %v, Idempotent = %v, want true, true", out.Converged, out.Idempotent)
			}
			for _, e := range out.Trace {
				if e.RequeueAfter != d && len(tt.results) == 1 {
					t.Errorf("trace entry %+v, want RequeueAfter %v", e, d)
				}
			}
		})
	}
}

// TestApplyErrorFaults pins Run's FaultsInjected of 0 on the Apply error
// return, which predates CheckWrite.
func TestApplyErrorFaults(t *testing.T) {
	opts := hookOptions()
	opts.Apply = func(context.Context, client.Client, controllertest.Step) error { return errBad }
	sched := controllertest.Schedule{
		Steps:  []controllertest.Step{fresh, {Kind: controllertest.KindApply, Action: "fail"}},
		Faults: []controllertest.Fault{{Op: controllertest.OpCreate, Kind: controllertest.FaultTransient}},
	}
	var createErr error
	out, _ := runCalls(sched, opts, func(ctx context.Context, c client.Client, _ int) (reconcile.Result, error) {
		createErr = c.Create(ctx, configMap("x"))
		return reconcile.Result{}, nil
	})
	if createErr == nil || !errors.Is(out.Err, errBad) || out.FaultsInjected != 0 {
		t.Errorf("Create = %v, Err = %v, FaultsInjected = %d, want fault, apply error, 0", createErr, out.Err, out.FaultsInjected)
	}
}
