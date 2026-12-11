package controllertest

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// TraceEntry records one step or convergence round for LTL or diagnostic
// inspection.
type TraceEntry struct {
	Phase        string // "step", "converge", "idempotency"
	Kind         Kind
	Action       string
	Stale        bool
	ReconcileErr error
	Requeue      bool
	RequeueAfter time.Duration
	Writes       int
	Deleted      bool
	Finalizers   int
}

// Options configures [Run].
type Options struct {
	Scheme            *runtime.Scheme
	StatusObjects     []client.Object
	InitialObjects    []client.Object
	WatchedLists      []func() client.ObjectList // types snapshotted for stale cache
	Target            types.NamespacedName
	NewTarget         func() client.Object // empty parent object for delete/finalizer checks
	Apply             func(ctx context.Context, live client.Client, step Step) error
	MaxConvergeRounds int // default 20
	CheckModel        func(ctx context.Context, live client.Client) error
	SkipIdempotency   bool
}

// Outcome summarizes one execution of [Run].
type Outcome struct {
	Reconciles        int
	ConvergeRounds    int
	Converged         bool
	Idempotent        bool
	IdempotencyWrites int
	FaultsInjected    int
	Trace             []TraceEntry
	Live              client.Client
	Err               error
}

// Run executes sched deterministically against a controller-runtime fake
// client, calling Reconcile directly with no manager and no goroutines.
//
// After executing all scheduled steps, Run syncs the cache, disables injected
// faults, and reconciles until the controller settles within
// Options.MaxConvergeRounds (checking convergence), runs one extra Reconcile
// to verify zero writes at the fixed point (checking idempotency), verifies
// finalizer removal if the target was deleted, and runs Options.CheckModel.
func Run(ctx context.Context, newReconciler func(c client.Client, clk *Clock) reconcile.Reconciler, sched Schedule, opts Options) Outcome {
	maxRounds := opts.MaxConvergeRounds
	if maxRounds <= 0 {
		maxRounds = 20
	}
	fq := &faultQueue{
		queue: append([]Fault(nil), sched.Faults...),
	}
	// Build live client with initial objects (deep copied so schedules can be
	// re-run cleanly without mutating caller fixtures).
	initCopies := make([]client.Object, len(opts.InitialObjects))
	for i, o := range opts.InitialObjects {
		initCopies[i] = o.DeepCopyObject().(client.Object)
	}
	live := buildFakeClient(opts.Scheme, opts.StatusObjects, initCopies, fq)
	sc := &staleClient{
		live:   live,
		scheme: opts.Scheme,
		lists:  opts.WatchedLists,
		status: opts.StatusObjects,
	}
	if err := sc.syncSnapshot(ctx); err != nil {
		return Outcome{Live: live, Err: fmt.Errorf("controllertest: initial snapshot: %w", err)}
	}

	clk := NewClock(time.Time{})
	rec := newReconciler(sc, clk)
	var out Outcome
	out.Live = live

	target := opts.Target
	deleted := false
	// dirty tracks whether the workqueue has a pending reconcile (initial
	// object, external mutation, cache sync, or a reconcile that returned an
	// error/requeue). A reconcile returning (Result{}, nil) clears dirty,
	// matching real controller-runtime workqueue semantics so swallowed errors
	// (such as ignored 409 Conflicts) are not masked by a free extra reconcile.
	dirty := true

	snapshotTargetMeta := func() (isDeleted bool, finalizers int) {
		if opts.NewTarget == nil {
			return deleted, 0
		}
		obj := opts.NewTarget()
		if err := live.Get(ctx, target, obj); err != nil {
			return true, 0
		}
		return !obj.GetDeletionTimestamp().IsZero(), len(obj.GetFinalizers())
	}

	// Phase 1: execute the drawn schedule.
	for _, st := range sched.Steps {
		if st.Target != (types.NamespacedName{}) {
			target = st.Target
		}
		switch st.Kind {
		case KindApply:
			if opts.Apply == nil {
				continue
			}
			fq.enabled = false
			if err := opts.Apply(ctx, live, st); err != nil {
				out.Err = fmt.Errorf("controllertest: apply %s: %w", st.Action, err)
				return out
			}
			dirty = true
			isDel, fins := snapshotTargetMeta()
			out.Trace = append(out.Trace, TraceEntry{
				Phase: "step", Kind: st.Kind, Action: st.Action,
				Deleted: isDel, Finalizers: fins,
			})
		case KindDelete:
			if opts.NewTarget == nil {
				continue
			}
			fq.enabled = false
			obj := opts.NewTarget()
			if err := live.Get(ctx, target, obj); err == nil {
				if err := live.Delete(ctx, obj); err != nil && !apierrors.IsNotFound(err) {
					out.Err = fmt.Errorf("controllertest: delete %s: %w", target, err)
					return out
				}
				deleted = true
				dirty = true
			}
			isDel, fins := snapshotTargetMeta()
			out.Trace = append(out.Trace, TraceEntry{
				Phase: "step", Kind: st.Kind,
				Deleted: isDel, Finalizers: fins,
			})
		case KindSyncCache:
			fq.enabled = false
			if err := sc.syncSnapshot(ctx); err != nil {
				out.Err = fmt.Errorf("controllertest: sync cache: %w", err)
				return out
			}
			dirty = true
			isDel, fins := snapshotTargetMeta()
			out.Trace = append(out.Trace, TraceEntry{
				Phase: "step", Kind: st.Kind,
				Deleted: isDel, Finalizers: fins,
			})
		case KindAdvanceClock:
			clk.Advance(st.Delay)
			isDel, fins := snapshotTargetMeta()
			out.Trace = append(out.Trace, TraceEntry{
				Phase: "step", Kind: st.Kind,
				Deleted: isDel, Finalizers: fins,
			})
		case KindReconcile:
			sc.stale = st.Stale
			fq.resetWrites()
			fq.enabled = true
			res, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: target})
			fq.enabled = false
			writes := fq.resetWrites()
			out.Reconciles++
			dirty = err != nil || res.Requeue || res.RequeueAfter > 0
			isDel, fins := snapshotTargetMeta()
			out.Trace = append(out.Trace, TraceEntry{
				Phase: "step", Kind: st.Kind, Stale: st.Stale,
				ReconcileErr: err, Requeue: res.Requeue, RequeueAfter: res.RequeueAfter,
				Writes: writes, Deleted: isDel, Finalizers: fins,
			})
		}
	}

	// Phase 2: Convergence — sync cache, stop injecting faults, and drain
	// pending workqueue items until Reconcile returns no error, no requeue,
	// and no writes. If the controller already returned (Result{}, nil) with
	// no subsequent external events (dirty == false), do not grant a free
	// extra reconcile that would hide swallowed errors.
	sc.stale = false
	fq.enabled = false
	if err := sc.syncSnapshot(ctx); err != nil {
		out.Err = fmt.Errorf("controllertest: sync cache before converge: %w", err)
		return out
	}
	if !dirty {
		out.Converged = true
	} else {
		for round := 1; round <= maxRounds; round++ {
			fq.resetWrites()
			res, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: target})
			writes := fq.resetWrites()
			out.Reconciles++
			out.ConvergeRounds = round
			isDel, fins := snapshotTargetMeta()
			out.Trace = append(out.Trace, TraceEntry{
				Phase: "converge", Kind: KindReconcile,
				ReconcileErr: err, Requeue: res.Requeue, RequeueAfter: res.RequeueAfter,
				Writes: writes, Deleted: isDel, Finalizers: fins,
			})
			if res.RequeueAfter > 0 {
				clk.Advance(res.RequeueAfter)
			}
			if err == nil && !res.Requeue && res.RequeueAfter == 0 && writes == 0 {
				out.Converged = true
				break
			}
		}
	}
	out.FaultsInjected = fq.injected
	if !out.Converged {
		out.Err = fmt.Errorf("controllertest: did not converge within %d rounds", maxRounds)
		return out
	}

	// Phase 3: Deletion / finalizer check.
	if deleted && opts.NewTarget != nil {
		obj := opts.NewTarget()
		err := live.Get(ctx, target, obj)
		if err == nil {
			out.Err = fmt.Errorf("controllertest: deleted target %s still exists with finalizers %v", target, obj.GetFinalizers())
			return out
		}
		if !apierrors.IsNotFound(err) {
			out.Err = fmt.Errorf("controllertest: check deleted target: %w", err)
			return out
		}
	}

	// Phase 4: Idempotency — one more reconcile at the fixed point must make
	// zero writes and return no error/requeue.
	if !opts.SkipIdempotency {
		fq.resetWrites()
		res, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: target})
		writes := fq.resetWrites()
		out.Reconciles++
		out.IdempotencyWrites = writes
		isDel, fins := snapshotTargetMeta()
		out.Trace = append(out.Trace, TraceEntry{
			Phase: "idempotency", Kind: KindReconcile,
			ReconcileErr: err, Requeue: res.Requeue, RequeueAfter: res.RequeueAfter,
			Writes: writes, Deleted: isDel, Finalizers: fins,
		})
		if err != nil {
			out.Err = fmt.Errorf("controllertest: idempotency reconcile error: %w", err)
			return out
		}
		if res.Requeue || res.RequeueAfter > 0 {
			out.Err = fmt.Errorf("controllertest: idempotency reconcile requested requeue (%+v)", res)
			return out
		}
		if writes > 0 {
			out.Err = fmt.Errorf("controllertest: idempotency violation: fixed-point reconcile performed %d write(s)", writes)
			return out
		}
		out.Idempotent = true
	}

	// Phase 5: User model check.
	if opts.CheckModel != nil {
		if err := opts.CheckModel(ctx, live); err != nil {
			out.Err = fmt.Errorf("controllertest: model check: %w", err)
			return out
		}
	}

	return out
}

// Coalesced returns a copy of sched with all intermediate KindReconcile steps
// removed, leaving only external events and final convergence. Comparing the
// end state of Run(sched) vs Run(Coalesced(sched)) checks level-triggeredness.
func Coalesced(sched Schedule) Schedule {
	out := Schedule{
		Faults: append([]Fault(nil), sched.Faults...),
	}
	for _, st := range sched.Steps {
		if st.Kind == KindReconcile {
			continue
		}
		out.Steps = append(out.Steps, st)
	}
	return out
}
