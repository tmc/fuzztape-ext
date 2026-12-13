package webcover

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/tmc/covutil"
	"github.com/tmc/covutil/scripttest"
	"github.com/tmc/covutil/synthetic"
)

// Export line projections alongside the lossless report. Use a separate
// pod per layer so that a synthetic file never shares a Go counter table.
func export(root, dir string, sc *Script) error {
	for _, step := range sc.Steps {
		if step.Status == "skipped" || step.Status == "not-run" {
			continue
		}
		m := scripttest.CommandManifest{SchemaVersion: 1, Index: step.Line, Cmd: fmt.Sprintf("%s:%d %s", sc.File, step.Line, step.Command), Args: []string{}, PodStatus: "ok"}
		if step.Status == "fail" {
			m.ExitCode = 1
		}
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return err
		}
		manifest := func(path string) error { return os.WriteFile(filepath.Join(path, "manifest.json"), data, 0600) }
		if step.Pod != "" {
			if err := manifest(filepath.Join(root, step.Pod)); err != nil {
				return err
			}
		}
		t := synthetic.NewBasicTracker()
		for _, other := range sc.Steps {
			t.Track(sc.File, strconv.Itoa(other.Line), other == step)
		}
		for _, b := range step.Blocks {
			if b.Layer == "go" {
				continue
			}
			for line := b.Line; line <= b.EndLine; line++ {
				t.Track(b.File, strconv.Itoa(line), b.Hit)
			}
		}
		p, err := t.GeneratePod()
		if err != nil {
			return err
		}
		p.ID = fmt.Sprintf("cmd-%d", step.Line)
		parent := filepath.Join(root, dir, "frontend")
		if err := covutil.WritePodToDirectory(parent, p); err != nil {
			return err
		}
		if err := manifest(filepath.Join(parent, p.ID)); err != nil {
			return err
		}
	}
	return nil
}
