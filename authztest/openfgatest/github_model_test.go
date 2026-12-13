package openfgatest_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/authztest"
	"github.com/tmc/fuzztape-ext/authztest/openfgatest"
	"github.com/tmc/fuzztape/exp/prop"
)

// GitHub-style OpenFGA authorization model with a realistic planted bug:
// "reader from parent" is unioned outside "but not blocked", so an org-level
// wildcard (org:acme reader user:*) leaks repo read access to blocked external
// users.
const githubModelBuggy = `
model
  schema 1.1
type user
type team
  relations
    define member: [user]
type org
  relations
    define reader: [user, user:*, team#member]
type repo
  relations
    define parent: [org]
    define admin: [user]
    define writer: [user] or admin
    define blocked: [user, team#member]
    define reader: ([user] but not blocked) or writer or reader from parent
`

// Fixed twin: "but not blocked" wraps the entire reader relation (and writer).
const githubModelFixed = `
model
  schema 1.1
type user
type team
  relations
    define member: [user]
type org
  relations
    define reader: [user, user:*, team#member]
type repo
  relations
    define parent: [org]
    define admin: [user]
    define writer: ([user] or admin) but not blocked
    define blocked: [user, team#member]
    define reader: ([user] or writer or reader from parent) but not blocked
`

var githubCandidateTuples = []authztest.Tuple{
	{Object: "team:external", Relation: "member", User: "user:eve"},
	{Object: "repo:secret", Relation: "blocked", User: "team:external#member"},
	{Object: "repo:secret", Relation: "parent", User: "org:acme"},
	{Object: "org:acme", Relation: "reader", User: "user:*"},
	{Object: "org:acme", Relation: "reader", User: "user:alice"},
	{Object: "repo:secret", Relation: "admin", User: "user:alice"},
	{Object: "repo:secret", Relation: "writer", User: "user:bob"},
	{Object: "repo:secret", Relation: "reader", User: "user:alice"},
	{Object: "repo:secret", Relation: "blocked", User: "user:eve"},
}

func drawGitHubTuples(ft *fuzztape.T) []authztest.Tuple {
	n := ft.IntN(len(githubCandidateTuples) + 1)
	var out []authztest.Tuple
	for range n {
		out = append(out, githubCandidateTuples[ft.IntN(len(githubCandidateTuples))])
	}
	return out
}

// TestGitHubModelIntents demonstrates testing an application's OpenFGA model
// against stated security intents:
//  1. Holding intent: every writer is also a reader.
//  2. Violated intent on buggy model: no blocked external user is ever a
//     reader (caught via wildcard leak through "reader from parent" and shrunk
//     to the minimal tuple set); passes with 0 false positives on the fixed model.
func TestGitHubModelIntents(t *testing.T) {
	if mode := os.Getenv("OPENFGATEST_GITHUB_CHILD"); mode != "" {
		t.Chdir(t.TempDir())
		eng := openfgatest.New()
		defer func() { _ = eng.Close() }()

		dsl := githubModelFixed
		if mode == "buggy" {
			dsl = githubModelBuggy
		}

		const iters = 80
		start := time.Now()
		prop.Check(t, iters, func(ft *fuzztape.T) {
			tuples := drawGitHubTuples(ft)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := eng.LoadDSL(ctx, dsl); err != nil {
				ft.Fatalf("LoadDSL: %v", err)
			}
			for _, tup := range tuples {
				if err := eng.Write(ctx, tup); err != nil {
					ft.Fatalf("Write %s: %v", tup, err)
				}
			}

			for _, u := range []string{"user:alice", "user:bob", "user:eve"} {
				// Intent 1 (holds on both): every writer is a reader.
				isWriter, err := eng.Check(ctx, "repo:secret", "writer", u)
				if err != nil {
					ft.Fatalf("Check writer: %v", err)
				}
				isReader, err := eng.Check(ctx, "repo:secret", "reader", u)
				if err != nil {
					ft.Fatalf("Check reader: %v", err)
				}
				if isWriter && !isReader {
					ft.Fatalf("intent 1 violated: %s is writer but not reader\ntuples: %v", u, tuples)
				}

				// Intent 2 (broken on buggy model, holds on fixed):
				// no blocked user is ever a reader.
				isBlocked, err := eng.Check(ctx, "repo:secret", "blocked", u)
				if err != nil {
					ft.Fatalf("Check blocked: %v", err)
				}
				if isBlocked && isReader {
					ft.Fatalf("intent 2 violated: blocked user %s has reader on repo:secret\ntuples: %v", u, tuples)
				}
			}
		})
		t.Logf("github model mode=%s iters=%d elapsed=%v (%.2fms/case)", mode, iters, time.Since(start), float64(time.Since(start).Milliseconds())/float64(iters))
		return
	}

	// 1. Buggy model must be caught, shrunk, and replayed deterministically.
	t.Run("buggy_model_leaks_via_parent_wildcard", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestGitHubModelIntents$", "-fuzztape.seed=1")
		cmd.Env = append(os.Environ(), "OPENFGATEST_GITHUB_CHILD=buggy")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected buggy GitHub model to violate intent 2, but passed:\n%s", out)
		}
		s := string(out)
		if !strings.Contains(s, "intent 2 violated:") {
			t.Fatalf("expected intent 2 violation, got:\n%s", s)
		}
		m := replayTokenRe.FindStringSubmatch(s)
		if len(m) < 2 {
			t.Fatalf("missing replay token:\n%s", s)
		}
		token := m[1]
		t.Logf("buggy GitHub model caught; replay token=%s", token)
		for i := range 2 {
			rcmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestGitHubModelIntents$", "-fuzztape.replay="+token)
			rcmd.Env = append(os.Environ(), "OPENFGATEST_GITHUB_CHILD=buggy")
			rout, rerr := rcmd.CombinedOutput()
			if rerr == nil || !strings.Contains(string(rout), "intent 2 violated:") {
				t.Fatalf("replay %d failed to reproduce (err=%v):\n%s", i, rerr, rout)
			}
		}
	})

	// 2. Fixed model must satisfy both intents across all 80 cases.
	t.Run("fixed_model_holds", func(t *testing.T) {
		cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestGitHubModelIntents$", "-fuzztape.seed=1")
		cmd.Env = append(os.Environ(), "OPENFGATEST_GITHUB_CHILD=fixed")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixed GitHub model failed (err=%v):\n%s", err, out)
		}
		t.Logf("fixed GitHub model passed:\n%s", strings.TrimSpace(string(out)))
	})
}
