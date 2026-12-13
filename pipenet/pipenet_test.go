package pipenet_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/pipenet"
)

func TestServe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := pipenet.Serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "hello %s", r.URL.Path)
		}))
		defer s.Close()
		c := s.Client(pipenet.Fault{})
		for range 3 { // reuses the kept-alive connection
			resp, err := c.Get("http://pipe/x")
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || string(b) != "hello /x" {
				t.Fatalf("body = %q, %v", b, err)
			}
		}
	})
}

// stream is a handler writing n server-sent events, recording the
// error of the write that failed, if any.
type stream struct {
	n int

	mu  sync.Mutex
	err error
}

func (s *stream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	for i := range s.n {
		if _, err := fmt.Fprintf(w, "id: %d\ndata: token %d\n\n", i, i); err != nil {
			s.setErr(err)
			return
		}
		if err := rc.Flush(); err != nil {
			s.setErr(err)
			return
		}
	}
}

func (s *stream) setErr(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

func (s *stream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// TestCut drops an event stream at every byte offset until one is late
// enough not to matter. Every earlier cut must reach the client as an
// unexpected EOF after whole events only, never a truncated event, and
// every server handler must return, which the bubble's exit check
// enforces.
func TestCut(t *testing.T) {
	const events = 20
	full := -1
	for cut := 1; ; cut++ {
		var got int
		var readErr error
		h := &stream{n: events}
		synctest.Test(t, func(t *testing.T) {
			s := pipenet.Serve(h)
			resp, err := s.Client(pipenet.Fault{Cut: cut}).Get("http://pipe/")
			if err == nil {
				er := pipenet.NewEventReader(resp.Body)
				for {
					ev, err := er.Next()
					if err != nil {
						readErr = err
						break
					}
					if want := fmt.Sprintf("token %d", got); ev.Data != want || ev.ID != fmt.Sprint(got) {
						t.Fatalf("cut %d: event %d = %+v, want data %q", cut, got, ev, want)
					}
					got++
				}
				resp.Body.Close()
			}
			s.Close()
			synctest.Wait()
		})
		if readErr == io.EOF {
			if got != events {
				t.Fatalf("cut %d: clean end after %d of %d events", cut, got, events)
			}
			full = cut
			break
		}
		// A cut after the last event but before the end of the
		// chunked body is still a cut, reported as the body's error:
		// the client cannot tell the stream was complete.
		if got < events && readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			t.Fatalf("cut %d: %d events, then %v; want io.ErrUnexpectedEOF", cut, got, readErr)
		}
	}
	if full < 0 {
		t.Fatal("no cut was late enough to read the whole stream")
	}
	t.Logf("first cut to read the whole stream: %d bytes", full)
}

// TestSlowReaderTimesOut holds up a server with a write timeout behind
// a client that waits ten seconds before each 16-byte read. Over an
// unbuffered pipe the server can write no faster than the client
// reads, so the timeout fires, in virtual time, partway through the
// response: if early enough, in its header.
func TestSlowReaderTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &stream{n: 1000}
		s := pipenet.Serve(h)
		s.HTTP.WriteTimeout = time.Minute
		defer s.Close()
		start := time.Now()
		resp, err := s.Client(pipenet.Fault{Chunk: 16, Delay: 10 * time.Second}).Get("http://pipe/")
		if err == nil {
			_, err = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		if err == nil {
			t.Fatal("client read the whole stream from a server that timed out")
		}
		synctest.Wait()
		if !errors.Is(h.Err(), os.ErrDeadlineExceeded) {
			t.Fatalf("handler error = %v, want os.ErrDeadlineExceeded", h.Err())
		}
		if el := time.Since(start); el < time.Minute || el > 2*time.Minute {
			t.Fatalf("stream ended after %v of virtual time, want just past the 1m write timeout", el)
		}
	})
}

func TestListenerClose(t *testing.T) {
	l := pipenet.Listen()
	l.Close()
	l.Close() // idempotent
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept after Close = %v, want net.ErrClosed", err)
	}
	if _, err := l.Dial(context.Background(), pipenet.Fault{}); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Dial after Close = %v, want net.ErrClosed", err)
	}
}

func TestDialContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := pipenet.Listen() // nobody accepts
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := l.Dial(ctx, pipenet.Fault{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Dial = %v, want context.DeadlineExceeded", err)
		}
	})
}

func TestDrawFault(t *testing.T) {
	for _, tt := range []struct {
		name string
		tape []byte
		want pipenet.Fault
	}{
		{"zero", nil, pipenet.Fault{}},
		{"max", []byte{2, 2, 2}, pipenet.Fault{Cut: 100, Chunk: 8, Delay: time.Second}},
		{"one", []byte{1, 1, 1}, pipenet.Fault{Cut: 1, Chunk: 1, Delay: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := pipenet.DrawFault(fuzztape.New(tt.tape), 100, 8, time.Second); got != tt.want {
				t.Errorf("DrawFault = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestEventReader(t *testing.T) {
	for _, tt := range []struct {
		name    string
		in      string
		want    []pipenet.Event
		wantErr error
	}{
		{"empty", "", nil, io.EOF},
		{"one", "data: a\n\n", []pipenet.Event{{Data: "a"}}, io.EOF},
		{"multiline", "data: a\ndata: b\n\n", []pipenet.Event{{Data: "a\nb"}}, io.EOF},
		{"crlf", "data: a\r\n\r\n", []pipenet.Event{{Data: "a"}}, io.EOF},
		{"noSpace", "data:a\n\n", []pipenet.Event{{Data: "a"}}, io.EOF},
		{"comment", ": ping\n\ndata: a\n\n", []pipenet.Event{{Data: "a"}}, io.EOF},
		{"typed", "event: done\ndata: x\n\n", []pipenet.Event{{Event: "done", Data: "x"}}, io.EOF},
		{"idPersists", "id: 7\ndata: a\n\ndata: b\n\n", []pipenet.Event{{ID: "7", Data: "a"}, {ID: "7", Data: "b"}}, io.EOF},
		{"noData", "event: x\n\ndata: a\n\n", []pipenet.Event{{Data: "a"}}, io.EOF},
		{"cutInEvent", "data: a\n\ndata: b\n", []pipenet.Event{{Data: "a"}}, io.ErrUnexpectedEOF},
		{"cutInLine", "data: a\n\nda", []pipenet.Event{{Data: "a"}}, io.ErrUnexpectedEOF},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := pipenet.NewEventReader(strings.NewReader(tt.in))
			var got []pipenet.Event
			var err error
			for {
				var ev pipenet.Event
				if ev, err = r.Next(); err != nil {
					break
				}
				got = append(got, ev)
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) || err != tt.wantErr {
				t.Errorf("events %v, %v; want %v, %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}
