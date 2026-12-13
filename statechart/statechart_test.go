package statechart_test

import (
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape/corpus"
	"github.com/tmc/fuzztape-exp/statechart"
)

func parse(t testing.TB, text string) *statechart.Chart {
	t.Helper()
	c, err := statechart.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAlphabet(t *testing.T) {
	c := parse(t, notesChart)
	ev := c.Events()
	// create: 4 callers × 5 bodies; get and delete: 4 × 3 ids; list: 4.
	if len(ev) != 48 {
		t.Fatalf("%d events, want 48", len(ev))
	}
	for i, want := range map[int]string{
		0:  "create(body=0,caller=alice)",
		1:  "create(body=0,caller=bob)",
		20: "get(caller=alice,id=1)",
		47: "list(caller=mallory)",
	} {
		if got := ev[i].String(); got != want {
			t.Errorf("Events()[%d] = %s, want %s", i, got, want)
		}
	}
	if got, want := strings.Join(c.Observations(), ","), "resp,store"; got != want {
		t.Errorf("Observations() = %s, want %s", got, want)
	}
}

func TestNewErrors(t *testing.T) {
	tests := []struct {
		name, text, want string
	}{
		{"syntax", `name: `, "parse chart"},
		{"not a list", strings.Replace(turnstileChart, `events { label: "coin" }`,
			`events { label: "coin" parameters { fields { key: "n" value { string_value: "1" } } } }`, 1),
			"event coin: parameter n: values are not a list"},
		{"not a string", strings.Replace(turnstileChart, `events { label: "coin" }`,
			`events { label: "coin" parameters { fields { key: "n" value { list_value { values { number_value: 1 } } } } } }`, 1),
			"event coin: parameter n: value 1 is not a string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := statechart.Parse([]byte(tt.text))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Parse: %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

// TestNotesPinned steps the chart and the fixed server through one
// hand-written sequence and checks both against the expected responses.
func TestNotesPinned(t *testing.T) {
	c := parse(t, notesChart)
	ev := map[string]statechart.Event{}
	for _, e := range c.Events() {
		ev[e.String()] = e
	}
	steps := []struct{ event, resp, store string }{
		{"create(body=0,caller=alice)", "201:id=1", "1=alice:hi"},
		{"create(body=2,caller=alice)", "400:", "1=alice:hi"},
		{"create(body=0,caller=mallory)", "401:", "1=alice:hi"},
		{"create(body=1,caller=bob)", "201:id=2", "1=alice:hi;2=bob:multi\nline ✓"},
		{"list(caller=alice)", "200:ids=1", ""},
		{"get(caller=bob,id=1)", "404:", ""},
		{"get(caller=bob,id=2)", "200:body=multi\nline ✓", ""},
		{"delete(caller=bob,id=1)", "404:", "1=alice:hi;2=bob:multi\nline ✓"},
		{"delete(caller=anonymous,id=1)", "401:", ""},
		{"delete(caller=alice,id=1)", "204:", "2=bob:multi\nline ✓"},
		{"get(caller=alice,id=99)", "404:", ""},
		{"list(caller=alice)", "200:ids=", ""},
		{"create(body=0,caller=alice)", "201:id=3", "2=bob:multi\nline ✓;3=alice:hi"},
	}
	m, err := c.Start()
	if err != nil {
		t.Fatal(err)
	}
	sys := new(notesAdapter).Init(nil)
	for _, s := range steps {
		e, ok := ev[s.event]
		if !ok {
			t.Fatalf("no event %s", s.event)
		}
		if _, err := m.Step(e); err != nil {
			t.Fatal(err)
		}
		got, err := m.Observe("resp")
		if err != nil {
			t.Fatal(err)
		}
		sys.do(e)
		if got != s.resp || sys.resp != s.resp {
			t.Errorf("%s: chart %q, server %q, want %q", s.event, got, sys.resp, s.resp)
		}
		if s.store == "" {
			continue
		}
		st, err := m.Observe("store")
		if err != nil {
			t.Fatal(err)
		}
		if st != s.store || sys.srv.store() != s.store {
			t.Errorf("%s: chart store %q, server store %q, want %q", s.event, st, sys.srv.store(), s.store)
		}
	}
}

// gapChart is notesChart without list-unauth and with list-ok guarded,
// so a list from anonymous or mallory fires no transition.
func gapChart(t *testing.T) *statechart.Chart {
	s := notesChart
	i := strings.Index(s, `transitions { label: "list-unauth"`)
	j := strings.Index(s, `transitions { label: "list-ok"`)
	if i < 0 || j < 0 {
		t.Fatal("list transitions not found")
	}
	s = s[:i] + strings.Replace(s[j:], `event: "list"`, `event: "list"
  guard { condition { source: "authed(event.data.caller)" } }`, 1)
	return parse(t, s)
}

// randomTapes returns n deterministic random 64-byte inputs.
func randomTapes(n int) [][]byte {
	r := rand.New(rand.NewPCG(3, 4))
	tapes := make([][]byte, n)
	for i := range tapes {
		b := make([]byte, 64)
		for j := range b {
			b[j] = byte(r.Uint32())
		}
		tapes[i] = b
	}
	return tapes
}

// TestStrict checks that the machine draws events the chart does not
// handle and reports them. On the full chart, with no bug, every input
// passes; on the gap chart, inputs that list as anonymous or mallory
// fail, and nothing else does.
func TestStrict(t *testing.T) {
	tapes := randomTapes(2000)
	full := statechart.Machine(parse(t, notesChart), &notesAdapter{})
	for i, d := range tapes {
		if res := full.Exec(d); res.Failure != nil {
			t.Fatalf("full chart, input %d: %v", i, res.Failure)
		}
	}
	gap := statechart.Machine(gapChart(t), &notesAdapter{})
	want := regexp.MustCompile(`^apply \(op \d+\): chart: list\(caller=(anonymous|mallory)\): unspecified in \[Running __root__\]$`)
	failed := 0
	for i, d := range tapes {
		res := gap.Exec(d)
		if res.Failure == nil {
			continue
		}
		failed++
		if msg := res.Failure.Error(); !want.MatchString(msg) {
			t.Fatalf("gap chart, input %d: %s, want a match for %s", i, msg, want)
		}
	}
	t.Logf("gap chart: %d of %d inputs fail", failed, len(tapes))
	if failed == 0 {
		t.Errorf("gap chart: no input failed; the unhandled list events were never drawn")
	}
}

// TestCounterexample runs Machine.Run, in a child process, against a
// server with a planted bug, and checks the shrunk input it saves: it
// must fail as fail says and be 1-minimal, failing no longer if any one
// of its requests is removed. Where the bug has a single shortest
// counterexample that every seed reaches, trace pins it. The reuse bug
// has none such: from some seeds the shrinker stops at a 1-minimal
// 4-request input that only a removal and an id change together would
// shorten.
func TestCounterexample(t *testing.T) {
	if b := os.Getenv("STATECHART_BUG"); b != "" {
		t.Chdir(os.Getenv("STATECHART_DIR"))
		m := statechart.Machine(parse(t, notesChart), &notesAdapter{bug: bug(b)})
		m.Name, m.MaxOps = "notes", 12
		m.Run(t, 2000)
		return
	}
	tests := []struct {
		bug   bug
		trace []string
		fail  string
	}{
		{noOwner, []string{
			"create(body=0,caller=bob)",
			"delete(caller=alice,id=1)",
		}, `^check \(op 1\): resp: system "204:", chart "404:" in \[Running __root__\]$`},
		{reuseID, nil,
			`^check \(op [23]\): resp: system "201:id=([12])", chart "201:id=([23])" in \[Running __root__\]$`},
	}
	c := parse(t, notesChart)
	for _, tt := range tests {
		t.Run(string(tt.bug), func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^TestCounterexample$", "-test.v", "-fuzztape.seed=1")
			cmd.Env = append(os.Environ(), "STATECHART_BUG="+string(tt.bug), "STATECHART_DIR="+dir)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("child passed; want a failure:\n%s", out)
			}
			tapes, err := corpus.Seeds(filepath.Join(dir, "testdata", "fuzz", "notes"))
			if err != nil {
				t.Fatal(err)
			}
			if len(tapes) != 1 {
				t.Fatalf("%d saved inputs, want 1:\n%s", len(tapes), out)
			}
			a := &notesAdapter{bug: tt.bug}
			res := statechart.Machine(c, a).Exec(tapes[0])
			got := strings.Join(a.last.trace, " ")
			t.Logf("shrunk trace: %s", got)
			if tt.trace != nil && got != strings.Join(tt.trace, " ") {
				t.Errorf("shrunk trace %s, want %s", got, strings.Join(tt.trace, " "))
			}
			if res.Failure == nil {
				t.Fatal("saved input passes")
			}
			if msg := res.Failure.Error(); !regexp.MustCompile(tt.fail).MatchString(msg) {
				t.Errorf("failure %s, want a match for %s", msg, tt.fail)
			}
			evs := events(t, c, a.last.trace)
			if !replayFails(c, tt.bug, evs) {
				t.Fatalf("replaying %s passes", got)
			}
			if i := shorter(c, tt.bug, evs); i >= 0 {
				t.Errorf("shrunk trace is not 1-minimal: it still fails without request %d (%v)", i, evs[i])
			}
			// The minimality check must see a padded trace.
			pad := append([]statechart.Event{{Name: "list", Args: map[string]string{"caller": "alice"}}}, evs...)
			if shorter(c, tt.bug, pad) != 0 {
				t.Errorf("minimality check accepts %v", pad)
			}
		})
	}
}

// events returns the events of c named by names, in Event.String form.
func events(t *testing.T, c *statechart.Chart, names []string) []statechart.Event {
	t.Helper()
	byName := map[string]statechart.Event{}
	for _, e := range c.Events() {
		byName[e.String()] = e
	}
	evs := make([]statechart.Event, len(names))
	for i, n := range names {
		e, ok := byName[n]
		if !ok {
			t.Fatalf("no event %s", n)
		}
		evs[i] = e
	}
	return evs
}

// replayFails reports whether stepping c and a server with b through
// evs fails as the machine would: the chart handles no transition, or
// an observation differs after some step.
func replayFails(c *statechart.Chart, b bug, evs []statechart.Event) bool {
	m, err := c.Start()
	if err != nil {
		return true
	}
	a := &notesAdapter{bug: b}
	sys := a.Init(nil)
	for _, e := range evs {
		if _, err := m.Step(e); err != nil {
			return true
		}
		sys.do(e)
		for _, name := range c.Observations() {
			want, err := m.Observe(name)
			if err != nil || a.Observe(nil, sys, name) != want {
				return true
			}
		}
	}
	return false
}

// shorter returns the index of the first request of evs whose removal
// leaves a failing trace, or -1 if there is none.
func shorter(c *statechart.Chart, b bug, evs []statechart.Event) int {
	for i := range evs {
		if replayFails(c, b, slices.Concat(evs[:i], evs[i+1:])) {
			return i
		}
	}
	return -1
}

// offerAdapter is turnstileAdapter with the events the system offers
// fixed to offer.
type offerAdapter struct {
	turnstileAdapter
	offer []statechart.Event
	trace []string
}

func (a *offerAdapter) Events(*turnstile) []statechart.Event { return a.offer }

func (a *offerAdapter) Apply(t *fuzztape.T, s *turnstile, e statechart.Event) {
	a.trace = append(a.trace, e.String())
	a.turnstileAdapter.Apply(t, s, e)
}

// TestAdapterEvents checks that ops are drawn from the adapter's events
// when it offers any, that an offered event the chart does not handle
// fails, and that an empty offer applies nothing.
func TestAdapterEvents(t *testing.T) {
	c := parse(t, turnstileChart)
	tests := []struct {
		name  string
		offer []statechart.Event
		trace string
		fail  string
	}{
		{"subset", []statechart.Event{{Name: "push"}}, "push push push push", ""},
		{"unknown", []statechart.Event{{Name: "kick"}}, "", "apply (op 0): chart: kick: unspecified in [Locked __root__]"},
		{"empty", []statechart.Event{}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &offerAdapter{offer: tt.offer}
			res := statechart.Machine(c, a).Exec([]byte{0, 0, 0, 0, 0, 0, 0, 0})
			if got := strings.Join(a.trace, " "); got != tt.trace {
				t.Errorf("applied %q, want %q", got, tt.trace)
			}
			got := ""
			if res.Failure != nil {
				got = res.Failure.Error()
			}
			if got != tt.fail {
				t.Errorf("failure %q, want %q", got, tt.fail)
			}
		})
	}
}
