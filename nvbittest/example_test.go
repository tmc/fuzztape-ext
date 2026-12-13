package nvbittest_test

import (
	"fmt"
	"strings"

	"github.com/tmc/fuzztape-ext/nvbittest"
)

func ExampleEdgeIndex() {
	id0 := nvbittest.BlockID("branch_kernel", 0)
	id1 := nvbittest.BlockID("branch_kernel", 1)
	_, next0 := nvbittest.EdgeIndex(0, id0)
	idx01, _ := nvbittest.EdgeIndex(next0, id1)
	_, next1 := nvbittest.EdgeIndex(0, id1)
	idx10, _ := nvbittest.EdgeIndex(next1, id0)
	fmt.Printf("distinct=%v in_range=%v\n",
		idx01 != idx10,
		idx01 >= 0 && idx01 < nvbittest.MapSize && idx10 >= 0 && idx10 < nvbittest.MapSize)
	// Output:
	// distinct=true in_range=true
}

func ExampleParse() {
	const raw = `NVBITCOV 1
KERNEL 0 2 0 3 branch_kernel
BB 0 0 0x0 101 5 4
BB 0 1 0x50 102 3 2
BB 0 2 0x80 103 4 0
EDGE 101 4
EDGE 115 2
END
`
	m, err := nvbittest.Parse(strings.NewReader(raw))
	if err != nil {
		panic(err)
	}
	if err := m.CheckLiveness(); err != nil {
		panic(err)
	}
	k := m.Kernel("branch_kernel")
	fmt.Printf("kernel=%s launches=%d bbs=%d/%d edges=%d bitmap=%v counters=%d\n",
		k.Name, k.Launches, k.CoveredBlocks(), k.TotalBlocks(), m.CoveredEdges(), k.BlockBitmap(), len(m.Counters()))
	// Output:
	// kernel=branch_kernel launches=2 bbs=2/3 edges=2 bitmap=[3 2 0] counters=65536
}

func ExampleMarkCoverage() {
	const raw = `NVBITCOV 1
KERNEL 0 1 0 2 branch_kernel
BB 0 0 0x0 101 5 4
BB 0 1 0x50 102 3 0
EDGE 101 4
END
`
	m, err := nvbittest.Parse(strings.NewReader(raw))
	if err != nil {
		panic(err)
	}
	tab, err := nvbittest.NewExtCovTable(m.ExtCovLayout(nvbittest.DefaultExtCovSlots))
	if err != nil {
		panic(err)
	}
	if err := nvbittest.MarkCoverage(tab, m); err != nil {
		panic(err)
	}
	fmt.Printf("slots=%d digest_prefix=%s\n", tab.Layout().Counters, tab.Layout().Digest[:7])
	// Output:
	// slots=4096 digest_prefix=sha256:
}
