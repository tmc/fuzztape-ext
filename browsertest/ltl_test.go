package browsertest_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/browsertest"
	"github.com/tmc/fuzztape-ext/ltl"
)

const spinnerPageHTML = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Spinner Demo</title></head>
<body>
  <button id="load-ok" type="button">Load OK</button>
  <button id="load-err" type="button">Load Err</button>
  <div id="spinner" data-loading="0">idle</div>
  <script>
    window.__gen = 0;
    window.__settled = 0;
    const fixSpinner = %t;

    function setLoading(on) {
      const el = document.getElementById("spinner");
      el.dataset.loading = on ? "1" : "0";
      el.textContent = on ? "loading" : "idle";
    }

    window.__reset = () => {
      window.__gen++;
      window.__settled = 0;
      setLoading(false);
    };

    async function load(fail) {
      const gen = window.__gen;
      setLoading(true);
      try {
        const resp = await fetch("/api/work?fail=" + (fail ? "1" : "0"));
        if (gen !== window.__gen) return;
        if (!resp.ok) {
          if (fixSpinner) setLoading(false);
          return;
        }
        await resp.text();
        if (gen === window.__gen) setLoading(false);
      } catch (e) {
        if (fixSpinner && gen === window.__gen) setLoading(false);
      } finally {
        if (gen === window.__gen) window.__settled++;
      }
    }

    document.getElementById("load-ok").addEventListener("click", () => load(false));
    document.getElementById("load-err").addEventListener("click", () => load(true));
  </script>
</body>
</html>
`

type spinnerUI struct {
	Loading bool `json:"loading"`
}

type spinnerState struct {
	b         *browsertest.Browser
	gate      *browsertest.Gate
	mon       *ltl.Monitor[spinnerUI]
	delivered int
}

func newSpinnerServer(fixSpinner bool) (*httptest.Server, *browsertest.Gate) {
	gate := browsertest.NewGate()
	mux := http.NewServeMux()
	page := fmt.Sprintf(spinnerPageHTML, fixSpinner)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
	mux.Handle("/api/work", gate.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fail") == "1" {
			http.Error(w, "upstream error", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})))
	return httptest.NewServer(mux), gate
}

func newSpinnerMachine(b *browsertest.Browser, srv *httptest.Server, gate *browsertest.Gate, loaded *bool) fuzztape.Machine[*spinnerState] {
	loading := ltl.Now("loading", func(s spinnerUI) bool { return s.Loading })
	idle := ltl.Now("idle", func(s spinnerUI) bool { return !s.Loading })
	formula := ltl.Always(ltl.Implies(loading, ltl.Eventually(idle).Within(2)))

	return fuzztape.Machine[*spinnerState]{
		Init: func(t *fuzztape.T) *spinnerState {
			gate.Reset()
			if !*loaded {
				if err := b.Reset(srv.URL); err != nil {
					t.Fatalf("browser reset: %v", err)
				}
				*loaded = true
			} else {
				if err := b.Eval("window.__reset()", nil); err != nil {
					t.Fatalf("page reset: %v", err)
				}
			}
			t.Cleanup(func() { gate.Reset() })
			return &spinnerState{
				b:    b,
				gate: gate,
				mon:  ltl.NewMonitor(formula),
			}
		},
		Ops: []fuzztape.Op[*spinnerState]{
			{
				Name: "click",
				When: func(s *spinnerState) bool { return s.gate.Pending() == 0 },
				Apply: func(t *fuzztape.T, s *spinnerState) {
					fail := t.Bool()
					sel := "#load-ok"
					if fail {
						sel = "#load-err"
					}
					t.RecordArgs(sel)
					want := s.gate.Arrived() + 1
					if err := s.b.Click(sel); err != nil {
						t.Fatalf("click %s: %v", sel, err)
					}
					if err := s.gate.WaitArrived(want, 5*time.Second); err != nil {
						t.Fatalf("wait fetch: %v", err)
					}
				},
			},
			{
				Name: "deliver",
				When: func(s *spinnerState) bool { return s.gate.Pending() > 0 },
				Apply: func(t *fuzztape.T, s *spinnerState) {
					if _, err := s.gate.Deliver(0); err != nil {
						t.Fatalf("deliver: %v", err)
					}
					s.delivered++
					if err := s.b.WaitJS(fmt.Sprintf("window.__settled >= %d", s.delivered), 5*time.Second); err != nil {
						t.Fatalf("wait settled: %v", err)
					}
				},
			},
			{
				Name: "poll",
				When: func(s *spinnerState) bool { return s.gate.Pending() == 0 },
				Apply: func(t *fuzztape.T, s *spinnerState) {
					// Observe the UI again after no request is in flight.
				},
			},
		},
		Check: func(t *fuzztape.T, s *spinnerState) {
			var ui spinnerUI
			if err := s.b.Eval(`({loading: document.getElementById("spinner").dataset.loading === "1"})`, &ui); err != nil {
				t.Fatalf("read spinner: %v", err)
			}
			if err := s.mon.Observe(ui); err != nil {
				t.Fatalf("%v", err)
			}
		},
		MaxOps: 10,
	}
}

// requireBrowser skips the test unless BROWSERTEST_BROWSER=1 is set and
// -short is not given. Tests that launch a browser must call it first.
func requireBrowser(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping browser test in short mode")
	}
	if os.Getenv("BROWSERTEST_BROWSER") != "1" {
		t.Skip("set BROWSERTEST_BROWSER=1 to run browser tests")
	}
}

// TestLTLStuckSpinner proves ltl.Monitor in a live browser test:
// a page that forgets to clear its spinner on HTTP 500 violates
// Always(Implies(loading, Eventually(idle).Within(2))), while the fixed page passes.
func TestLTLStuckSpinner(t *testing.T) {
	if mode := os.Getenv("FUZZTAPE_LTL_CHILD"); mode != "" {
		t.Chdir(t.TempDir())
		b, err := browsertest.Open()
		if err != nil {
			t.Fatalf("open browser: %v", err)
		}
		defer func() { _ = b.Close() }()

		srv, gate := newSpinnerServer(mode == "fixed")
		defer func() {
			gate.Reset()
			srv.Close()
		}()

		var loaded bool
		newSpinnerMachine(b, srv, gate, &loaded).Run(t, 12)
		return
	}
	requireBrowser(t)

	b, err := browsertest.Open()
	if err != nil {
		t.Skipf("browser unavailable: %v", err)
	}
	_ = b.Close()

	// 1. Buggy page must be caught by ltl.Monitor.
	cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestLTLStuckSpinner$", "-fuzztape.seed=1")
	cmd.Env = append(os.Environ(), "FUZZTAPE_LTL_CHILD=buggy")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected buggy spinner page to fail, but it passed:\n%s", out)
	}
	if !strings.Contains(string(out), "ltl: violated at state") {
		t.Fatalf("expected temporal violation, got:\n%s", out)
	}

	// 2. Fixed page must pass.
	cmd = exec.Command(os.Args[0], "-test.v", "-test.run=^TestLTLStuckSpinner$", "-fuzztape.seed=1")
	cmd.Env = append(os.Environ(), "FUZZTAPE_LTL_CHILD=fixed")
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected fixed spinner page to pass, got %v:\n%s", err, out)
	}
}
