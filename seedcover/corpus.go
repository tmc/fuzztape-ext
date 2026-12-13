package seedcover

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmc/covutil"
)

// A Seed names a coverage subdirectory.
type Seed string

// A Block identifies a coverage unit within a build.
type Block struct {
	Function covutil.PkgFuncKey
	File     string
	Index    int // zero-based unit index in Function
	Span     covutil.CoverableUnit
}

// A Corpus indexes seeds from one instrumented build.
type Corpus struct {
	blocks []Block
	hits   map[Block][]Seed
	seeds  []Seed
}

// LoadCorpus reads one coverage pod per immediate subdirectory of dir.
// It rejects missing counters and mixed builds. Non-directory files are ignored.
func LoadCorpus(dir string) (*Corpus, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	loader := covutil.NewBatchLoader()
	c := &Corpus{hits: make(map[Block][]Seed)}
	var hash [16]byte
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		before := loader.Stats()
		p, err := loader.LoadPodDir(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("load seed %q: %w", name, err)
		}
		if loader.Stats().CounterFiles == before.CounterFiles {
			return nil, fmt.Errorf("seed %q has no counters", name)
		}
		if len(c.seeds) == 0 {
			hash = p.Meta.FileHash
			for _, pkg := range p.Meta.Packages {
				keys := pkg.FunctionKeys()
				for i, f := range pkg.Functions {
					for j, u := range f.Units {
						c.blocks = append(c.blocks, Block{keys[i], f.SrcFile, j, u})
					}
				}
			}
		} else if p.Meta.FileHash != hash {
			return nil, fmt.Errorf("seed %q has different coverage metadata", name)
		}
		seed := Seed(name)
		c.seeds = append(c.seeds, seed)
		for _, b := range c.blocks {
			counts := p.Counters[b.Function]
			if len(counts) > b.Index && counts[b.Index] != 0 {
				c.hits[b] = append(c.hits[b], seed)
			}
		}
	}
	if len(c.seeds) == 0 {
		return nil, fmt.Errorf("no seed directories in %s", dir)
	}
	return c, nil
}

// Blocks returns all instrumented blocks in metadata order, including misses.
func (c *Corpus) Blocks() []Block { return slices.Clone(c.blocks) }

// WhoHits returns the seeds that reached b, sorted by name.
func (c *Corpus) WhoHits(b Block) []Seed { return slices.Clone(c.hits[b]) }

// Distill greedily selects seeds covering all observed hits. Each step
// picks the seed covering the most remaining blocks, breaking ties by name.
// It does not preserve failures or other properties absent from coverage.
func (c *Corpus) Distill() []Seed {
	bySeed := make(map[Seed][]int)
	for i, b := range c.blocks {
		seeds := c.hits[b]
		for _, s := range seeds {
			bySeed[s] = append(bySeed[s], i)
		}
	}
	gain := make(map[Seed]int)
	for s, blocks := range bySeed {
		gain[s] = len(blocks)
	}
	covered := make(map[Block]bool)
	var keep []Seed
	for len(covered) < len(c.hits) {
		var best Seed
		for _, s := range c.seeds {
			if gain[s] > gain[best] {
				best = s
			}
		}
		keep = append(keep, best)
		for _, i := range bySeed[best] {
			b := c.blocks[i]
			if covered[b] {
				continue
			}
			covered[b] = true
			for _, s := range c.hits[b] {
				gain[s]--
			}
		}
	}
	return keep
}
