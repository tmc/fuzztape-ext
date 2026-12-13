package covbridge

import (
	"crypto/sha256"
	"fmt"
	"strconv"

	"github.com/tmc/covutil"
	"github.com/tmc/covutil/synthetic"
	"github.com/tmc/fuzztape/exp/extcoverage"
)

// Capture records a completed sample before the driver resets its counters.
// The layout must have a build digest and at least one counter. Synthetic
// line i+1 represents counter i. All nonzero values count as one hit.
func Capture(layout extcoverage.Layout, counters []byte) (*covutil.Pod, error) {
	if layout.Digest == "" || len(counters) == 0 || layout.Counters != len(counters) {
		return nil, fmt.Errorf("invalid coverage layout %v for %d counters", layout, len(counters))
	}
	// Include cold counters so all seeds from a build share metadata.
	name := fmt.Sprintf("%x-%d.edges", sha256.Sum256([]byte(layout.Digest)), layout.Counters)
	t := synthetic.NewBasicTracker()
	for i, n := range counters {
		t.Track(name, strconv.Itoa(i+1), n != 0)
	}
	return t.GeneratePod()
}
