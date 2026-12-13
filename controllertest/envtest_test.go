package controllertest_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/controllertest"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func fooCRD() *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{
			Name: "foos." + fooGroup,
		},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: fooGroup,
			Names: apiextensionsv1.CustomResourceDefinitionNames{
				Plural:   "foos",
				Singular: "foo",
				Kind:     "Foo",
				ListKind: "FooList",
			},
			Scope: apiextensionsv1.NamespaceScoped,
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{
				{
					Name:    fooVersion,
					Served:  true,
					Storage: true,
					Subresources: &apiextensionsv1.CustomResourceSubresources{
						Status: &apiextensionsv1.CustomResourceSubresourceStatus{},
					},
					Schema: &apiextensionsv1.CustomResourceValidation{
						OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]apiextensionsv1.JSONSchemaProps{
								"spec": {
									Type: "object",
									Properties: map[string]apiextensionsv1.JSONSchemaProps{
										"replicas": {Type: "integer"},
									},
								},
								"status": {
									Type: "object",
									Properties: map[string]apiextensionsv1.JSONSchemaProps{
										"readyReplicas": {Type: "integer"},
										"externalNote":  {Type: "string"},
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

func envtestSpec(target types.NamespacedName) controllertest.Spec {
	return controllertest.Spec{
		Target:      target,
		MaxSteps:    5,
		AllowDelete: true,
		Actions: []controllertest.ActionSpec{
			{Name: "set-replicas", Draw: func(t *fuzztape.T) any { return t.IntN(4) }},
			{Name: "edit-status", Draw: func(t *fuzztape.T) any { return fmt.Sprintf("note-%d", 1+t.IntN(5)) }},
			{Name: "delete-child", Draw: func(t *fuzztape.T) any { return t.IntN(3) }},
		},
	}
}

func runEnvtestSchedule(ctx context.Context, direct client.Client, target types.NamespacedName, sched controllertest.Schedule, settleTimeout time.Duration) error {
	foo := &Foo{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: target.Namespace,
			Name:      target.Name,
		},
		Spec: FooSpec{Replicas: 1},
	}
	if err := direct.Create(ctx, foo); err != nil {
		return fmt.Errorf("create Foo: %w", err)
	}

	wantReplicas := 1
	wantNote := ""
	deleted := false

	// Inject tape-drawn external events against the real kube-apiserver.
	for _, st := range sched.Steps {
		switch st.Kind {
		case controllertest.KindApply:
			switch st.Action {
			case "set-replicas":
				var cur Foo
				if err := direct.Get(ctx, target, &cur); err != nil {
					if apierrors.IsNotFound(err) {
						continue
					}
					return err
				}
				if !cur.DeletionTimestamp.IsZero() {
					continue
				}
				n := st.Arg.(int)
				patch := client.MergeFrom(cur.DeepCopyObject().(*Foo))
				cur.Spec.Replicas = n
				if err := direct.Patch(ctx, &cur, patch); err != nil {
					if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
						continue
					}
					return err
				}
				wantReplicas = n
			case "edit-status":
				var cur Foo
				if err := direct.Get(ctx, target, &cur); err != nil {
					if apierrors.IsNotFound(err) {
						continue
					}
					return err
				}
				if !cur.DeletionTimestamp.IsZero() {
					continue
				}
				note := st.Arg.(string)
				patch := client.MergeFrom(cur.DeepCopyObject().(*Foo))
				cur.Status.ExternalNote = note
				if err := direct.Status().Patch(ctx, &cur, patch); err != nil {
					if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
						continue
					}
					return err
				}
				wantNote = note
			case "delete-child":
				idx := st.Arg.(int)
				cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
					Namespace: target.Namespace,
					Name:      childName(target.Name, idx),
				}}
				_ = direct.Delete(ctx, cm)
			}
		case controllertest.KindDelete:
			var cur Foo
			if err := direct.Get(ctx, target, &cur); err == nil {
				if err := direct.Delete(ctx, &cur); err != nil && !apierrors.IsNotFound(err) {
					return err
				}
				deleted = true
			}
		}
		// Short pause so real watches/reconciles interleave with events.
		time.Sleep(15 * time.Millisecond)
	}

	// Poll the real apiserver until the controller converges to the model.
	deadline := time.Now().Add(settleTimeout)
	var lastErr error
	for time.Now().Before(deadline) {
		lastErr = checkEnvtestModel(ctx, direct, target, wantReplicas, wantNote, deleted)
		if lastErr == nil {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return fmt.Errorf("did not converge within %v: %w", settleTimeout, lastErr)
}

func checkEnvtestModel(ctx context.Context, direct client.Client, target types.NamespacedName, wantReplicas int, wantNote string, deleted bool) error {
	var foo Foo
	err := direct.Get(ctx, target, &foo)
	var cms corev1.ConfigMapList
	if listErr := direct.List(ctx, &cms, client.InNamespace(target.Namespace), client.MatchingLabels{fooOwnerLbl: target.Name}); listErr != nil {
		return listErr
	}
	if deleted {
		if err == nil {
			return fmt.Errorf("deleted Foo %s still exists with finalizers %v", target.Name, foo.Finalizers)
		}
		if !apierrors.IsNotFound(err) {
			return err
		}
		if len(cms.Items) != 0 {
			return fmt.Errorf("orphaned %d child ConfigMap(s) after Foo deletion", len(cms.Items))
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !controllerutil.ContainsFinalizer(&foo, fooFinalizer) {
		return fmt.Errorf("missing finalizer %q", fooFinalizer)
	}
	if foo.Status.ReadyReplicas != wantReplicas {
		return fmt.Errorf("readyReplicas = %d, want %d", foo.Status.ReadyReplicas, wantReplicas)
	}
	if foo.Status.ExternalNote != wantNote {
		return fmt.Errorf("externalNote = %q, want %q", foo.Status.ExternalNote, wantNote)
	}
	if len(cms.Items) != wantReplicas {
		return fmt.Errorf("child ConfigMaps = %d, want %d", len(cms.Items), wantReplicas)
	}
	wantRep := strconv.Itoa(wantReplicas)
	for _, cm := range cms.Items {
		if cm.Data["replicas"] != wantRep {
			return fmt.Errorf("child %s replicas = %q, want %q", cm.Name, cm.Data["replicas"], wantRep)
		}
		if len(cm.OwnerReferences) != 1 || cm.OwnerReferences[0].UID != foo.UID {
			return fmt.Errorf("child %s missing OwnerReference to %s", cm.Name, foo.UID)
		}
	}
	return nil
}

func TestEnvtestFooFixedTwin(t *testing.T) {
	scheme := newFooScheme()
	env := controllertest.StartEnv(t, controllertest.EnvOptions{
		CRDs:   []*apiextensionsv1.CustomResourceDefinition{fooCRD()},
		Scheme: scheme,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	err := controllertest.RunManager(ctx, env, func(mgr ctrl.Manager) error {
		return ctrl.NewControllerManagedBy(mgr).
			For(&Foo{}).
			Owns(&corev1.ConfigMap{}).
			Complete(&fooReconciler{c: mgr.GetClient(), bug: ""})
	}, func(ctx context.Context, direct client.Client) error {
		seq := 0
		start := time.Now()
		const cases = 10
		m := fuzztape.Machine[struct{}]{
			MaxOps: 1,
			Health: fuzztape.Health{MaxOverrun: 1.0},
			Init:   func(*fuzztape.T) struct{} { return struct{}{} },
			Ops: []fuzztape.Op[struct{}]{
				{
					Name: "envtest-schedule",
					Apply: func(ft *fuzztape.T, _ struct{}) {
						seq++
						target := types.NamespacedName{Namespace: "default", Name: fmt.Sprintf("foo-%d", seq)}
						sched := controllertest.Draw(ft, envtestSpec(target))
						ft.RecordArgs(fmt.Sprintf("%d steps", len(sched.Steps)))
						if err := runEnvtestSchedule(ctx, direct, target, sched, 4*time.Second); err != nil {
							ft.Fatalf("%v\nschedule:\n%s", err, sched)
						}
					},
				},
			},
		}
		m.Run(t, cases)
		dur := time.Since(start)
		t.Logf("envtest fixed twin: %d schedules in %v (%.0f ms/schedule)",
			cases, dur, float64(dur.Milliseconds())/float64(cases))
		return nil
	})
	if err != nil {
		t.Fatalf("RunManager: %v", err)
	}
}

func TestEnvtestPlantedBugChild(t *testing.T) {
	bug := os.Getenv("CONTROLLERTEST_ENVTEST_BUG")
	if bug == "" {
		t.Skip("child helper for TestEnvtestPlantedBug")
	}
	t.Chdir(t.TempDir())
	scheme := newFooScheme()
	env := controllertest.StartEnv(t, controllertest.EnvOptions{
		CRDs:   []*apiextensionsv1.CustomResourceDefinition{fooCRD()},
		Scheme: scheme,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_ = controllertest.RunManager(ctx, env, func(mgr ctrl.Manager) error {
		return ctrl.NewControllerManagedBy(mgr).
			For(&Foo{}).
			Owns(&corev1.ConfigMap{}).
			Complete(&fooReconciler{c: mgr.GetClient(), bug: bug})
	}, func(ctx context.Context, direct client.Client) error {
		seq := 0
		m := fuzztape.Machine[struct{}]{
			MaxOps: 1,
			Health: fuzztape.Health{MaxOverrun: 1.0},
			Init:   func(*fuzztape.T) struct{} { return struct{}{} },
			Ops: []fuzztape.Op[struct{}]{
				{
					Name: "envtest-schedule",
					Apply: func(ft *fuzztape.T, _ struct{}) {
						seq++
						target := types.NamespacedName{Namespace: "default", Name: fmt.Sprintf("bug-%d", seq)}
						sched := controllertest.Draw(ft, envtestSpec(target))
						ft.RecordArgs(fmt.Sprintf("%d steps", len(sched.Steps)))
						if err := runEnvtestSchedule(ctx, direct, target, sched, 1500*time.Millisecond); err != nil {
							ft.Fatalf("%v\nschedule:\n%s", err, sched)
						}
					},
				},
			},
		}
		m.Run(t, 25)
		return nil
	})
}

func TestEnvtestPlantedBug(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set; skipping envtest layer")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	const bug = "finalizer-stuck-missing-child"
	cmd := exec.Command(exe, "-test.v", "-test.run=^TestEnvtestPlantedBugChild$", "-fuzztape.seed=7")
	cmd.Env = append(os.Environ(), "CONTROLLERTEST_ENVTEST_BUG="+bug)
	out, err := cmd.CombinedOutput()
	s := string(out)
	if err == nil {
		t.Fatalf("expected envtest planted bug %q to fail, but passed:\n%s", bug, s)
	}
	tok := parseReplayToken(s)
	if tok == "" {
		t.Fatalf("missing ft1_ replay token:\n%s", s)
	}
	// Measure replay stability honestly across 5 independent envtest runs.
	const trials = 5
	reproduced := 0
	for range trials {
		rcmd := exec.Command(exe, "-test.v", "-test.run=^TestEnvtestPlantedBugChild$", "-fuzztape.replay="+tok)
		rcmd.Env = append(os.Environ(), "CONTROLLERTEST_ENVTEST_BUG="+bug)
		if _, rerr := rcmd.CombinedOutput(); rerr != nil {
			reproduced++
		}
	}
	t.Logf("envtest %s: caught token=%s replays=%d/%d", bug, tok, reproduced, trials)
	if reproduced == 0 {
		t.Fatalf("token %s failed to reproduce in 0/%d trials", tok, trials)
	}
}
