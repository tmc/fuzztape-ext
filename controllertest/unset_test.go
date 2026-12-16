package controllertest_test

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape-ext/controllertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var update = flag.Bool("update", false, "rewrite testdata/unset.golden")

// TestHooksUnset runs fixed schedules with Options.CheckWrite and
// Options.PollInterval unset and compares the outcomes with
// testdata/unset.golden, recorded before either option existed.
func TestHooksUnset(t *testing.T) {
	var lines []string
	target := fooTarget()
	rec := controllertest.Step{Kind: controllertest.KindReconcile, Target: target}
	staleRec := controllertest.Step{Kind: controllertest.KindReconcile, Target: target, Stale: true}
	apply := func(action string, arg any) controllertest.Step {
		return controllertest.Step{Kind: controllertest.KindApply, Action: action, Arg: arg}
	}
	scheds := [][]controllertest.Step{
		{rec, rec, apply("set-replicas", 3), rec, rec},
		{rec, apply("set-replicas", 2), staleRec, apply("edit-status", "note-1"), staleRec, {Kind: controllertest.KindSyncCache}, rec},
		{rec, rec, apply("delete-child", 0), {Kind: controllertest.KindDelete, Target: target}, rec, staleRec},
		{rec, {Kind: controllertest.KindAdvanceClock, Delay: time.Second}, apply("set-replicas", 0), staleRec, rec},
	}
	bugs := []string{"", "create-not-idempotent", "conflict-ignored", "stale-status-overwrite", "finalizer-stuck-missing-child"}
	for _, bug := range bugs {
		for i, st := range scheds {
			out, _ := runFooSchedule(context.Background(), bug, controllertest.Schedule{Steps: st})
			lines = append(lines, fmt.Sprintf("foo %q sched %d: %s", bug, i, summarize(out)))
		}
	}
	// One row per fault op and kind, spread over the operator variants.
	faults := []controllertest.Fault{
		{Op: controllertest.OpCreate, Kind: controllertest.FaultAlreadyExists},
		{Op: controllertest.OpCreate, Kind: controllertest.FaultTransient},
		{Op: controllertest.OpUpdate, Kind: controllertest.FaultConflict},
		{Op: controllertest.OpUpdate, Kind: controllertest.FaultNotFound},
		{Op: controllertest.OpUpdate, Kind: controllertest.FaultTransient},
		{Op: controllertest.OpStatusUpdate, Kind: controllertest.FaultConflict},
		{Op: controllertest.OpStatusUpdate, Kind: controllertest.FaultNotFound},
		{Op: controllertest.OpStatusUpdate, Kind: controllertest.FaultTransient},
		{Op: controllertest.OpDelete, Kind: controllertest.FaultNotFound},
		{Op: controllertest.OpDelete, Kind: controllertest.FaultTransient},
		{Op: controllertest.OpGet, Kind: controllertest.FaultNotFound},
		{Op: controllertest.OpGet, Kind: controllertest.FaultTransient},
		{Op: controllertest.OpList, Kind: controllertest.FaultTransient},
	}
	for i, f := range faults {
		bug, j := bugs[i%len(bugs)], i%3
		sched := controllertest.Schedule{Steps: scheds[j], Faults: []controllertest.Fault{f, faults[(i+5)%len(faults)]}}
		out, _ := runFooSchedule(context.Background(), bug, sched)
		lines = append(lines, fmt.Sprintf("foo %q sched %d faults %v: %s", bug, j, sched.Faults, summarize(out)))
	}

	// Controllers that requeue or fail, in fresh and stale steps.
	twoSteps := controllertest.Schedule{Steps: []controllertest.Step{staleRec, rec}}
	results := map[string][]reconcile.Result{
		"after":         {{RequeueAfter: 5 * time.Second}},
		"after-then-ok": {{RequeueAfter: 5 * time.Second}, {RequeueAfter: 5 * time.Second}, {}},
		"requeue-once":  {{Requeue: true}, {}},
		"ok-then-after": {{}, {}, {RequeueAfter: time.Second}},
	}
	for _, name := range []string{"after", "after-then-ok", "requeue-once", "ok-then-after", "error"} {
		for _, sched := range []controllertest.Schedule{{}, twoSteps} {
			call := 0
			out := controllertest.Run(context.Background(), func(client.Client, *controllertest.Clock) reconcile.Reconciler {
				return reconcile.Func(func(context.Context, reconcile.Request) (reconcile.Result, error) {
					call++
					if name == "error" {
						return reconcile.Result{}, errors.New("failed")
					}
					rs := results[name]
					return rs[min(call, len(rs))-1], nil
				})
			}, sched, controllertest.Options{Scheme: newFooScheme(), Target: fooTarget(), MaxConvergeRounds: 3})
			lines = append(lines, fmt.Sprintf("%s %d steps: %s", name, len(sched.Steps), summarize(out)))
		}
	}

	got := strings.Join(lines, "\n") + "\n"
	const file = "testdata/unset.golden"
	if *update {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	wl := strings.Split(string(want), "\n")
	for i, g := range strings.Split(got, "\n") {
		if i >= len(wl) || g != wl[i] {
			t.Errorf("line %d:\ngot:  %s\nwant: %s", i+1, g, wl[min(i, len(wl)-1)])
		}
	}
}

// summarize formats out compactly. It keeps only the controllertest part of
// Err, so the golden does not depend on Kubernetes error text. Each trace
// entry is the phase initial and Kind, then flags: s stale, E error,
// R requeue, D deleted, +RequeueAfter, w writes, f finalizers.
func summarize(out controllertest.Outcome) string {
	errText := "nil"
	if out.Err != nil {
		errText = strings.Join(strings.SplitN(out.Err.Error(), ": ", 3)[:2], ": ")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "err=%q n=%d rounds=%d conv=%v idem=%v iw=%d faults=%d trace:",
		errText, out.Reconciles, out.ConvergeRounds, out.Converged, out.Idempotent, out.IdempotencyWrites, out.FaultsInjected)
	for _, e := range out.Trace {
		fmt.Fprintf(&b, " %c%d", e.Phase[0], e.Kind)
		for _, f := range []struct {
			on   bool
			flag string
		}{{e.Stale, "s"}, {e.ReconcileErr != nil, "E"}, {e.Requeue, "R"}, {e.Deleted, "D"}} {
			if f.on {
				b.WriteString(f.flag)
			}
		}
		if e.RequeueAfter != 0 {
			fmt.Fprintf(&b, "+%v", e.RequeueAfter)
		}
		fmt.Fprintf(&b, "w%df%d", e.Writes, e.Finalizers)
	}
	return b.String()
}
