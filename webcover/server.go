package webcover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tmc/covutil"
)

type server struct {
	cmd      *exec.Cmd
	input    io.WriteCloser
	output   *json.Decoder
	url      string
	tmp      string
	loader   *covutil.BatchLoader
	previous *covutil.Profile
}

func startServer(ctx context.Context, path string) (*server, error) {
	// Keep the runtime's startup and exit files apart from interval pods.
	tmp, err := os.MkdirTemp("", "webcover-go-")
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path)
	cmd.Env = append(os.Environ(), "GOCOVERDIR="+tmp)
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		os.RemoveAll(tmp)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	s := &server{cmd: cmd, input: input, output: json.NewDecoder(output), tmp: tmp, loader: covutil.NewBatchLoader()}
	if err := s.output.Decode(&s.url); err != nil {
		return nil, errors.Join(fmt.Errorf("read server URL: %w", err), s.close())
	}
	u, err := url.Parse(s.url)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" {
		return nil, errors.Join(fmt.Errorf("invalid backend URL %q", s.url), s.close())
	}
	return s, nil
}

func (s *server) close() error {
	// EOF requests orderly shutdown. A stuck handler can prevent the
	// backend from draining even after it has read EOF.
	s.input.Close()
	timer := time.AfterFunc(3*time.Second, func() { s.cmd.Process.Kill() })
	defer timer.Stop()
	return errors.Join(s.cmd.Wait(), os.RemoveAll(s.tmp))
}

func (s *server) snapshot(root, name string, step *Step) error {
	scratch, err := os.MkdirTemp(s.tmp, "snapshot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if err := json.NewEncoder(s.input).Encode(scratch); err != nil {
		return err
	}
	var requests []string
	if err := s.output.Decode(&requests); err != nil {
		return fmt.Errorf("read backend snapshot: %w", err)
	}
	before := s.loader.Stats()
	next, err := s.loader.LoadPodDir(scratch)
	if err != nil {
		return err
	}
	if s.loader.Stats().CounterFiles != before.CounterFiles+1 {
		return errors.New("expected one backend counter file")
	}
	p, err := interval(s.previous, next)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err := covutil.WriteProfileToDirectory(dir, p); err != nil {
		return fmt.Errorf("write backend interval: %w", err)
	}
	s.previous = next
	step.Pod = name
	step.Requests = requests
	for _, pkg := range p.Meta.Packages {
		keys := pkg.FunctionKeys()
		for i, f := range pkg.Functions {
			counts := p.Counters[keys[i]]
			for j, u := range f.Units {
				hit := j < len(counts) && counts[j] > 0
				step.Blocks = append(step.Blocks, Block{"go", f.SrcFile, f.FuncName, int(u.StartLine), int(u.StartCol), int(u.EndLine), int(u.EndCol), hit})
			}
		}
	}
	return nil
}

// interval subtracts counts, not hit sets. A hot block can be hit again
// in the next interval. Keep next intact as the next baseline.
func interval(prev, next *covutil.Profile) (*covutil.Profile, error) {
	if next.Meta.Mode != covutil.ModeAtomic || next.Meta.Granularity != covutil.GranularityBlock || len(next.Meta.Packages) == 0 {
		return nil, errors.New("backend must have atomic block coverage")
	}
	if err := next.Meta.ValidateCounters(next.Counters); err != nil {
		return nil, err
	}
	if prev == nil {
		return next, nil
	}
	if prev.Meta.FileHash != next.Meta.FileHash {
		return nil, errors.New("backend coverage metadata changed")
	}
	p := *next
	p.Counters = maps.Clone(next.Counters)
	for key, old := range prev.Counters {
		counts := next.Counters[key]
		if len(counts) != len(old) {
			return nil, fmt.Errorf("backend counter shape changed for %v", key)
		}
		delta := make([]uint32, len(counts))
		for i, n := range counts {
			if n < old[i] {
				return nil, fmt.Errorf("backend counter decreased for %v at %d", key, i)
			}
			delta[i] = n - old[i]
		}
		p.Counters[key] = delta
	}
	return &p, nil
}
