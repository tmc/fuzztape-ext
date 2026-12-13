package statechart_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/statechart"
)

// notesChart is a notes HTTP API (create, get, delete, list; owners
// only) as a chart. It is total: in every configuration every event
// fires exactly one transition, each event's transitions being a
// document-order decision list that ends in an unguarded fallback.
//
// Context: notes maps id to {owner, body}, ids decimal strings; ids is
// the live ids in creation order; next is the last id handed out; resp
// is the canonical response to the last request: "status:" then, for a
// 2xx with a body, "id=N", "body=TEXT" or "ids=N,M". Event parameters:
// caller (alice, bob, anonymous, mallory), body (an index into
// requestBodies), id.
const notesChart = `
name: "NoteServer"
description: "notes API: create, get, delete, list; owners only"

declarations { name: "notes" type: VARIABLE_TYPE_MAP }
declarations { name: "ids" type: VARIABLE_TYPE_LIST }
declarations { name: "next" type: VARIABLE_TYPE_INT }
declarations { name: "resp" type: VARIABLE_TYPE_STRING }

variables {
  fields { key: "notes" value { struct_value {} } }
  fields { key: "ids" value { list_value {} } }
  fields { key: "next" value { number_value: 0 } }
  fields { key: "resp" value { string_value: "" } }
}

# put(m, k, v) is m with k set to v.
definitions {
  name: "put" params: "m" params: "k" params: "v"
  body { source: "(m.transformList(k2, v2, [k2, v2]).filter(e, e[0] != k) + [[k, v]]).transformMapEntry(i, e, {e[0]: e[1]})" }
}
# authed(c): c presents a valid token.
definitions { name: "authed" params: "c" body { source: "c == 'alice' || c == 'bob'" } }
# bodyText(b): the note text request body b carries, "" if the server
# must reject it.
definitions {
  name: "bodyText" params: "b"
  body { source: "{'0': 'hi', '1': 'multi\\nline ✓', '2': '', '3': '', '4': ''}[b]" }
}
# owns(c, id): note id exists and c owns it.
definitions { name: "owns" params: "c" params: "id" body { source: "id in context.notes && context.notes[id].owner == c" } }

# The response to the last request.
observations { name: "resp" expression { source: "context.resp" } }
# The store: "id=owner:body" for every live note, by ascending id.
observations {
  name: "store"
  expression { source: "context.ids.map(i, i + '=' + context.notes[i].owner + ':' + context.notes[i].body).join(';')" }
}

events {
  label: "create"
  parameters {
    fields { key: "caller" value { list_value {
      values { string_value: "alice" } values { string_value: "bob" }
      values { string_value: "anonymous" } values { string_value: "mallory" } } } }
    fields { key: "body" value { list_value {
      values { string_value: "0" } values { string_value: "1" } values { string_value: "2" }
      values { string_value: "3" } values { string_value: "4" } } } }
  }
}
events {
  label: "get"
  parameters {
    fields { key: "caller" value { list_value {
      values { string_value: "alice" } values { string_value: "bob" }
      values { string_value: "anonymous" } values { string_value: "mallory" } } } }
    fields { key: "id" value { list_value {
      values { string_value: "1" } values { string_value: "2" } values { string_value: "99" } } } }
  }
}
events {
  label: "delete"
  parameters {
    fields { key: "caller" value { list_value {
      values { string_value: "alice" } values { string_value: "bob" }
      values { string_value: "anonymous" } values { string_value: "mallory" } } } }
    fields { key: "id" value { list_value {
      values { string_value: "1" } values { string_value: "2" } values { string_value: "99" } } } }
  }
}
events {
  label: "list"
  parameters {
    fields { key: "caller" value { list_value {
      values { string_value: "alice" } values { string_value: "bob" }
      values { string_value: "anonymous" } values { string_value: "mallory" } } } }
  }
}

root_state {
  label: "__root__"
  type: STATE_TYPE_OR
  children { label: "Running" type: STATE_TYPE_BASIC is_initial: true }
}

transitions { label: "create-unauth" from: "Running" event: "create"
  guard { condition { source: "!authed(event.data.caller)" } }
  actions { body { source: "{'resp': '401:'}" } } }
transitions { label: "create-badreq" from: "Running" event: "create"
  guard { condition { source: "bodyText(event.data.body) == ''" } }
  actions { body { source: "{'resp': '400:'}" } } }
transitions { label: "create-ok" from: "Running" event: "create"
  actions { body { source:
    "cel.bind(id, string(context.next + 1), "
    "{'next': context.next + 1, 'ids': context.ids + [id], "
    " 'notes': put(context.notes, id, {'owner': event.data.caller, 'body': bodyText(event.data.body)}), "
    " 'resp': '201:id=' + id})" } } }

transitions { label: "get-unauth" from: "Running" event: "get"
  guard { condition { source: "!authed(event.data.caller)" } }
  actions { body { source: "{'resp': '401:'}" } } }
transitions { label: "get-notfound" from: "Running" event: "get"
  guard { condition { source: "!owns(event.data.caller, event.data.id)" } }
  actions { body { source: "{'resp': '404:'}" } } }
transitions { label: "get-ok" from: "Running" event: "get"
  actions { body { source: "{'resp': '200:body=' + context.notes[event.data.id].body}" } } }

transitions { label: "delete-unauth" from: "Running" event: "delete"
  guard { condition { source: "!authed(event.data.caller)" } }
  actions { body { source: "{'resp': '401:'}" } } }
transitions { label: "delete-notfound" from: "Running" event: "delete"
  guard { condition { source: "!owns(event.data.caller, event.data.id)" } }
  actions { body { source: "{'resp': '404:'}" } } }
transitions { label: "delete-ok" from: "Running" event: "delete"
  actions { body { source:
    "{'notes': context.notes.transformMap(k, v, k != event.data.id, v), "
    " 'ids': context.ids.filter(i, i != event.data.id), 'resp': '204:'}" } } }

transitions { label: "list-unauth" from: "Running" event: "list"
  guard { condition { source: "!authed(event.data.caller)" } }
  actions { body { source: "{'resp': '401:'}" } } }
transitions { label: "list-ok" from: "Running" event: "list"
  actions { body { source:
    "{'resp': '200:ids=' + context.ids.filter(i, context.notes[i].owner == event.data.caller).join(',')}" } } }
`

// A bug selects a defect planted in noteServer.
type bug string

const (
	noBug   bug = ""
	noOwner bug = "owner" // DELETE does not check that the caller owns the note
	reuseID bug = "reuse" // create numbers a note len(notes)+1, reusing a deleted note's id
)

// noteServer is the notes API the chart describes.
type noteServer struct {
	bug bug

	mu    sync.Mutex
	next  int
	notes map[int]note
}

type note struct{ Owner, Body string }

var noteUsers = map[string]string{"tok-alice": "alice", "tok-bob": "bob"}

func (s *noteServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /notes", s.auth(s.create))
	mux.HandleFunc("GET /notes", s.auth(s.list))
	mux.HandleFunc("GET /notes/{id}", s.auth(s.get))
	mux.HandleFunc("DELETE /notes/{id}", s.auth(s.delete))
	return mux
}

func (s *noteServer) auth(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		user := noteUsers[tok]
		if !ok || user == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h(w, r, user)
	}
}

func (s *noteServer) create(w http.ResponseWriter, r *http.Request, user string) {
	var req struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Body == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.next++
	id := s.next
	if s.bug == reuseID {
		id = len(s.notes) + 1
	}
	s.notes[id] = note{Owner: user, Body: req.Body}
	s.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]int{"id": id})
}

func (s *noteServer) list(w http.ResponseWriter, r *http.Request, user string) {
	s.mu.Lock()
	ids := []int{}
	for id, n := range s.notes {
		if n.Owner == user {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	slices.Sort(ids)
	json.NewEncoder(w).Encode(ids)
}

func (s *noteServer) get(w http.ResponseWriter, r *http.Request, user string) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	s.mu.Lock()
	n, ok := s.notes[id]
	s.mu.Unlock()
	if !ok || n.Owner != user {
		http.NotFound(w, r)
		return
	}
	json.NewEncoder(w).Encode(map[string]string{"body": n.Body})
}

func (s *noteServer) delete(w http.ResponseWriter, r *http.Request, user string) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.notes[id]
	if !ok || (s.bug != noOwner && n.Owner != user) {
		http.NotFound(w, r)
		return
	}
	delete(s.notes, id)
	w.WriteHeader(http.StatusNoContent)
}

// store renders the store as the chart's store observation does.
func (s *noteServer) store() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := slices.Sorted(maps.Keys(s.notes))
	parts := make([]string, len(ids))
	for i, id := range ids {
		n := s.notes[id]
		parts[i] = fmt.Sprintf("%d=%s:%s", id, n.Owner, n.Body)
	}
	return strings.Join(parts, ";")
}

// callerTokens maps a chart caller to the bearer token it sends.
var callerTokens = map[string]string{"alice": "tok-alice", "bob": "tok-bob", "anonymous": "", "mallory": "tok-forged"}

// requestBodies are the POST /notes bodies, indexed by the chart's body
// parameter; the chart's bodyText gives the note each one carries.
var requestBodies = map[string]string{
	"0": `{"body":"hi"}`,
	"1": `{"body":"multi\nline ✓"}`,
	"2": `{"body":""}`,
	"3": `{"body":`,
	"4": `not json`,
}

// request returns the HTTP request e stands for.
func request(e statechart.Event) *http.Request {
	var r *http.Request
	switch e.Name {
	case "create":
		r = httptest.NewRequest("POST", "/notes", strings.NewReader(requestBodies[e.Args["body"]]))
	case "get":
		r = httptest.NewRequest("GET", "/notes/"+e.Args["id"], nil)
	case "delete":
		r = httptest.NewRequest("DELETE", "/notes/"+e.Args["id"], nil)
	case "list":
		r = httptest.NewRequest("GET", "/notes", nil)
	default:
		panic("unknown event " + e.Name)
	}
	if tok := callerTokens[e.Args["caller"]]; tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	return r
}

// canonical renders a response as the chart's resp observation does:
// the status, a colon, and for a 2xx with a body its decoded content.
// Error bodies are not compared.
func canonical(e statechart.Event, code int, b []byte) string {
	bad := func() string { return fmt.Sprintf("%d:undecodable %q", code, b) }
	switch {
	case e.Name == "create" && code == http.StatusCreated:
		var r struct{ ID int }
		if json.Unmarshal(b, &r) != nil {
			return bad()
		}
		return fmt.Sprintf("%d:id=%d", code, r.ID)
	case e.Name == "get" && code == http.StatusOK:
		var r struct{ Body string }
		if json.Unmarshal(b, &r) != nil {
			return bad()
		}
		return fmt.Sprintf("%d:body=%s", code, r.Body)
	case e.Name == "list" && code == http.StatusOK:
		var ids []int
		if json.Unmarshal(b, &ids) != nil {
			return bad()
		}
		s := make([]string, len(ids))
		for i, id := range ids {
			s[i] = strconv.Itoa(id)
		}
		return fmt.Sprintf("%d:ids=%s", code, strings.Join(s, ","))
	}
	return fmt.Sprintf("%d:", code)
}

// notes is one case's system: a server, its handler, the canonical
// response to the last request, and the events applied.
type notes struct {
	srv   *noteServer
	h     http.Handler
	resp  string
	trace []string
}

// do sends e's request to the server and records the response.
func (n *notes) do(e statechart.Event) {
	w := httptest.NewRecorder()
	n.h.ServeHTTP(w, request(e))
	n.resp = canonical(e, w.Code, w.Body.Bytes())
	n.trace = append(n.trace, e.String())
}

// notesAdapter drives a noteServer with bug through a ResponseRecorder.
// last is the system the most recent Init returned.
type notesAdapter struct {
	bug  bug
	last *notes
}

func (a *notesAdapter) Init(*fuzztape.T) *notes {
	s := &noteServer{bug: a.bug, notes: map[int]note{}}
	a.last = &notes{srv: s, h: s.handler()}
	return a.last
}

func (a *notesAdapter) Events(*notes) []statechart.Event { return nil }

func (a *notesAdapter) Apply(t *fuzztape.T, n *notes, e statechart.Event) {
	n.do(e)
	t.Logf("%v -> %s", e, n.resp)
}

func (a *notesAdapter) Observe(t *fuzztape.T, n *notes, name string) string {
	switch name {
	case "resp":
		return n.resp
	case "store":
		return n.srv.store()
	}
	t.Fatalf("unknown observation %s", name)
	return ""
}
