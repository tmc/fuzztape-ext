package netemtest

import (
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestImpairmentStringAndArgs(t *testing.T) {
	tests := []struct {
		name     string
		im       Impairment
		wantStr  string
		wantArgs []string
	}{
		{"zero", Impairment{}, "none", nil},
		{"delay", Impairment{Delay: 50 * time.Millisecond}, "delay 50ms", []string{"delay", "50ms"}},
		{"loss", Impairment{Loss: 25}, "loss 25%", []string{"loss", "25%"}},
		{"dup", Impairment{Dup: 10}, "duplicate 10%", []string{"duplicate", "10%"}},
		{"reorder", Impairment{Delay: 20 * time.Millisecond, Reorder: 50}, "delay 20ms reorder 50%", []string{"delay", "20ms", "reorder", "50%"}},
		{"rate", Impairment{Rate: 64}, "rate 64kbit", []string{"rate", "64kbit"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.im.String(); got != tt.wantStr {
				t.Errorf("String() = %q, want %q", got, tt.wantStr)
			}
			if got := tt.im.args(); !slices.Equal(got, tt.wantArgs) {
				t.Errorf("args() = %q, want %q", got, tt.wantArgs)
			}
		})
	}
}

func TestLinkAddArgs(t *testing.T) {
	l := &Link{Dev: "lo", Seed: 42}
	got := l.addArgs(Impairment{Loss: 50})
	want := []string{"qdisc", "add", "dev", "lo", "root", "netem", "limit", "100000", "seed", "42", "loss", "50%"}
	if !slices.Equal(got, want) {
		t.Fatalf("addArgs = %q, want %q", got, want)
	}

	lNoSeed := &Link{Dev: "lo"}
	gotNoSeed := lNoSeed.addArgs(Impairment{})
	wantNoSeed := []string{"qdisc", "add", "dev", "lo", "root", "netem", "limit", "100000"}
	if !slices.Equal(gotNoSeed, wantNoSeed) {
		t.Fatalf("addArgs(no seed) = %q, want %q", gotNoSeed, wantNoSeed)
	}
}

func TestVerifyShow(t *testing.T) {
	okOut := []byte("qdisc netem 8001: root refcnt 2 limit 100000 delay 50ms loss 10% seed 1\n")
	if err := verifyShow(Impairment{Delay: 50 * time.Millisecond, Loss: 10}, okOut); err != nil {
		t.Fatalf("verifyShow valid: %v", err)
	}
	if err := verifyShow(Impairment{Delay: 50 * time.Millisecond}, okOut); err == nil {
		t.Fatal("verifyShow accepted stale loss option")
	}
}

func TestParseStats(t *testing.T) {
	sample := []byte("qdisc netem 8001: root refcnt 2 limit 100000\n Sent 12345 bytes 42 pkt (dropped 7, overlimits 0 requeues 0)\n")
	sent, dropped, err := parseStats(sample)
	if err != nil {
		t.Fatalf("parseStats: %v", err)
	}
	if sent != 42 || dropped != 7 {
		t.Fatalf("parseStats = (%d, %d), want (42, 7)", sent, dropped)
	}
	if _, _, err := parseStats([]byte("no counters here")); err == nil {
		t.Fatal("parseStats accepted invalid output")
	}
}

func TestParseIproute2Version(t *testing.T) {
	tests := []struct {
		in      string
		maj     int
		min     int
		wantOK  bool
		hasSeed bool
	}{
		{"tc utility, iproute2-6.15.0\n", 6, 15, true, true},
		{"tc utility, iproute2-6.1.0, libbpf 1.3.0\n", 6, 1, true, false},
		{"tc utility, iproute2-7.0.0\n", 7, 0, true, true},
		{"unknown\n", 0, 0, false, false},
	}
	for _, tt := range tests {
		maj, min, ok := parseIproute2Version([]byte(tt.in))
		if ok != tt.wantOK || maj != tt.maj || min != tt.min {
			t.Errorf("parseIproute2Version(%q) = (%d,%d,%v), want (%d,%d,%v)", tt.in, maj, min, ok, tt.maj, tt.min, tt.wantOK)
		}
		if ok {
			hasSeed := maj > 6 || (maj == 6 && min >= 15)
			if hasSeed != tt.hasSeed {
				t.Errorf("hasSeed(%q) = %v, want %v", tt.in, hasSeed, tt.hasSeed)
			}
		}
	}
}

func TestOpPanicsOnEmptyMenu(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on empty menu")
		}
	}()
	Op("netem", func(l *Link) *Link { return l }, nil)
}

func TestAvailableNonLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("non-linux check")
	}
	if err := Available("lo"); err == nil {
		t.Fatal("Available succeeded on non-linux")
	}
}
