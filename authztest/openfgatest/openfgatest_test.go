package openfgatest_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/authztest"
	"github.com/tmc/fuzztape-exp/authztest/openfgatest"
	"github.com/tmc/fuzztape/exp/prop"
)

func openfgaDrawSpec(schema authztest.Schema) authztest.DrawSpec {
	return authztest.DrawSpec{
		MaxOps:     6,
		Users:      []string{"user:alice", "user:bob"},
		Objects:    []string{"doc:d1", "doc:d2"},
		Tuples:     authztest.DefaultTuples(schema),
		Relations:  []string{"viewer", "editor"},
		ObjectType: "doc",
		UserType:   "user",
	}
}

// TestOpenFGAVsReference runs the unwrapped in-process OpenFGA server against
// authztest.RefEngine across 100 drawn schemas and schedules (direct, wildcard,
// userset, computed, TTU, union, intersection, exclusion), verifying all five
// generic properties with 0 false positives.
func TestOpenFGAVsReference(t *testing.T) {
	eng := openfgatest.New()
	defer func() { _ = eng.Close() }()

	const iters = 100
	start := time.Now()
	prop.Check(t, iters, func(ft *fuzztape.T) {
		schema := authztest.DrawSchema(ft, true)
		sched := authztest.Draw(ft, openfgaDrawSpec(schema))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := authztest.Verify(ctx, eng, schema, sched); err != nil {
			ft.Fatalf("OpenFGA mismatch: %v\nschema:\n%sschedule:\n%s", err, schema.DSL(), sched)
		}
	})
	elapsed := time.Since(start)
	t.Logf("OpenFGA vs Reference: %d schedules in %v (%.2fms/schedule)", iters, elapsed, float64(elapsed.Milliseconds())/float64(iters))
}

// buggyWildcardEngine wraps openfgatest.Engine and plants a bug: if any
// wildcard tuple (user:*) was written to the store, ListObjects omits objects
// that only match through wildcards (returning empty).
type buggyWildcardEngine struct {
	*openfgatest.Engine
	hasWildcard map[string]bool
}

func (b *buggyWildcardEngine) Load(ctx context.Context, schema authztest.Schema) error {
	b.hasWildcard = make(map[string]bool)
	return b.Engine.Load(ctx, schema)
}

func (b *buggyWildcardEngine) Write(ctx context.Context, t authztest.Tuple) error {
	if strings.HasSuffix(t.User, ":*") {
		b.hasWildcard[t.Object] = true
	}
	return b.Engine.Write(ctx, t)
}

func (b *buggyWildcardEngine) Delete(ctx context.Context, t authztest.Tuple) error {
	if strings.HasSuffix(t.User, ":*") {
		delete(b.hasWildcard, t.Object)
	}
	return b.Engine.Delete(ctx, t)
}

func (b *buggyWildcardEngine) ListObjects(ctx context.Context, objectType, relation, user string) ([]string, error) {
	objs, err := b.Engine.ListObjects(ctx, objectType, relation, user)
	if err != nil {
		return nil, err
	}
	// Planted bug: drop objects that have a wildcard grant.
	var filtered []string
	for _, o := range objs {
		if b.hasWildcard[o] {
			continue
		}
		filtered = append(filtered, o)
	}
	return filtered, nil
}

var replayTokenRe = regexp.MustCompile(`-fuzztape\.replay=(ft1_[A-Za-z0-9_-]+)`)

// TestOpenFGAPlantedWrapperBug proves that authztest.Verify catches a planted
// ListObjects wildcard bug, shrinks the schedule, and replays deterministically.
func TestOpenFGAPlantedWrapperBug(t *testing.T) {
	if os.Getenv("OPENFGATEST_BUG_CHILD") == "1" {
		t.Chdir(t.TempDir())
		base := openfgatest.New()
		defer func() { _ = base.Close() }()
		eng := &buggyWildcardEngine{Engine: base}

		prop.Check(t, 300, func(ft *fuzztape.T) {
			schema := authztest.DrawSchema(ft, true)
			sched := authztest.Draw(ft, openfgaDrawSpec(schema))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := authztest.Verify(ctx, eng, schema, sched); err != nil {
				ft.Fatalf("planted bug caught: %v\nschedule:\n%s", err, sched)
			}
		})
		return
	}

	cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestOpenFGAPlantedWrapperBug$", "-fuzztape.seed=1")
	cmd.Env = append(os.Environ(), "OPENFGATEST_BUG_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected planted wrapper bug to fail, but passed:\n%s", out)
	}
	s := string(out)
	if !strings.Contains(s, "consistency violated:") {
		t.Fatalf("expected consistency violation, got:\n%s", s)
	}
	m := replayTokenRe.FindStringSubmatch(s)
	if len(m) < 2 {
		t.Fatalf("missing replay token:\n%s", s)
	}
	token := m[1]
	t.Logf("planted wrapper bug caught; replay token=%s", token)

	// Replay twice to verify deterministic reproduction.
	for i := range 2 {
		rcmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestOpenFGAPlantedWrapperBug$", "-fuzztape.replay="+token)
		rcmd.Env = append(os.Environ(), "OPENFGATEST_BUG_CHILD=1")
		rout, rerr := rcmd.CombinedOutput()
		if rerr == nil || !strings.Contains(string(rout), "consistency violated:") {
			t.Fatalf("replay %d failed to reproduce (err=%v):\n%s", i, rerr, rout)
		}
	}
}

func TestOpenFGACycleTermination(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	eng := openfgatest.New()
	defer func() { _ = eng.Close() }()

	schema := authztest.Schema{
		Types: []authztest.TypeDef{
			{Name: "user"},
			{
				Name: "group",
				Relations: []authztest.Relation{
					{Name: "member", Expr: authztest.Direct(authztest.TypeRef{Type: "user"}, authztest.TypeRef{Type: "group", Relation: "member"})},
				},
			},
		},
	}
	if err := eng.Load(ctx, schema); err != nil {
		t.Fatal(err)
	}
	_ = eng.Write(ctx, authztest.Tuple{Object: "group:a", Relation: "member", User: "group:b#member"})
	_ = eng.Write(ctx, authztest.Tuple{Object: "group:b", Relation: "member", User: "group:a#member"})

	allowed, err := eng.Check(ctx, "group:a", "member", "user:alice")
	if err != nil && !errors.Is(err, authztest.ErrResolutionTooComplex) {
		t.Fatalf("unexpected error on cycle: %v", err)
	}
	if allowed {
		t.Fatalf("cycle returned allowed=true, want false")
	}
}
