package schedule_test

import (
	"testing"
	"time"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/schedule"
	"github.com/tmc/fuzztape/exp/prop"
)

func TestDrawTimedMonotonic(t *testing.T) {
	prop.Check(t, 40, func(ft *fuzztape.T) {
		timing := schedule.Timing{Unit: 50 * time.Millisecond, MaxStep: 500 * time.Millisecond}
		s := schedule.Draw(ft, 6, timing, func(ft *fuzztape.T) (string, bool) {
			return "ping", true
		})
		if s.Len() > 6 {
			ft.Fatalf("Len() = %d, want <= 6", s.Len())
		}
		var prev time.Duration
		for i, ev := range s.Events {
			if ev.At <= prev {
				ft.Fatalf("event %d At=%v not strictly greater than prev=%v", i, ev.At, prev)
			}
			if ev.At%timing.Unit != 0 {
				ft.Fatalf("event %d At=%v not a multiple of %v", i, ev.At, timing.Unit)
			}
			prev = ev.At
		}
	})
}

func TestDrawUntimedAndSkip(t *testing.T) {
	prop.Check(t, 30, func(ft *fuzztape.T) {
		cancelled := false
		s := schedule.Draw(ft, 5, schedule.Timing{}, func(ft *fuzztape.T) (string, bool) {
			if ft.Bool() {
				if cancelled {
					return "", false
				}
				cancelled = true
				return "cancel", true
			}
			return "op", true
		})
		cancels := 0
		for _, ev := range s.Events {
			if ev.At != 0 {
				ft.Fatalf("untimed event has At=%v", ev.At)
			}
			if ev.Value == "cancel" {
				cancels++
			}
		}
		if cancels > 1 {
			ft.Fatalf("saw %d cancels, want <= 1", cancels)
		}
	})
}

func TestDrawSlice(t *testing.T) {
	prop.Check(t, 30, func(ft *fuzztape.T) {
		got := schedule.DrawSlice(ft, 4, func(ft *fuzztape.T) int { return ft.IntN(10) })
		if len(got) > 4 {
			ft.Fatalf("len = %d, want <= 4", len(got))
		}
	})
}
