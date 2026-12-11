package browsertest_test

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/browsertest"
)

var profileUsers = []string{"alice", "bob", "carol"}

const profilePageHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Profile Viewer</title></head>
<body>
  <div id="controls">
    <button id="select-alice" type="button">Alice</button>
    <button id="select-bob" type="button">Bob</button>
    <button id="select-carol" type="button">Carol</button>
  </div>
  <div id="selected" data-user=""></div>
  <div id="result" data-user=""></div>
  <script>
    window.__gen = 0;
    window.__settled = 0;
    let latestSeq = 0;
    const fixRace = %t;

    window.__reset = () => {
      window.__gen++;
      window.__settled = 0;
      latestSeq = 0;
      const sel = document.getElementById("selected");
      sel.dataset.user = "";
      sel.textContent = "";
      const res = document.getElementById("result");
      res.dataset.user = "";
      res.textContent = "";
      try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
    };

    async function selectUser(user) {
      const gen = window.__gen;
      const seq = ++latestSeq;
      const sel = document.getElementById("selected");
      sel.dataset.user = user;
      sel.textContent = user;
      try {
        const resp = await fetch("/api/profile?user=" + encodeURIComponent(user) + "&seq=" + seq);
        if (!resp.ok || gen !== window.__gen) return;
        const data = await resp.json();
        if (gen !== window.__gen) return;
        if (fixRace && seq !== latestSeq) {
          return;
        }
        const res = document.getElementById("result");
        res.dataset.user = data.user;
        res.textContent = data.bio;
      } catch (e) {
        // Ignore aborted requests on page reset.
      } finally {
        if (gen === window.__gen) {
          window.__settled++;
        }
      }
    }

    for (const user of ["alice", "bob", "carol"]) {
      document.getElementById("select-" + user).addEventListener("click", () => {
        selectUser(user);
      });
    }
  </script>
</body>
</html>
`

type profileServer struct {
	srv  *httptest.Server
	gate *browsertest.Gate
}

func newProfileServer(fixRace bool) *profileServer {
	gate := browsertest.NewGate()
	mux := http.NewServeMux()
	page := fmt.Sprintf(profilePageHTML, fixRace)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})

	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := r.URL.Query().Get("user")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"user": user,
			"bio":  "Profile for " + user,
		})
	})
	mux.Handle("/api/profile", gate.Wrap(apiHandler))

	return &profileServer{
		srv:  httptest.NewServer(mux),
		gate: gate,
	}
}

func (p *profileServer) close() {
	p.gate.Reset()
	p.srv.Close()
}

type raceState struct {
	b         *browsertest.Browser
	ps        *profileServer
	delivered int
}

func newRaceMachine(b *browsertest.Browser, ps *profileServer, loaded *bool, executions *int) fuzztape.Machine[*raceState] {
	return fuzztape.Machine[*raceState]{
		Init: func(t *fuzztape.T) *raceState {
			if executions != nil {
				*executions++
			}
			ps.gate.Reset()
			if loaded == nil || !*loaded {
				if err := b.Reset(ps.srv.URL); err != nil {
					t.Fatalf("browser reset: %v", err)
				}
				if loaded != nil {
					*loaded = true
				}
			} else {
				if err := b.Eval("window.__reset()", nil); err != nil {
					t.Fatalf("page reset: %v", err)
				}
			}
			t.Cleanup(func() {
				ps.gate.Reset()
			})
			return &raceState{b: b, ps: ps}
		},
		Ops: []fuzztape.Op[*raceState]{
			{
				Name: "click",
				// Stay below Chromium's 6-connection-per-origin HTTP/1.1 limit.
				When: func(s *raceState) bool { return s.ps.gate.Pending() < 4 },
				Apply: func(t *fuzztape.T, s *raceState) {
					user := profileUsers[t.IntN(len(profileUsers))]
					t.RecordArgs(user)
					wantArrived := s.ps.gate.Arrived() + 1
					if err := s.b.Click("#select-" + user); err != nil {
						t.Fatalf("click %s: %v", user, err)
					}
					if err := s.ps.gate.WaitArrived(wantArrived, 5*time.Second); err != nil {
						t.Fatalf("wait fetch for %s: %v", user, err)
					}
				},
			},
			{
				Name: "deliver",
				When: func(s *raceState) bool { return s.ps.gate.Pending() > 0 },
				Apply: func(t *fuzztape.T, s *raceState) {
					idx := t.IntN(s.ps.gate.Pending())
					info, err := s.ps.gate.Deliver(idx)
					if err != nil {
						t.Fatalf("deliver %d: %v", idx, err)
					}
					t.RecordArgs(fmt.Sprintf("%d:%s#%d", idx, info.Query.Get("user"), info.ID))
					s.delivered++
					expr := fmt.Sprintf("window.__settled >= %d", s.delivered)
					if err := s.b.WaitJS(expr, 5*time.Second); err != nil {
						t.Fatalf("wait settled %d: %v", s.delivered, err)
					}
				},
			},
		},
		Check: func(t *fuzztape.T, s *raceState) {
			if s.ps.gate.Pending() != 0 || s.delivered == 0 {
				return
			}
			var dom struct {
				Selected string `json:"selected"`
				Rendered string `json:"rendered"`
			}
			if err := s.b.Eval(`({selected: document.getElementById("selected").dataset.user, rendered: document.getElementById("result").dataset.user})`, &dom); err != nil {
				t.Fatalf("read DOM state: %v", err)
			}
			if dom.Selected != dom.Rendered {
				t.Fatalf("stale UI race: selected=%q rendered=%q (delivered=%d)", dom.Selected, dom.Rendered, s.delivered)
			}
		},
		MaxOps: 12,
		Health: fuzztape.Health{MinCases: 20},
	}
}

var replayTokenRe = regexp.MustCompile(`-fuzztape\.replay=(ft1_[A-Za-z0-9_-]+)`)

func extractReplayToken(out string) string {
	m := replayTokenRe.FindStringSubmatch(out)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

func TestStaleResponseRace(t *testing.T) {
	if mode := os.Getenv("FUZZTAPE_BROWSER_CHILD"); mode != "" {
		dir := t.TempDir()
		t.Chdir(dir)

		b, err := browsertest.Open()
		if err != nil {
			t.Fatalf("open browser: %v", err)
		}
		defer func() { _ = b.Close() }()

		cases := 20
		if raw := os.Getenv("FUZZTAPE_BROWSER_CASES"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				cases = n
			}
		}

		if mode == "replay_suite" {
			buggyPS := newProfileServer(false)
			defer buggyPS.close()
			fixedPS := newProfileServer(true)
			defer fixedPS.close()

			var buggyLoaded, fixedLoaded bool
			for i := 1; i <= 5; i++ {
				t.Run(fmt.Sprintf("replay-%d", i), func(t *testing.T) {
					subDir := t.TempDir()
					t.Chdir(subDir)
					var executions int
					defer func() {
						t.Logf("REPLAY_RUN=%d EXECUTIONS=%d", i, executions)
						if _, err := os.Stat(filepath.Join(subDir, "testdata")); err == nil {
							t.Errorf("unexpected testdata directory created during replay")
						}
					}()
					newRaceMachine(b, buggyPS, &buggyLoaded, &executions).Run(t, cases)
				})
			}
			t.Run("replay-fixed", func(t *testing.T) {
				subDir := t.TempDir()
				t.Chdir(subDir)
				var executions int
				defer func() {
					t.Logf("REPLAY_FIXED EXECUTIONS=%d", executions)
					if _, err := os.Stat(filepath.Join(subDir, "testdata")); err == nil {
						t.Errorf("unexpected testdata directory created during replay")
					}
				}()
				newRaceMachine(b, fixedPS, &fixedLoaded, &executions).Run(t, cases)
			})
			return
		}

		fixRace := mode == "fixed"
		ps := newProfileServer(fixRace)
		defer ps.close()

		if rawSeeds := os.Getenv("FUZZTAPE_BROWSER_SEEDS"); rawSeeds != "" {
			var loaded bool
			for _, part := range strings.Split(rawSeeds, ",") {
				seedStr := strings.TrimSpace(part)
				if seedStr == "" {
					continue
				}
				t.Run("seed-"+seedStr, func(t *testing.T) {
					subDir := t.TempDir()
					t.Chdir(subDir)
					if err := flag.Set("fuzztape.seed", seedStr); err != nil {
						t.Fatalf("set seed %s: %v", seedStr, err)
					}
					var executions int
					defer func() {
						t.Logf("SEED=%s EXECUTIONS=%d", seedStr, executions)
					}()
					newRaceMachine(b, ps, &loaded, &executions).Run(t, cases)
				})
			}
			return
		}

		var executions int
		defer func() {
			t.Logf("EXECUTIONS=%d", executions)
			if os.Getenv("FUZZTAPE_BROWSER_EXPECT_NO_TESTDATA") == "1" {
				if _, err := os.Stat(filepath.Join(dir, "testdata")); err == nil {
					t.Errorf("unexpected testdata directory created during replay")
				}
			}
		}()
		var loaded bool
		newRaceMachine(b, ps, &loaded, &executions).Run(t, cases)
		return
	}

	execPath, err := browsertest.FindBrowser()
	if err != nil {
		t.Skipf("no headless browser available: %v", err)
	}
	t.Logf("browser=%s", execPath)

	runChild := func(mode, timeout string, extraFlags []string, extraEnv ...string) (string, error) {
		args := []string{
			"-test.run", "^TestStaleResponseRace$",
			"-test.v",
			"-test.timeout=" + timeout,
		}
		args = append(args, extraFlags...)
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), "FUZZTAPE_BROWSER_CHILD="+mode)
		cmd.Env = append(cmd.Env, extraEnv...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// Split subtest output by "=== RUN   TestStaleResponseRace/<name>" blocks.
	splitSubtests := func(out string) map[string]string {
		blocks := make(map[string]string)
		const prefix = "=== RUN   TestStaleResponseRace/"
		lines := strings.Split(out, "\n")
		var cur string
		var buf []string
		flush := func() {
			if cur != "" {
				blocks[cur] = strings.Join(buf, "\n")
			}
		}
		for _, line := range lines {
			if strings.HasPrefix(line, prefix) {
				rest := strings.TrimPrefix(line, prefix)
				// Ignore nested case subtests like seed-1/case0002.
				if !strings.Contains(rest, "/") {
					flush()
					cur = strings.TrimSpace(rest)
					buf = []string{line}
					continue
				}
			}
			if cur != "" {
				buf = append(buf, line)
			}
		}
		flush()
		return blocks
	}

	const numSeeds = 10
	buggyBatches := []string{"1,2", "3,4", "5,6", "7,8", "9,10"}
	fixedBatches := []string{"1,2,3,4,5", "6,7,8,9,10"}

	var firstToken string
	var firstOutput string

	t.Run("buggy_detects_stale_response_race", func(t *testing.T) {
		type batchResult struct {
			out string
			err error
		}
		results := make([]batchResult, len(buggyBatches))
		done := make(chan struct{}, len(buggyBatches))
		for i, batch := range buggyBatches {
			go func(idx int, seeds string) {
				defer func() { done <- struct{}{} }()
				out, err := runChild("buggy", "55s", nil, "FUZZTAPE_BROWSER_SEEDS="+seeds, "FUZZTAPE_BROWSER_CASES=25")
				results[idx] = batchResult{out: out, err: err}
			}(i, batch)
		}
		for range buggyBatches {
			<-done
		}

		var allOut strings.Builder
		blocks := make(map[string]string)
		for _, res := range results {
			allOut.WriteString(res.out)
			allOut.WriteByte('\n')
			for k, v := range splitSubtests(res.out) {
				blocks[k] = v
			}
		}
		combined := allOut.String()

		detected := 0
		for seed := 1; seed <= numSeeds; seed++ {
			name := fmt.Sprintf("seed-%d", seed)
			block := blocks[name]
			if block == "" {
				t.Errorf("seed %d: missing subtest output", seed)
				continue
			}
			if !strings.Contains(combined, "--- FAIL: TestStaleResponseRace/"+name+" ") {
				t.Errorf("seed %d: expected stale UI race failure, but did not fail:\n%s", seed, block)
				continue
			}
			if !strings.Contains(block, "stale UI race:") {
				t.Errorf("seed %d: failed without stale UI race message:\n%s", seed, block)
				continue
			}
			tok := extractReplayToken(block)
			if tok == "" {
				t.Errorf("seed %d: missing -fuzztape.replay=ft1_... token in output:\n%s", seed, block)
				continue
			}
			detected++
			if firstToken == "" {
				firstToken = tok
				firstOutput = block
			}
			t.Logf("seed=%d DETECTED token=%s", seed, tok)
		}
		t.Logf("buggy detection: %d/%d seeds", detected, numSeeds)
		if detected != numSeeds {
			t.Fatalf("buggy detection %d/%d, want %d/%d", detected, numSeeds, numSeeds, numSeeds)
		}
		t.Logf("sample shrunk failure output (seed 1):\n%s", firstOutput)
	})

	t.Run("exact_replay_ft1_token_5_of_5", func(t *testing.T) {
		if firstToken == "" {
			t.Fatal("no replay token captured from buggy run")
		}
		out, _ := runChild("replay_suite", "45s", []string{"-fuzztape.replay=" + firstToken})
		blocks := splitSubtests(out)

		const replayRuns = 5
		replayed := 0
		for i := 1; i <= replayRuns; i++ {
			name := fmt.Sprintf("replay-%d", i)
			block := blocks[name]
			if !strings.Contains(out, "--- FAIL: TestStaleResponseRace/"+name+" ") {
				t.Errorf("replay %d/%d: expected failure, got:\n%s", i, replayRuns, block)
				continue
			}
			if !strings.Contains(block, "stale UI race:") {
				t.Errorf("replay %d/%d: missing stale UI race message:\n%s", i, replayRuns, block)
				continue
			}
			if !strings.Contains(block, fmt.Sprintf("REPLAY_RUN=%d EXECUTIONS=1", i)) {
				t.Errorf("replay %d/%d: expected EXECUTIONS=1 (zero search, zero shrink), got:\n%s", i, replayRuns, block)
				continue
			}
			if strings.Contains(block, "unexpected testdata directory") {
				t.Errorf("replay %d/%d: unexpectedly wrote testdata:\n%s", i, replayRuns, block)
				continue
			}
			replayed++
			t.Logf("replay %d/%d: PASS (reproduced exact failure in 1 case)", i, replayRuns)
		}
		t.Logf("ft1_ replay: %d/%d exact reproductions (token=%s)", replayed, replayRuns, firstToken)
		if replayed != replayRuns {
			t.Fatalf("ft1_ replay %d/%d, want %d/%d", replayed, replayRuns, replayRuns, replayRuns)
		}

		fixedBlock := blocks["replay-fixed"]
		if !strings.Contains(out, "--- PASS: TestStaleResponseRace/replay-fixed ") {
			t.Fatalf("fixed page replay of %s did not pass:\n%s", firstToken, fixedBlock)
		}
		if !strings.Contains(fixedBlock, "REPLAY_FIXED EXECUTIONS=1") {
			t.Fatalf("fixed page replay expected EXECUTIONS=1:\n%s", fixedBlock)
		}
		if strings.Contains(fixedBlock, "unexpected testdata directory") {
			t.Fatalf("fixed page replay unexpectedly wrote testdata:\n%s", fixedBlock)
		}
		t.Logf("fixed page replay of %s: PASS in 1 case", firstToken)
	})

	t.Run("fixed_page_zero_false_positives", func(t *testing.T) {
		type batchResult struct {
			out string
			err error
		}
		results := make([]batchResult, len(fixedBatches))
		done := make(chan struct{}, len(fixedBatches))
		for i, batch := range fixedBatches {
			go func(idx int, seeds string) {
				defer func() { done <- struct{}{} }()
				out, err := runChild("fixed", "180s", nil, "FUZZTAPE_BROWSER_SEEDS="+seeds)
				results[idx] = batchResult{out: out, err: err}
			}(i, batch)
		}
		for range fixedBatches {
			<-done
		}

		var allOut strings.Builder
		blocks := make(map[string]string)
		for _, res := range results {
			allOut.WriteString(res.out)
			allOut.WriteByte('\n')
			for k, v := range splitSubtests(res.out) {
				blocks[k] = v
			}
		}
		combined := allOut.String()

		falsePositives := 0
		for seed := 1; seed <= numSeeds; seed++ {
			name := fmt.Sprintf("seed-%d", seed)
			block := blocks[name]
			if !strings.Contains(combined, "--- PASS: TestStaleResponseRace/"+name+" ") {
				falsePositives++
				t.Errorf("seed %d: unexpected failure on fixed page:\n%s", seed, block)
				continue
			}
			t.Logf("seed=%d PASS (0 false positives)", seed)
		}
		t.Logf("fixed false positives: %d/%d seeds", falsePositives, numSeeds)
		if falsePositives != 0 {
			t.Fatalf("fixed false positives %d/%d, want 0/%d", falsePositives, numSeeds, numSeeds)
		}
	})
}
