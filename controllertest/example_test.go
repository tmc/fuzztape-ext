package controllertest_test

import (
	"context"
	"fmt"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/controllertest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type noopReconciler struct{}

func (noopReconciler) Reconcile(context.Context, reconcile.Request) (reconcile.Result, error) {
	return reconcile.Result{}, nil
}

func Example() {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	target := types.NamespacedName{Namespace: "default", Name: "demo"}
	sched := controllertest.Schedule{
		Steps: []controllertest.Step{
			{Kind: controllertest.KindReconcile, Target: target},
		},
	}
	out := controllertest.Run(context.Background(), func(client.Client, *controllertest.Clock) reconcile.Reconciler {
		return noopReconciler{}
	}, sched, controllertest.Options{
		Scheme: scheme,
		Target: target,
		InitialObjects: []client.Object{
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "demo"}},
		},
	})
	fmt.Printf("converged=%v idempotent=%v err=%v\n", out.Converged, out.Idempotent, out.Err)
	// Output:
	// converged=true idempotent=true err=<nil>
}

func ExampleKind_String() {
	fmt.Println(controllertest.KindApply, controllertest.KindDelete, controllertest.KindReconcile)
	// Output:
	// apply delete reconcile
}

func ExampleFaultKind_String() {
	fmt.Println(controllertest.FaultConflict, controllertest.FaultAlreadyExists, controllertest.FaultNotFound)
	// Output:
	// conflict already-exists not-found
}

func ExampleFault_String() {
	fmt.Println(controllertest.Fault{Op: controllertest.OpUpdate, Kind: controllertest.FaultConflict})
	// Output:
	// update:conflict
}

func ExampleStep_String() {
	s := controllertest.Step{
		Kind:   controllertest.KindReconcile,
		Target: types.NamespacedName{Namespace: "default", Name: "foo"},
		Stale:  true,
	}
	fmt.Println(s)
	// Output:
	// reconcile default/foo [stale]
}

func ExampleSchedule_String() {
	sched := controllertest.Schedule{
		Steps: []controllertest.Step{
			{Kind: controllertest.KindApply, Action: "scale", Arg: 3},
			{Kind: controllertest.KindReconcile, Target: types.NamespacedName{Namespace: "default", Name: "foo"}},
		},
		Faults: []controllertest.Fault{{Op: controllertest.OpUpdate, Kind: controllertest.FaultConflict}},
	}
	fmt.Println(sched)
	// Output:
	//  0: apply scale(3)
	//  1: reconcile default/foo
	// faults: [update:conflict]
}

func ExampleDraw() {
	tp := fuzztape.New([]byte{1, 0, 2, 1, 0, 3})
	ft := &fuzztape.T{Tape: tp}
	sched := controllertest.Draw(ft, controllertest.Spec{
		Target:   types.NamespacedName{Namespace: "default", Name: "foo"},
		MaxSteps: 4,
		Actions: []controllertest.ActionSpec{
			{Name: "scale", Draw: func(t *fuzztape.T) any { return t.IntN(4) }},
		},
	})
	fmt.Println(len(sched.Steps) > 0)
	// Output:
	// true
}

func ExampleNewClock() {
	clk := controllertest.NewClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	clk.Advance(5 * time.Second)
	fmt.Println(clk.Now().Format(time.RFC3339))
	// Output:
	// 2026-01-01T00:00:05Z
}

func ExampleCoalesced() {
	sched := controllertest.Schedule{
		Steps: []controllertest.Step{
			{Kind: controllertest.KindApply, Action: "scale", Arg: 2},
			{Kind: controllertest.KindReconcile},
			{Kind: controllertest.KindApply, Action: "scale", Arg: 3},
		},
	}
	c := controllertest.Coalesced(sched)
	fmt.Println(len(sched.Steps), len(c.Steps))
	// Output:
	// 3 2
}

func ExampleRun() {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	target := types.NamespacedName{Namespace: "default", Name: "ex"}
	out := controllertest.Run(context.Background(), func(client.Client, *controllertest.Clock) reconcile.Reconciler {
		return noopReconciler{}
	}, controllertest.Schedule{}, controllertest.Options{
		Scheme: scheme,
		Target: target,
	})
	fmt.Println(out.Converged, out.Idempotent)
	// Output:
	// true true
}

func ExampleEnvOptions() {
	opts := controllertest.EnvOptions{BinaryAssetsDirectory: "/path/to/kubebuilder/bin"}
	fmt.Println(opts.BinaryAssetsDirectory != "")
	// Output:
	// true
}
