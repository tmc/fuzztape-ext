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

	// CheckWrite, if non-nil, checks the live store after every write the
	// reconciler makes. Where CheckModel checks the end state once, CheckWrite
	// sees each intermediate state, so it catches a bad value that a later
	// write in the same Reconcile repairs.
	//
	// Run calls CheckWrite after each successful Create, Update, Patch or
	// Delete, and each successful subresource (such as status) Update or
	// Patch, made through the client Run passes to the reconciler while
	// Reconcile is running, in every phase. Other client calls (Apply,
	// DeleteAllOf, subresource Create and Apply) are not checked. Run does not
	// call CheckWrite for a write that fails or receives an injected fault, or
	// for writes made while no Reconcile is running (setup, [Options.Apply],
	// scheduled deletes). A write from a goroutine that outlives its Reconcile
	// may be checked during, and blamed on, a later Reconcile.
	//
	// The reader live reads the store directly: its reads do not consume
	// scheduled faults, never see the stale cache, and are not counted as
	// writes. It reflects the state the triggering write left, so when that
	// write deleted an object (or removed its last finalizer), Get for it
	// returns a NotFound error that CheckWrite must handle.
	//
	// Run serializes calls to CheckWrite, so it needs no locking of its own,
	// even when the reconciler writes from several goroutines. With
	// concurrent writers, the store may already hold later writes when a
	// check runs.
	//
	// An error from CheckWrite does not change what the write returns to the
	// reconciler, which finishes its Reconcile call. Run then records that
	// call in Trace and returns an Outcome whose Err wraps the first error,
	// without checking convergence, idempotency or the model.
	CheckWrite func(ctx context.Context, live client.Reader) error

	// PollInterval, if positive, declares the RequeueAfter delay with which
	// the reconciler schedules a routine resync. Run accepts a Reconcile call
	// as a poll only if it read fresh state (not a stale step), returned no
	// error, attempted no writes (faulted ones included), did not set Requeue,
	// and returned RequeueAfter equal to PollInterval. An accepted poll does
	// not leave the workqueue dirty in a step, ends convergence without
	// advancing the clock, and passes the requeue part of the idempotency
	// check. Trace keeps the RequeueAfter the reconciler returned.
	//
	// Any other result gets the usual handling, so a controller that writes
	// or fails on every call still does not converge. The one difference is
	// at the fixed point: an idempotency Reconcile that writes and returns
	// PollInterval is reported as a write violation, not as a requeue.
	// A controller stuck waiting (for example, on a missing dependency) that
	// returns the same delay looks like a poll; use CheckModel to require the
	// end state. Jittered delays are not recognized; wrap the reconciler to
	// normalize them.
	PollInterval time.Duration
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
// If Options.CheckWrite is set, Run also checks the live store after every
// write the reconciler makes and stops at the first failure. If
// Options.PollInterval is set, Run treats a no-op Reconcile that requeues
// after exactly that delay as settled rather than as pending work.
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
	var wc *writeCheck
	if opts.CheckWrite != nil {
		wc = &writeCheck{ctx: ctx, check: opts.CheckWrite}
	}
	live := buildFakeClient(opts.Scheme, opts.StatusObjects, initCopies, fq, wc)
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

	// reconcileOnce calls Reconcile with write checking on and returns its
	// result, the writes it attempted, its error, and the first write check
	// error.
	reconcileOnce := func() (res reconcile.Result, writes int, err, checkErr error) {
		fq.resetWrites()
		wc.begin()
		res, err = rec.Reconcile(ctx, reconcile.Request{NamespacedName: target})
		checkErr = wc.end()
		writes = fq.resetWrites()
		return res, writes, err, checkErr
	}
	// polled reports whether a Reconcile call is an accepted poll.
	polled := func(stale bool, res reconcile.Result, writes int, err error) bool {
		return opts.PollInterval > 0 && !stale && err == nil && writes == 0 &&
			!res.Requeue && res.RequeueAfter == opts.PollInterval
	}
	// checkFailed reports a write check failure in phase.
	checkFailed := func(phase string, err error) Outcome {
		out.FaultsInjected = fq.injected
		out.Err = fmt.Errorf("controllertest: write check in %s phase: %w", phase, err)
		return out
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
			fq.enabled = true
			res, writes, err, checkErr := reconcileOnce()
			fq.enabled = false
			out.Reconciles++
			dirty = !polled(st.Stale, res, writes, err) && (err != nil || res.Requeue || res.RequeueAfter > 0)
			isDel, fins := snapshotTargetMeta()
			out.Trace = append(out.Trace, TraceEntry{
				Phase: "step", Kind: st.Kind, Stale: st.Stale,
				ReconcileErr: err, Requeue: res.Requeue, RequeueAfter: res.RequeueAfter,
				Writes: writes, Deleted: isDel, Finalizers: fins,
			})
			if checkErr != nil {
				return checkFailed("step", checkErr)
			}
		}
	}

	// Phase 2: Convergence — sync cache, stop injecting faults, and drain
	// pending workqueue items until Reconcile returns no error, no requeue,
	// and no writes, or is an accepted poll. If the controller already
	// returned (Result{}, nil) or an accepted poll with no subsequent
	// external events (dirty == false), do not grant a free extra reconcile
	// that would hide swallowed errors.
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
			res, writes, err, checkErr := reconcileOnce()
			out.Reconciles++
			out.ConvergeRounds = round
			isDel, fins := snapshotTargetMeta()
			out.Trace = append(out.Trace, TraceEntry{
				Phase: "converge", Kind: KindReconcile,
				ReconcileErr: err, Requeue: res.Requeue, RequeueAfter: res.RequeueAfter,
				Writes: writes, Deleted: isDel, Finalizers: fins,
			})
			if checkErr != nil {
				return checkFailed("converge", checkErr)
			}
			if polled(false, res, writes, err) {
				out.Converged = true
				break
			}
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
		res, writes, err, checkErr := reconcileOnce()
		out.Reconciles++
		out.IdempotencyWrites = writes
		isDel, fins := snapshotTargetMeta()
		out.Trace = append(out.Trace, TraceEntry{
			Phase: "idempotency", Kind: KindReconcile,
			ReconcileErr: err, Requeue: res.Requeue, RequeueAfter: res.RequeueAfter,
			Writes: writes, Deleted: isDel, Finalizers: fins,
		})
		if checkErr != nil {
			return checkFailed("idempotency", checkErr)
		}
		if err != nil {
			out.Err = fmt.Errorf("controllertest: idempotency reconcile error: %w", err)
			return out
		}
		// A poll delay is not a requeue. If the call wrote, the write
		// violation below is the cause to report.
		if res.Requeue || res.RequeueAfter > 0 && res.RequeueAfter != opts.PollInterval {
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
