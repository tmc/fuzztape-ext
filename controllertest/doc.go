// Package controllertest tests Kubernetes controllers (sigs.k8s.io/controller-runtime)
// with fuzztape using a schedule-then-run architecture.
//
// [Draw] draws an interleaving of external object mutations, deletions,
// coalesced reconcile triggers, stale-cache windows, fake-clock advances, and
// API faults (409 Conflict, AlreadyExists, NotFound, transient errors) up front
// from a [fuzztape.T] tape. [Run] executes that schedule deterministically
// against a controller-runtime fake client with no manager and no goroutines,
// checking convergence, idempotency, finalizer cleanup, and user model
// invariants. [Options.CheckWrite] also checks the live store after every
// write the controller makes, catching bad states it repairs before Reconcile
// returns. [Options.PollInterval] lets a controller that resyncs with a fixed
// RequeueAfter converge.
//
// All randomness is drawn during [Draw]; interceptors and callbacks never read
// from the tape, so failing schedules shrink cleanly and replay deterministically.
//
//	sched := controllertest.Draw(ft, spec)
//	out := controllertest.Run(ctx, newReconciler, sched, opts)
package controllertest
