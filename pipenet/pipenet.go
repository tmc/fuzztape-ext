// Package pipenet serves HTTP over in-memory pipes, so a server and its
// clients run inside one [testing/synctest] bubble, in virtual time,
// with tape-driven faults on the connection.
//
// A real listener is outside the bubble: its goroutines block in the
// network poller, which the bubble cannot see as durably blocked, so
// time never advances on its own and a test of a timeout either waits
// for real or does not run in a bubble at all. A [Listener] hands out
// [net.Pipe] connections instead. Every read, write and deadline is
// then a channel operation or a timer the bubble controls: a server
// with a one-minute write timeout times out in no real time, and the
// bubble's exit check reports any goroutine a handler or client left
// behind.
//
// A [Fault] makes a client connection misbehave as real ones do:
// dropped mid-stream after a number of bytes, read in small pieces, or
// read slowly. [DrawFault] draws one from the tape, so a shrunk failing
// input names the byte offset of the disconnect that breaks a stream.
// [EventReader] reads a server-sent event stream.
package pipenet

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/tmc/fuzztape"
)

// A Listener is a [net.Listener] whose connections are the server ends
// of [net.Pipe] pairs, created by its Dial method.
type Listener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

// Listen returns a new Listener.
func Listen() *Listener {
	return &Listener{conns: make(chan net.Conn), done: make(chan struct{})}
}

// Accept waits for and returns the server end of the next connection.
// After Close it returns [net.ErrClosed].
func (l *Listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close stops the listener. Connections already accepted stay open.
func (l *Listener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

// Addr returns a placeholder address.
func (l *Listener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// Dial connects to the listener, returning the client end of a new
// pipe with f applied to it. It ignores network and addr, so it can
// serve as an [http.Transport] DialContext. It fails with
// [net.ErrClosed] once the listener is closed, and with ctx's error if
// ctx ends before the connection is accepted.
func (l *Listener) Dial(ctx context.Context, f Fault) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return &faultConn{Conn: client, f: f}, nil
	case <-l.done:
		err := net.ErrClosed
		client.Close()
		server.Close()
		return nil, err
	case <-ctx.Done():
		client.Close()
		server.Close()
		return nil, ctx.Err()
	}
}

// A Fault describes how a client connection misbehaves. The zero Fault
// is a well-behaved connection.
type Fault struct {
	// Cut, if positive, drops the connection once the client has read
	// Cut bytes: its next read reports io.EOF, as from a peer that hung
	// up, and the server's writes fail.
	Cut int

	// Chunk, if positive, limits each client read to Chunk bytes.
	Chunk int

	// Delay is how long the client waits before each read. Over a
	// pipe, which has no buffer, a slow reader holds up the server's
	// writes.
	Delay time.Duration
}

// DrawFault draws a Fault from the tape, with Cut in [0, maxCut], Chunk
// in [0, maxChunk] and Delay in [0, maxDelay]. A zero tape draws the
// zero Fault.
func DrawFault(t *fuzztape.Tape, maxCut, maxChunk int, maxDelay time.Duration) Fault {
	return Fault{
		Cut:   t.IntN(max(maxCut, 0) + 1),
		Chunk: t.IntN(max(maxChunk, 0) + 1),
		Delay: fuzztape.Duration(0, max(maxDelay, 0))(t),
	}
}

type faultConn struct {
	net.Conn
	f Fault

	mu   sync.Mutex
	read int
}

func (c *faultConn) Read(p []byte) (int, error) {
	if c.f.Delay > 0 {
		time.Sleep(c.f.Delay)
	}
	if c.f.Chunk > 0 && len(p) > c.f.Chunk {
		p = p[:c.f.Chunk]
	}
	c.mu.Lock()
	read := c.read
	c.mu.Unlock()
	if c.f.Cut > 0 {
		left := c.f.Cut - read
		if left <= 0 {
			c.Conn.Close()
			return 0, io.EOF
		}
		if len(p) > left {
			p = p[:left]
		}
	}
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	c.read += n
	c.mu.Unlock()
	return n, err
}

// A Server is an [http.Server] serving on a Listener.
type Server struct {
	Listener *Listener
	HTTP     *http.Server

	served chan struct{}
}

// Serve starts an HTTP server for h on a new Listener. Configure it,
// for example its timeouts, through the returned Server's HTTP field
// before making requests. Close it before the bubble ends.
func Serve(h http.Handler) *Server {
	s := &Server{
		Listener: Listen(),
		HTTP:     &http.Server{Handler: h},
		served:   make(chan struct{}),
	}
	go func() {
		defer close(s.served)
		s.HTTP.Serve(s.Listener)
	}()
	return s
}

// Client returns an HTTP client whose every connection to s has fault
// f applied.
func (s *Server) Client(f Fault) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return s.Listener.Dial(ctx, f)
		},
	}}
}

// Close closes the server, its listener and every connection, and
// waits for the server to stop serving. A client's goroutines for a
// connection end when the server closes it, so after Close none of
// either side's goroutines outlive the test.
func (s *Server) Close() error {
	err := s.HTTP.Close()
	<-s.served
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return err
}
