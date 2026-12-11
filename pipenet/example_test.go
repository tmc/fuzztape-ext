package pipenet_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/pipenet"
)

// A server and client over a pipe. In a test, run this inside
// synctest.Test, where timeouts and a Fault's delays cost no real time.
func ExampleServe() {
	s := pipenet.Serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: hello\n\ndata: world\n\n")
	}))
	defer s.Close()

	// Drop the connection after the first 130 bytes: the response
	// header and the first event, but only part of the second.
	resp, err := s.Client(pipenet.Fault{Cut: 130}).Get("http://pipe/events")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer resp.Body.Close()
	events := pipenet.NewEventReader(resp.Body)
	for {
		ev, err := events.Next()
		if err != nil {
			fmt.Println(err)
			break
		}
		fmt.Println(ev.Data)
	}
	// Output:
	// hello
	// unexpected EOF
}

// DrawFault takes a connection's fault from the tape: here a cut after
// 100 bytes, reads of at most 8 bytes, and a one-second wait before
// each.
func ExampleDrawFault() {
	f := pipenet.DrawFault(fuzztape.New([]byte{2, 2, 2}), 100, 8, time.Second)
	fmt.Printf("%+v\n", f)
	// Output:
	// {Cut:100 Chunk:8 Delay:1s}
}

func ExampleEventReader() {
	r := pipenet.NewEventReader(strings.NewReader("id: 1\nevent: token\ndata: a\ndata: b\n\n: keep-alive\n\n"))
	for {
		ev, err := r.Next()
		if err != nil {
			fmt.Println(err)
			break
		}
		fmt.Printf("id=%q event=%q data=%q\n", ev.ID, ev.Event, ev.Data)
	}
	// Output:
	// id="1" event="token" data="a\nb"
	// EOF
}
