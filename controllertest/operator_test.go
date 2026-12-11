package controllertest_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/controllertest"
	"github.com/tmc/fuzztape-exp/ltl"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	fooGroup     = "controllertest.fuzztape.io"
	fooVersion   = "v1"
	fooFinalizer = "controllertest.fuzztape.io/cleanup"
	fooOwnerLbl  = "controllertest.fuzztape.io/owner"
)

var fooGV = schema.GroupVersion{Group: fooGroup, Version: fooVersion}

// Foo is a small custom Kubernetes resource used as the proving case:
// Spec.Replicas declares how many child ConfigMaps the operator must maintain.
type Foo struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              FooSpec   `json:"spec,omitempty"`
	Status            FooStatus `json:"status,omitempty"`
}

type FooSpec struct {
	Replicas int `json:"replicas"`
}

type FooStatus struct {
	ReadyReplicas int    `json:"readyReplicas"`
	ExternalNote  string `json:"externalNote,omitempty"`
}

type FooList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Foo `json:"items"`
}

func (f *Foo) DeepCopyObject() runtime.Object {
	if f == nil {
		return nil
	}
	out := new(Foo)
	*out = *f
	f.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	return out
}

func (fl *FooList) DeepCopyObject() runtime.Object {
	if fl == nil {
		return nil
	}
	out := new(FooList)
	*out = *fl
	fl.ListMeta.DeepCopyInto(&out.ListMeta)
	if fl.Items != nil {
		out.Items = make([]Foo, len(fl.Items))
		for i := range fl.Items {
			out.Items[i] = *fl.Items[i].DeepCopyObject().(*Foo)
		}
	}
	return out
}

func newFooScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	s.AddKnownTypes(fooGV, &Foo{}, &FooList{})
	metav1.AddToGroupVersion(s, fooGV)
	return s
}

// fooReconciler reconciles Foo -> N child ConfigMaps plus Status and finalizer.
// bug selects one of four planted bugs, or "" for the fixed controller.
type fooReconciler struct {
	c      client.Client
	bug    string
	dupSeq int
}

func (r *fooReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	var foo Foo
	if err := r.c.Get(ctx, req.NamespacedName, &foo); err != nil {
		if apierrors.IsNotFound(err) {
			return reconcile.Result{}, nil
		}
		return reconcile.Result{}, err
	}

	// Deletion path: clean up children, then remove finalizer.
	if !foo.DeletionTimestamp.IsZero() {
		if !controllerutil.ContainsFinalizer(&foo, fooFinalizer) {
			return reconcile.Result{}, nil
		}
		// Delete expected children (and any labelled children).
		var list corev1.ConfigMapList
		if err := r.c.List(ctx, &list, client.InNamespace(foo.Namespace), client.MatchingLabels{fooOwnerLbl: foo.Name}); err != nil {
			return reconcile.Result{}, err
		}
		for i := range list.Items {
			if err := r.c.Delete(ctx, &list.Items[i]); err != nil {
				if apierrors.IsNotFound(err) {
					if r.bug == "finalizer-stuck-missing-child" {
						// Planted bug #4: fail instead of ignoring NotFound.
						return reconcile.Result{}, err
					}
					continue
				}
				return reconcile.Result{}, err
			}
		}
		// Also attempt direct delete of expected child names in case cache lagged.
		for i := range foo.Spec.Replicas {
			cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Namespace: foo.Namespace,
				Name:      childName(foo.Name, i),
			}}
			if err := r.c.Delete(ctx, cm); err != nil {
				if apierrors.IsNotFound(err) {
					if r.bug == "finalizer-stuck-missing-child" {
						// Planted bug #4: fail when child is already gone.
						return reconcile.Result{}, err
					}
					continue
				}
				return reconcile.Result{}, err
			}
		}
		controllerutil.RemoveFinalizer(&foo, fooFinalizer)
		if err := r.c.Update(ctx, &foo); err != nil {
			if apierrors.IsNotFound(err) {
				return reconcile.Result{}, nil
			}
			return reconcile.Result{}, err
		}
		return reconcile.Result{}, nil
	}

	// Ensure finalizer is installed before creating children.
	if !controllerutil.ContainsFinalizer(&foo, fooFinalizer) {
		controllerutil.AddFinalizer(&foo, fooFinalizer)
		if err := r.c.Update(ctx, &foo); err != nil {
			if r.bug == "conflict-ignored" && apierrors.IsConflict(err) {
				// Planted bug #2: swallow 409 Conflict and lose the update.
				return reconcile.Result{}, nil
			}
			return reconcile.Result{}, err
		}
		return reconcile.Result{Requeue: true}, nil
	}

	// List existing children owned by this Foo.
	var list corev1.ConfigMapList
	if err := r.c.List(ctx, &list, client.InNamespace(foo.Namespace), client.MatchingLabels{fooOwnerLbl: foo.Name}); err != nil {
		return reconcile.Result{}, err
	}
	existing := make(map[string]*corev1.ConfigMap, len(list.Items))
	for i := range list.Items {
		cm := list.Items[i]
		existing[cm.Name] = &cm
	}

	want := make(map[string]bool, foo.Spec.Replicas)
	changed := false
	for i := range foo.Spec.Replicas {
		name := childName(foo.Name, i)
		want[name] = true
		cm, ok := existing[name]
		if !ok {
			child := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: foo.Namespace,
					Name:      name,
					Labels:    map[string]string{fooOwnerLbl: foo.Name},
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: fooGV.String(),
						Kind:       "Foo",
						Name:       foo.Name,
						UID:        foo.UID,
					}},
				},
				Data: map[string]string{"replicas": strconv.Itoa(foo.Spec.Replicas)},
			}
			if err := r.c.Create(ctx, child); err != nil {
				if apierrors.IsAlreadyExists(err) {
					if r.bug == "create-not-idempotent" {
						// Planted bug #1: create a duplicate under a new name.
						r.dupSeq++
						child.Name = fmt.Sprintf("%s-dup-%d", foo.Name, r.dupSeq)
						_ = r.c.Create(ctx, child)
						changed = true
						continue
					}
					continue
				}
				return reconcile.Result{}, err
			}
			changed = true
			continue
		}
		// Keep child data synced with desired replica count.
		if cm.Data["replicas"] != strconv.Itoa(foo.Spec.Replicas) {
			cm.Data = map[string]string{"replicas": strconv.Itoa(foo.Spec.Replicas)}
			if err := r.c.Update(ctx, cm); err != nil {
				if r.bug == "conflict-ignored" && apierrors.IsConflict(err) {
					// Planted bug #2: swallow 409 Conflict and lose the update.
					return reconcile.Result{}, nil
				}
				return reconcile.Result{}, err
			}
			changed = true
		}
	}

	// Prune excess indexed children (foo-<idx> with idx >= replicas).
	for name, cm := range existing {
		if !want[name] && !strings.HasPrefix(name, foo.Name+"-dup-") {
			if err := r.c.Delete(ctx, cm); err != nil && !apierrors.IsNotFound(err) {
				return reconcile.Result{}, err
			}
			changed = true
		}
	}

	// Update status if ReadyReplicas differs.
	ready := foo.Spec.Replicas
	if foo.Status.ReadyReplicas != ready {
		if r.bug == "stale-status-overwrite" {
			// Planted bug #3: full Status().Update using stale read with
			// cleared ResourceVersion, overwriting newer external status fields.
			copyFoo := foo.DeepCopyObject().(*Foo)
			copyFoo.ResourceVersion = ""
			copyFoo.Status.ReadyReplicas = ready
			if err := r.c.Status().Update(ctx, copyFoo); err != nil {
				return reconcile.Result{}, err
			}
			changed = true
		} else {
			// Fixed twin: merge-patch only ReadyReplicas so external status
			// fields written concurrently are preserved.
			patch := client.MergeFrom(foo.DeepCopyObject().(*Foo))
			foo.Status.ReadyReplicas = ready
			if err := r.c.Status().Patch(ctx, &foo, patch); err != nil {
				return reconcile.Result{}, err
			}
			changed = true
		}
	}

	if changed {
		return reconcile.Result{Requeue: true}, nil
	}
	return reconcile.Result{}, nil
}

func childName(fooName string, idx int) string {
	return fmt.Sprintf("%s-%d", fooName, idx)
}

func fooTarget() types.NamespacedName {
	return types.NamespacedName{Namespace: "default", Name: "demo"}
}

func fooSpec() controllertest.Spec {
	return controllertest.Spec{
		Target:          fooTarget(),
		MaxSteps:        6,
		MaxFaults:       2,
		AllowDelete:     true,
		AllowStaleCache: true,
		AllowFaults:     true,
		Actions: []controllertest.ActionSpec{
			{
				Name: "set-replicas",
				Draw: func(t *fuzztape.T) any { return t.IntN(4) },
			},
			{
				Name: "edit-status",
				Draw: func(t *fuzztape.T) any { return fmt.Sprintf("note-%d", 1+t.IntN(5)) },
			},
			{
				Name: "delete-child",
				Draw: func(t *fuzztape.T) any { return t.IntN(3) },
			},
		},
	}
}

type fooModel struct {
	replicas     int
	externalNote string
	deleted      bool
}

func runFooSchedule(ctx context.Context, bug string, sched controllertest.Schedule) (controllertest.Outcome, *fooModel) {
	scheme := newFooScheme()
	target := fooTarget()
	model := &fooModel{replicas: 1}

	initFoo := &Foo{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: target.Namespace,
			Name:      target.Name,
			UID:       types.UID("foo-uid-1"),
		},
		Spec: FooSpec{Replicas: 1},
	}

	opts := controllertest.Options{
		Scheme:         scheme,
		StatusObjects:  []client.Object{&Foo{}},
		InitialObjects: []client.Object{initFoo},
		WatchedLists: []func() client.ObjectList{
			func() client.ObjectList { return &FooList{} },
			func() client.ObjectList { return &corev1.ConfigMapList{} },
		},
		Target:            target,
		NewTarget:         func() client.Object { return &Foo{} },
		MaxConvergeRounds: 16,
		Apply: func(ctx context.Context, live client.Client, st controllertest.Step) error {
			switch st.Action {
			case "set-replicas":
				var foo Foo
				if err := live.Get(ctx, target, &foo); err != nil {
					if apierrors.IsNotFound(err) {
						return nil
					}
					return err
				}
				if !foo.DeletionTimestamp.IsZero() {
					return nil
				}
				n := st.Arg.(int)
				foo.Spec.Replicas = n
				if err := live.Update(ctx, &foo); err != nil {
					return err
				}
				model.replicas = n
			case "edit-status":
				var foo Foo
				if err := live.Get(ctx, target, &foo); err != nil {
					if apierrors.IsNotFound(err) {
						return nil
					}
					return err
				}
				if !foo.DeletionTimestamp.IsZero() {
					return nil
				}
				note := st.Arg.(string)
				foo.Status.ExternalNote = note
				if err := live.Status().Update(ctx, &foo); err != nil {
					return err
				}
				model.externalNote = note
			case "delete-child":
				idx := st.Arg.(int)
				cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
					Namespace: target.Namespace,
					Name:      childName(target.Name, idx),
				}}
				if err := live.Delete(ctx, cm); err != nil && !apierrors.IsNotFound(err) {
					return err
				}
			}
			return nil
		},
		CheckModel: func(ctx context.Context, live client.Client) error {
			var foo Foo
			err := live.Get(ctx, target, &foo)
			var cms corev1.ConfigMapList
			if listErr := live.List(ctx, &cms, client.InNamespace(target.Namespace), client.MatchingLabels{fooOwnerLbl: target.Name}); listErr != nil {
				return listErr
			}
			if apierrors.IsNotFound(err) {
				model.deleted = true
				if len(cms.Items) != 0 {
					return fmt.Errorf("orphaned %d child ConfigMap(s) after Foo deletion", len(cms.Items))
				}
				return nil
			}
			if err != nil {
				return err
			}
			if !controllerutil.ContainsFinalizer(&foo, fooFinalizer) {
				return fmt.Errorf("missing finalizer %q on live Foo", fooFinalizer)
			}
			if foo.Status.ReadyReplicas != model.replicas {
				return fmt.Errorf("status.readyReplicas = %d, want %d", foo.Status.ReadyReplicas, model.replicas)
			}
			if foo.Status.ExternalNote != model.externalNote {
				return fmt.Errorf("status.externalNote = %q, want %q (clobbered by stale status update)", foo.Status.ExternalNote, model.externalNote)
			}
			if len(cms.Items) != model.replicas {
				names := make([]string, len(cms.Items))
				for i, cm := range cms.Items {
					names[i] = cm.Name
				}
				return fmt.Errorf("child ConfigMaps = %v (len %d), want %d", names, len(cms.Items), model.replicas)
			}
			wantRep := strconv.Itoa(model.replicas)
			for _, cm := range cms.Items {
				if cm.Data["replicas"] != wantRep {
					return fmt.Errorf("child %s data[replicas] = %q, want %q", cm.Name, cm.Data["replicas"], wantRep)
				}
				if len(cm.OwnerReferences) != 1 || cm.OwnerReferences[0].UID != foo.UID {
					return fmt.Errorf("child %s missing expected OwnerReference to %s", cm.Name, foo.UID)
				}
			}
			return nil
		},
	}

	out := controllertest.Run(ctx, func(c client.Client, _ *controllertest.Clock) reconcile.Reconciler {
		return &fooReconciler{c: c, bug: bug}
	}, sched, opts)
	return out, model
}

func checkDeletionLTL(trace []controllertest.TraceEntry) error {
	// Always (Deleted -> Eventually Finalizers == 0)
	isDeleted := ltl.Now("deleted", func(e controllertest.TraceEntry) bool { return e.Deleted })
	noFinalizers := ltl.Now("no-finalizers", func(e controllertest.TraceEntry) bool { return e.Finalizers == 0 })
	prop := ltl.Always(ltl.Implies(isDeleted, ltl.Eventually(noFinalizers)))
	mon := ltl.NewMonitor(prop)
	for _, e := range trace {
		if err := mon.Observe(e); err != nil {
			return err
		}
	}
	if p := mon.Pending(); len(p) > 0 {
		return fmt.Errorf("unsatisfied liveness obligations: %v", p)
	}
	return nil
}

func fooMachine(bug string, checkCoalesced bool) fuzztape.Machine[struct{}] {
	return fuzztape.Machine[struct{}]{
		MaxOps: 1,
		Health: fuzztape.Health{MaxOverrun: 1.0},
		Init:   func(*fuzztape.T) struct{} { return struct{}{} },
		Ops: []fuzztape.Op[struct{}]{
			{
				Name: "schedule",
				Apply: func(t *fuzztape.T, _ struct{}) {
					sched := controllertest.Draw(t, fooSpec())
					t.RecordArgs(fmt.Sprintf("%d steps, %d faults", len(sched.Steps), len(sched.Faults)))
					out, _ := runFooSchedule(context.Background(), bug, sched)
					if out.Err != nil {
						t.Fatalf("%v\nschedule:\n%s", out.Err, sched)
					}
					if err := checkDeletionLTL(out.Trace); err != nil {
						t.Fatalf("LTL deletion violation: %v\nschedule:\n%s", err, sched)
					}
					if checkCoalesced {
						cOut, _ := runFooSchedule(context.Background(), bug, controllertest.Coalesced(sched))
						if cOut.Err != nil {
							t.Fatalf("level-triggered (coalesced) failure: %v\nschedule:\n%s", cOut.Err, sched)
						}
					}
				},
			},
		},
	}
}

func TestFooFixedTwin(t *testing.T) {
	const cases = 150
	start := time.Now()
	fooMachine("", true).Run(t, cases)
	dur := time.Since(start)
	t.Logf("fixed twin: %d schedules (with coalesced check) in %v (%.2f ms/schedule)",
		cases, dur, float64(dur.Milliseconds())/float64(cases))
}

func TestFooPlantedBugChild(t *testing.T) {
	bug := os.Getenv("CONTROLLERTEST_BUG")
	if bug == "" {
		t.Skip("child helper for TestFooPlantedBugs")
	}
	t.Chdir(t.TempDir())
	fooMachine(bug, false).Run(t, 600)
}

func TestFooPlantedBugs(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	bugs := []string{
		"create-not-idempotent",
		"conflict-ignored",
		"stale-status-overwrite",
		"finalizer-stuck-missing-child",
	}
	seeds := []int{1, 2, 3}
	for _, bug := range bugs {
		t.Run(bug, func(t *testing.T) {
			detected := 0
			var stepCounts []int
			var firstToken string
			for _, seed := range seeds {
				cmd := exec.Command(exe, "-test.v", "-test.run=^TestFooPlantedBugChild$", fmt.Sprintf("-fuzztape.seed=%d", seed))
				cmd.Env = append(os.Environ(), "CONTROLLERTEST_BUG="+bug)
				out, err := cmd.CombinedOutput()
				s := string(out)
				if err == nil {
					t.Errorf("seed %d: planted bug %q was not caught", seed, bug)
					continue
				}
				tok := parseReplayToken(s)
				if tok == "" {
					t.Errorf("seed %d: missing ft1_ replay token:\n%s", seed, s)
					continue
				}
				detected++
				if firstToken == "" {
					firstToken = tok
				}
				if steps, ok := parseScheduleSteps(s); ok {
					stepCounts = append(stepCounts, steps)
				}
			}
			if detected != len(seeds) {
				t.Fatalf("%s: detected %d/%d", bug, detected, len(seeds))
			}
			// Verify deterministic replay on the first shrunk token (3/3).
			for r := range 3 {
				rcmd := exec.Command(exe, "-test.v", "-test.run=^TestFooPlantedBugChild$", "-fuzztape.replay="+firstToken)
				rcmd.Env = append(os.Environ(), "CONTROLLERTEST_BUG="+bug)
				rout, rerr := rcmd.CombinedOutput()
				if rerr == nil {
					t.Fatalf("%s: replay %d/3 of %s unexpectedly passed:\n%s", bug, r+1, firstToken, rout)
				}
			}
			slices.Sort(stepCounts)
			median := 0
			if len(stepCounts) > 0 {
				median = stepCounts[len(stepCounts)/2]
			}
			t.Logf("%s: detected=%d/%d median_shrunk_steps=%d steps=%v replay=3/3 token=%s",
				bug, detected, len(seeds), median, stepCounts, firstToken)
		})
	}
}

func parseReplayToken(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if idx := strings.Index(line, "-fuzztape.replay="); idx >= 0 {
			return strings.TrimSpace(line[idx+len("-fuzztape.replay="):])
		}
	}
	return ""
}

func parseScheduleSteps(out string) (int, bool) {
	for _, line := range strings.Split(out, "\n") {
		if idx := strings.Index(line, "schedule("); idx >= 0 {
			rest := line[idx+len("schedule("):]
			var n int
			if _, err := fmt.Sscanf(rest, "%d steps,", &n); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}
