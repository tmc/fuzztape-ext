//go:build linux

package netemtest_test

import (
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/netemtest"
)

// TestLinkStatsAndUDPEcho verifies live netem packet dropping and fuzztape.Op
// integration inside an isolated network namespace.
//
// It requires FUZZTAPE_NETEM_ISOLATED=1 so that running go test on a host
// never mutates the host's loopback device.
func TestLinkStatsAndUDPEcho(t *testing.T) {
	if os.Getenv("FUZZTAPE_NETEM_ISOLATED") != "1" {
		t.Skip("set FUZZTAPE_NETEM_ISOLATED=1 inside a dedicated container or netns to run live tc tests")
	}
	if err := netemtest.Available("lo"); err != nil {
		t.Skipf("netem unavailable: %v", err)
	}

	link := &netemtest.Link{Dev: "lo", Seed: 1}
	if err := link.Setup(); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() { _ = link.Clear() })

	// 1. Verify 100% loss drops packets and Stats reports dropped > 0.
	if err := link.Set(netemtest.Impairment{Loss: 100}); err != nil {
		t.Fatalf("Set(loss 100%%): %v", err)
	}
	srv, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer srv.Close()

	cli, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer cli.Close()

	for i := range 5 {
		if _, err := cli.WriteTo([]byte(fmt.Sprintf("pkt-%d", i)), srv.LocalAddr()); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	_, dropped, err := link.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if dropped == 0 {
		t.Fatalf("expected dropped > 0 under 100%% loss, got 0")
	}

	// 2. Clear link and run a small fuzztape machine that toggles impairments
	//    and verifies that clearing the link restores UDP echo delivery.
	if err := link.Set(netemtest.Impairment{}); err != nil {
		t.Fatalf("clear impairment: %v", err)
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := srv.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = srv.WriteTo(buf[:n], addr)
		}
	}()

	type state struct {
		link *netemtest.Link
		seq  int
	}
	shortMenu := []netemtest.Impairment{
		{},
		{Delay: 5 * time.Millisecond},
		{Loss: 50},
		{Loss: 100},
	}
	m := fuzztape.Machine[*state]{
		Init: func(ft *fuzztape.T) *state {
			if err := link.Set(netemtest.Impairment{}); err != nil {
				ft.Fatalf("reset link: %v", err)
			}
			ft.Cleanup(func() {
				if err := link.Set(netemtest.Impairment{}); err != nil {
					ft.Fatalf("clear link: %v", err)
				}
				// After clearing the impairment, a fresh probe must echo back.
				msg := []byte("probe")
				if _, err := cli.WriteTo(msg, srv.LocalAddr()); err != nil {
					ft.Fatalf("probe write: %v", err)
				}
				_ = cli.SetReadDeadline(time.Now().Add(time.Second))
				buf := make([]byte, 64)
				n, _, err := cli.ReadFrom(buf)
				if err != nil || string(buf[:n]) != "probe" {
					ft.Fatalf("probe after clear: n=%d err=%v", n, err)
				}
			})
			return &state{link: link}
		},
		Ops: []fuzztape.Op[*state]{
			{
				Name: "send",
				Apply: func(ft *fuzztape.T, s *state) {
					s.seq++
					_, _ = cli.WriteTo([]byte(fmt.Sprintf("m%d", s.seq)), srv.LocalAddr())
					_ = cli.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
					buf := make([]byte, 64)
					_, _, _ = cli.ReadFrom(buf)
				},
			},
			netemtest.Op("netem", func(s *state) *netemtest.Link { return s.link }, shortMenu),
		},
		MaxOps: 6,
	}
	m.Run(t, 8)
}
