package controllertest

import (
	"context"
	"fmt"
	"os"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// EnvOptions configures a real kube-apiserver + etcd instance started by
// [StartEnv]. BinaryAssetsDirectory defaults to the KUBEBUILDER_ASSETS
// environment variable; StartEnv skips the test if neither is set and never
// downloads binaries.
type EnvOptions struct {
	BinaryAssetsDirectory string
	CRDs                  []*apiextensionsv1.CustomResourceDefinition
	Scheme                *runtime.Scheme
}

// Env owns a running envtest kube-apiserver and etcd process pair, plus a
// direct (uncached) client to the apiserver. Stop is registered automatically
// via t.Cleanup in [StartEnv].
type Env struct {
	Config *rest.Config
	Client client.Client
	Scheme *runtime.Scheme
	env    *envtest.Environment
}

// StartEnv starts a local kube-apiserver and etcd on random ports using
// pre-installed envtest binaries. It calls t.Skip if neither
// opts.BinaryAssetsDirectory nor KUBEBUILDER_ASSETS is set.
func StartEnv(t testing.TB, opts EnvOptions) *Env {
	t.Helper()
	assets := opts.BinaryAssetsDirectory
	if assets == "" {
		assets = os.Getenv("KUBEBUILDER_ASSETS")
	}
	if assets == "" {
		t.Skip("KUBEBUILDER_ASSETS not set; skipping envtest layer")
	}
	if _, err := os.Stat(assets); err != nil {
		t.Skipf("KUBEBUILDER_ASSETS directory %q unavailable: %v", assets, err)
	}

	e := &envtest.Environment{
		BinaryAssetsDirectory: assets,
		CRDs:                  opts.CRDs,
	}
	cfg, err := e.Start()
	if err != nil {
		t.Fatalf("controllertest: start envtest: %v", err)
	}
	t.Cleanup(func() {
		if err := e.Stop(); err != nil {
			t.Errorf("controllertest: stop envtest: %v", err)
		}
	})

	c, err := client.New(cfg, client.Options{Scheme: opts.Scheme})
	if err != nil {
		t.Fatalf("controllertest: new direct client: %v", err)
	}
	return &Env{
		Config: cfg,
		Client: c,
		Scheme: opts.Scheme,
		env:    e,
	}
}

// RunManager starts a real controller-runtime Manager against env (with
// metrics and health probe servers disabled to avoid port collisions), waits
// for its informer cache to sync, runs fn with the direct uncached apiserver
// client, and cleanly stops the manager before returning.
func RunManager(ctx context.Context, env *Env, setup func(mgr ctrl.Manager) error, fn func(ctx context.Context, direct client.Client) error) error {
	mgr, err := ctrl.NewManager(env.Config, ctrl.Options{
		Scheme:                 env.Scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		LeaderElection:         false,
	})
	if err != nil {
		return fmt.Errorf("controllertest: new manager: %w", err)
	}
	if err := setup(mgr); err != nil {
		return fmt.Errorf("controllertest: setup manager: %w", err)
	}

	mgrCtx, cancel := context.WithCancel(ctx)
	mgrDone := make(chan error, 1)
	go func() {
		mgrDone <- mgr.Start(mgrCtx)
	}()

	if !mgr.GetCache().WaitForCacheSync(mgrCtx) {
		cancel()
		<-mgrDone
		return fmt.Errorf("controllertest: manager cache failed to sync")
	}

	runErr := fn(mgrCtx, env.Client)
	cancel()
	mgrErr := <-mgrDone
	if runErr != nil {
		return runErr
	}
	if mgrErr != nil && ctx.Err() == nil {
		return fmt.Errorf("controllertest: manager stopped with error: %w", mgrErr)
	}
	return nil
}
