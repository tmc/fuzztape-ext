//go:build linux

package nvbitcover

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestTargetPlantedBugNative compiles tool/ragged_scale.cu into both a buggy
// twin (-DTARGET_FIXED=0) and a fixed twin (-DTARGET_FIXED=1) inside
// t.TempDir(), runs both across targetCorpus() under NVBit instrumentation,
// and verifies:
//   - Buggy twin fails the CPU reference oracle on ragged mode-2 inputs.
//   - Fixed twin passes the CPU reference oracle with 0 false positives.
//   - Both twins pass NVBit CheckLiveness and show branch coverage growth
//     between mode 0 and mode 2.
//
// Gated on NVBITTEST_NATIVE=1, NVBIT_PATH, nvcc, and an accessible CUDA GPU.
func TestTargetPlantedBugNative(t *testing.T) {
	if os.Getenv(EnvNativeGate) != "1" {
		t.Skip("native target test skipped: set NVBITTEST_NATIVE=1 and NVBIT_PATH")
	}
	inst, err := LocateNVBit("")
	if err != nil {
		t.Skipf("native target test skipped: %v", err)
	}
	nvcc, err := FindNVCC("")
	if err != nil {
		t.Skipf("native target test skipped: %v", err)
	}
	if smi, err := exec.LookPath("nvidia-smi"); err == nil {
		if out, err := exec.Command(smi, "-L").CombinedOutput(); err != nil || !strings.Contains(string(out), "GPU ") {
			t.Skipf("native target test skipped: no GPU detected via nvidia-smi: %v %s", err, strings.TrimSpace(string(out)))
		}
	}

	arch := strings.TrimSpace(os.Getenv("NVBITTEST_GPU_ARCH"))
	if arch == "" {
		arch = "sm_121a"
	}

	pkgDir, err := PackageDir()
	if err != nil {
		t.Fatalf("PackageDir: %v", err)
	}
	targetCU := filepath.Join(pkgDir, "tool", "ragged_scale.cu")
	workDir := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// 1. Build libnvbit_bb_cov.so outside the repo.
	tBuildStart := time.Now()
	toolSO, err := BuildTool(ctx, BuildConfig{
		NVBitPath: inst.CoreDir,
		OutDir:    workDir,
		Arch:      arch,
		NVCC:      nvcc,
	})
	if err != nil {
		t.Fatalf("BuildTool: %v", err)
	}
	toolBuildDur := time.Since(tBuildStart)

	// 2. Compile buggy (-DTARGET_FIXED=0) and fixed (-DTARGET_FIXED=1) twins.
	compileTwin := func(name string, fixed int) (string, time.Duration) {
		t.Helper()
		binPath := filepath.Join(workDir, name)
		start := time.Now()
		flag := "-DTARGET_FIXED=0"
		if fixed != 0 {
			flag = "-DTARGET_FIXED=1"
		}
		out, err := exec.CommandContext(ctx, nvcc, "-arch="+arch, "-O2", flag, "-o", binPath, targetCU).CombinedOutput()
		if err != nil {
			t.Fatalf("compile %s (%s): %v\n%s", name, flag, err, out)
		}
		return binPath, time.Since(start)
	}

	buggyBin, buggyBuildDur := compileTwin("ragged_scale_buggy", 0)
	fixedBin, fixedBuildDur := compileTwin("ragged_scale_fixed", 1)

	runTwin := func(label, binPath string, corpus []targetInput) (mismatches int, firstFail string, merged CoverageMap, byName map[string]*CoverageMap, elapsed time.Duration) {
		t.Helper()
		byName = make(map[string]*CoverageMap, len(corpus))
		start := time.Now()
		for _, tc := range corpus {
			covFile := filepath.Join(workDir, label+"_"+tc.Name+".cov")
			var stdout, stderr bytes.Buffer
			cmd := exec.CommandContext(ctx, binPath)
			cmd.Stdin = strings.NewReader(encodeTargetInput(tc))
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			cmd.Env = HarnessEnv(os.Environ(), toolSO, covFile, false)
			if err := cmd.Run(); err != nil {
				t.Fatalf("%s/%s exec: %v\nstdout:\n%s\nstderr:\n%s", label, tc.Name, err, stdout.String(), stderr.String())
			}
			got, err := decodeTargetOutput(stdout.String())
			if err != nil {
				t.Fatalf("%s/%s decode: %v\nstdout:\n%s\nstderr:\n%s", label, tc.Name, err, stdout.String(), stderr.String())
			}
			want := referenceRaggedTile(tc)
			if !slices.Equal(got, want) {
				mismatches++
				if firstFail == "" {
					firstFail = tc.Name
				}
			}

			cm, err := ParseFile(covFile)
			if err != nil {
				t.Fatalf("%s/%s ParseFile: %v", label, tc.Name, err)
			}
			if err := cm.CheckLiveness(); err != nil {
				t.Fatalf("%s/%s CheckLiveness: %v", label, tc.Name, err)
			}
			if cm.Kernel("nvbittest_ragged_tile") == nil {
				t.Fatalf("%s/%s missing kernel nvbittest_ragged_tile", label, tc.Name)
			}
			byName[tc.Name] = cm
			merged.Merge(cm)
		}
		elapsed = time.Since(start)
		return mismatches, firstFail, merged, byName, elapsed
	}

	corpus := targetCorpus()

	// 3. Buggy twin must trigger deterministic oracle failures and show NVBit coverage growth.
	bugDetected, firstFail, bugMerged, bugByName, bugRunDur := runTwin("buggy", buggyBin, corpus)
	if bugDetected == 0 {
		t.Fatalf("buggy twin (TARGET_FIXED=0) passed all %d corpus inputs; expected planted bug detection", len(corpus))
	}
	bugMode0 := bugByName["mode0_full32"]
	bugMode2 := bugByName["mode2_ragged37"]
	if bugMode2.DiffBlocks(bugMode0) == 0 && bugMerged.CoveredBlocks() <= bugMode0.CoveredBlocks() {
		t.Fatalf("buggy twin NVBit coverage did not grow from mode0 (%d BBs) to mode2/merged (%d/%d BBs)",
			bugMode0.CoveredBlocks(), bugMode2.CoveredBlocks(), bugMerged.CoveredBlocks())
	}

	// 4. Fixed twin must have 0 false positives across the full corpus.
	fixedFP, firstFP, fixedMerged, fixedByName, fixedRunDur := runTwin("fixed", fixedBin, corpus)
	if fixedFP != 0 {
		t.Fatalf("fixed twin (TARGET_FIXED=1) had %d false positives (first: %s)", fixedFP, firstFP)
	}
	fixedMode0 := fixedByName["mode0_full32"]
	fixedMode2 := fixedByName["mode2_ragged37"]
	if fixedMode2.DiffBlocks(fixedMode0) == 0 && fixedMerged.CoveredBlocks() <= fixedMode0.CoveredBlocks() {
		t.Fatalf("fixed twin NVBit coverage did not grow from mode0 (%d BBs) to mode2/merged (%d/%d BBs)",
			fixedMode0.CoveredBlocks(), fixedMode2.CoveredBlocks(), fixedMerged.CoveredBlocks())
	}

	t.Logf("NVBITTEST_TARGET_PASS arch=%s corpus=%d buggy_detected=%d first_fail=%s fixed_false_positives=%d "+
		"buggy_bbs=%d/%d buggy_edges=%d fixed_bbs=%d/%d fixed_edges=%d "+
		"timings(tool_build=%s buggy_build=%s fixed_build=%s buggy_run=%s fixed_run=%s)",
		arch, len(corpus), bugDetected, firstFail, fixedFP,
		bugMerged.CoveredBlocks(), bugMerged.TotalBlocks(), bugMerged.CoveredEdges(),
		fixedMerged.CoveredBlocks(), fixedMerged.TotalBlocks(), fixedMerged.CoveredEdges(),
		toolBuildDur.Round(time.Millisecond),
		buggyBuildDur.Round(time.Millisecond),
		fixedBuildDur.Round(time.Millisecond),
		bugRunDur.Round(time.Millisecond),
		fixedRunDur.Round(time.Millisecond))
}
