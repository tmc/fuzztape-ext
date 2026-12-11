package covcounter

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// ErrUnsupportedFormat is returned (wrapped) by Decode for counter data with
// an unknown magic, version, or counter flavor.
var ErrUnsupportedFormat = errors.New("covcounter: unsupported counter format")

var magic = [4]byte{0x00, 'c', 'w', 'm'}

const (
	version1    = 1
	ctrRaw      = 1
	ctrULeb128  = 2
	headerSize  = 32
	segHdrSize  = 16
	footerSize  = 16
	maxStrTab   = 1 << 28
	maxFuncSize = 1 << 28
)

// BlockID names one coverage counter in a binary.
type BlockID struct {
	MetaHash [16]byte
	PkgID    uint32
	FuncID   uint32
	Unit     uint32
}

// Universe interns block identities into dense uint32 bit indices.
// It is safe for concurrent use. The zero value is not usable; use
// NewUniverse.
type Universe struct {
	// AllowPkg, if non-nil, is consulted once per package of each decoded
	// file; counters of packages for which it returns false are ignored.
	// It must be set before the Universe is used.
	AllowPkg func(metaHash [16]byte, pkgIdx uint32) bool

	// AllowFile, if non-nil, filters blocks in the textfmt fallback by
	// source file path. It must be set before the Universe is used.
	AllowFile func(path string) bool

	mu    sync.Mutex
	ids   map[BlockID]uint32
	names map[string]uint32
}

// NewUniverse returns an empty Universe.
func NewUniverse() *Universe {
	return &Universe{ids: make(map[BlockID]uint32), names: make(map[string]uint32)}
}

// Index returns the dense index for id, assigning one if needed.
func (u *Universe) Index(id BlockID) uint32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	n, ok := u.ids[id]
	if !ok {
		n = uint32(len(u.ids) + len(u.names))
		u.ids[id] = n
	}
	return n
}

func (u *Universe) nameIndex(name string) uint32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	n, ok := u.names[name]
	if !ok {
		n = uint32(len(u.ids) + len(u.names))
		u.names[name] = n
	}
	return n
}

// Len returns the number of distinct blocks seen so far.
func (u *Universe) Len() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.ids) + len(u.names)
}

// BitSet is a growable set of uint32 values. The zero value is empty.
// A BitSet is not safe for concurrent use.
type BitSet struct {
	w []uint64
}

// Add adds id and reports whether it was newly added.
func (b *BitSet) Add(id uint32) bool {
	i := int(id >> 6)
	if i >= len(b.w) {
		b.w = append(b.w, make([]uint64, i+1-len(b.w))...)
	}
	m := uint64(1) << (id & 63)
	if b.w[i]&m != 0 {
		return false
	}
	b.w[i] |= m
	return true
}

// Has reports whether id is in the set.
func (b *BitSet) Has(id uint32) bool {
	i := int(id >> 6)
	return i < len(b.w) && b.w[i]&(1<<(id&63)) != 0
}

// Union adds all elements of other and returns the number newly added.
func (b *BitSet) Union(other *BitSet) int {
	if other == nil {
		return 0
	}
	if len(other.w) > len(b.w) {
		b.w = append(b.w, make([]uint64, len(other.w)-len(b.w))...)
	}
	n := 0
	for i, w := range other.w {
		n += bits.OnesCount64(w &^ b.w[i])
		b.w[i] |= w
	}
	return n
}

// Intersect returns a new set holding the elements in both b and other.
func (b *BitSet) Intersect(other *BitSet) *BitSet {
	r := &BitSet{}
	if other == nil {
		return r
	}
	n := min(len(b.w), len(other.w))
	r.w = make([]uint64, n)
	for i := range n {
		r.w[i] = b.w[i] & other.w[i]
	}
	return r
}

// Contains reports whether every element of sub is in b.
func (b *BitSet) Contains(sub *BitSet) bool {
	if sub == nil {
		return true
	}
	for i, w := range sub.w {
		var have uint64
		if i < len(b.w) {
			have = b.w[i]
		}
		if w&^have != 0 {
			return false
		}
	}
	return true
}

// Count returns the number of elements.
func (b *BitSet) Count() int {
	n := 0
	for _, w := range b.w {
		n += bits.OnesCount64(w)
	}
	return n
}

// Clone returns a copy of b.
func (b *BitSet) Clone() *BitSet {
	return &BitSet{w: append([]uint64(nil), b.w...)}
}

// Diff returns the number of elements of b that are not in seen.
func (b *BitSet) Diff(seen *BitSet) int {
	n := 0
	for i, w := range b.w {
		if seen != nil && i < len(seen.w) {
			w &^= seen.w[i]
		}
		n += bits.OnesCount64(w)
	}
	return n
}

// Decode reads one binary counter stream and returns the set of executed
// counters, indexed through u. It returns an error wrapping
// ErrUnsupportedFormat if the magic, version, or counter flavor is unknown.
func Decode(r io.Reader, u *Universe) (*BitSet, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("covcounter: read: %w", err)
	}
	if len(data) < 4 || !bytes.Equal(data[:4], magic[:]) {
		return nil, fmt.Errorf("%w: bad magic", ErrUnsupportedFormat)
	}
	if len(data) < headerSize {
		return nil, fmt.Errorf("covcounter: short header")
	}
	if v := binary.LittleEndian.Uint32(data[4:]); v != version1 {
		return nil, fmt.Errorf("%w: version %d", ErrUnsupportedFormat, v)
	}
	var hash [16]byte
	copy(hash[:], data[8:24])
	flavor := data[24]
	if flavor != ctrRaw && flavor != ctrULeb128 {
		return nil, fmt.Errorf("%w: counter flavor %d", ErrUnsupportedFormat, flavor)
	}
	var bo binary.ByteOrder = binary.LittleEndian
	if data[25] != 0 {
		bo = binary.BigEndian
	}
	if len(data) < headerSize+footerSize {
		return nil, fmt.Errorf("covcounter: truncated file")
	}
	ft := data[len(data)-footerSize:]
	if !bytes.Equal(ft[:4], magic[:]) {
		return nil, fmt.Errorf("covcounter: bad footer magic")
	}
	nseg := bo.Uint32(ft[8:])

	d := &decoder{data: data, pos: headerSize, flavor: flavor, bo: bo}
	allow := map[uint32]bool{}
	set := &BitSet{}
	for s := uint32(0); s < nseg; s++ {
		if s > 0 {
			d.pos += footerSize
		}
		if err := d.segment(hash, u, allow, set); err != nil {
			return nil, err
		}
	}
	return set, nil
}

type decoder struct {
	data   []byte
	pos    int
	flavor byte
	bo     binary.ByteOrder
}

var errTrunc = errors.New("covcounter: truncated segment")

func (d *decoder) u32() (uint32, error) {
	if d.flavor == ctrRaw {
		if d.pos+4 > len(d.data) {
			return 0, errTrunc
		}
		v := d.bo.Uint32(d.data[d.pos:])
		d.pos += 4
		return v, nil
	}
	var v uint64
	for shift := uint(0); ; shift += 7 {
		if d.pos >= len(d.data) || shift > 63 {
			return 0, errTrunc
		}
		b := d.data[d.pos]
		d.pos++
		v |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return uint32(v), nil
		}
	}
}

func (d *decoder) segment(hash [16]byte, u *Universe, allow map[uint32]bool, set *BitSet) error {
	if d.pos+segHdrSize > len(d.data) {
		return errTrunc
	}
	nfn := d.bo.Uint64(d.data[d.pos:])
	strLen := int(d.bo.Uint32(d.data[d.pos+8:]))
	argLen := int(d.bo.Uint32(d.data[d.pos+12:]))
	d.pos += segHdrSize
	if strLen > maxStrTab || argLen > maxStrTab || d.pos+strLen+argLen > len(d.data) {
		return errTrunc
	}
	d.pos += strLen + argLen
	d.pos = (d.pos + 3) &^ 3
	for range nfn {
		nc, err := d.u32()
		if err != nil {
			return err
		}
		pkg, err := d.u32()
		if err != nil {
			return err
		}
		fn, err := d.u32()
		if err != nil {
			return err
		}
		if nc > maxFuncSize {
			return fmt.Errorf("covcounter: bad counter count %d", nc)
		}
		ok := true
		if u.AllowPkg != nil {
			var found bool
			if ok, found = allow[pkg]; !found {
				ok = u.AllowPkg(hash, pkg)
				allow[pkg] = ok
			}
		}
		for i := uint32(0); i < nc; i++ {
			v, err := d.u32()
			if err != nil {
				return err
			}
			if v != 0 && ok {
				set.Add(u.Index(BlockID{hash, pkg, fn, i}))
			}
		}
	}
	return nil
}

// runCovdata runs "go tool covdata textfmt" over dir. It is a variable so
// tests can observe it.
var runCovdata = func(dir string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "covcounter")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	// covdata treats -o=- as a file named "-", so write to a temp file.
	outFile := filepath.Join(tmp, "textfmt")
	cmd := exec.Command("go", "tool", "covdata", "textfmt", "-i="+dir, "-o="+outFile)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("covcounter: covdata textfmt: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return os.ReadFile(outFile)
}

// ReadDir returns the union of counters executed in all covcounters.* files
// in dir. It uses Decode and, if any file has an unsupported format, falls
// back to ReadDirFallback and reports usedFallback.
func ReadDir(dir string, u *Universe) (set *BitSet, usedFallback bool, err error) {
	files, err := filepath.Glob(filepath.Join(dir, "covcounters.*"))
	if err != nil {
		return nil, false, err
	}
	set = &BitSet{}
	for _, f := range files {
		s, err := decodeFile(f, u)
		if errors.Is(err, ErrUnsupportedFormat) {
			s, err := ReadDirFallback(dir, u)
			return s, true, err
		}
		if err != nil {
			return nil, false, err
		}
		set.Union(s)
	}
	return set, false, nil
}

func decodeFile(name string, u *Universe) (*BitSet, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s, err := Decode(f, u)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return s, nil
}

// ReadDirFallback reads dir through "go tool covdata textfmt", which needs
// the covmeta.* files alongside the counters. Blocks with a nonzero count
// become bits keyed by file position.
func ReadDirFallback(dir string, u *Universe) (*BitSet, error) {
	out, err := runCovdata(dir)
	if err != nil {
		return nil, err
	}
	set := &BitSet{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		// file:l.c,l.c numStmt count
		sp := strings.LastIndexByte(line, ' ')
		if sp < 0 {
			return nil, fmt.Errorf("covcounter: bad textfmt line %q", line)
		}
		count, err := strconv.ParseUint(line[sp+1:], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("covcounter: bad textfmt line %q", line)
		}
		sp2 := strings.LastIndexByte(line[:sp], ' ')
		if sp2 < 0 {
			return nil, fmt.Errorf("covcounter: bad textfmt line %q", line)
		}
		if count == 0 {
			continue
		}
		pos := line[:sp2]
		if u.AllowFile != nil {
			file := pos
			if i := strings.LastIndexByte(pos, ':'); i >= 0 {
				file = pos[:i]
			}
			if !u.AllowFile(file) {
				continue
			}
		}
		set.Add(u.nameIndex(pos))
	}
	return set, sc.Err()
}
