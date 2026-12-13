//go:build linux

package nvbitcover

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// branchingProbeCU is a self-contained CUDA probe with three mutually
// exclusive control-flow branches selected by mode, used to verify
// intra-kernel basic-block differentiation without any external Go CUDA deps.
const branchingProbeCU = `#include <cstdio>
#include <cstdlib>
#include <cuda_runtime.h>

extern "C" __global__ void nvbittest_branch_probe(float* out, int n, int mode) {
    int i = blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= n) {
        return;
    }
    float v = static_cast<float>(i + 1);
    if (mode == 0) {
        out[i] = v * 2.0f + 1.0f;
    } else if (mode == 1) {
        float t = v * v;
        out[i] = t - 3.0f;
    } else {
        float acc = v;
        for (int k = 0; k < 4; ++k) {
            acc = acc * 0.5f + 1.0f;
        }
        out[i] = acc;
    }
}

int main(int argc, char** argv) {
    if (argc < 2) {
        std::fprintf(stderr, "usage: probe <mode>\n");
        return 2;
    }
    int mode = std::atoi(argv[1]);
    constexpr int n = 64;
    float* d_out = nullptr;
    if (cudaMalloc(&d_out, n * sizeof(float)) != cudaSuccess) {
        std::fprintf(stderr, "cudaMalloc failed\n");
        return 3;
    }
    nvbittest_branch_probe<<<2, 32>>>(d_out, n, mode);
    if (cudaDeviceSynchronize() != cudaSuccess) {
        std::fprintf(stderr, "cudaDeviceSynchronize failed\n");
        cudaFree(d_out);
        return 4;
    }
    float h_out[n] = {};
    if (cudaMemcpy(h_out, d_out, n * sizeof(float), cudaMemcpyDeviceToHost) != cudaSuccess) {
        std::fprintf(stderr, "cudaMemcpy failed\n");
        cudaFree(d_out);
        return 5;
    }
    cudaFree(d_out);
    std::printf("NVBITTEST_PROBE_OK mode=%d out[0]=%.2f out[63]=%.2f\n", mode, h_out[0], h_out[63]);
    return 0;
}
`

// TestNVBitNative builds libnvbit_bb_cov.so against an external NVBIT_PATH,
// compiles a self-contained branching CUDA probe into t.TempDir(), runs it
// across distinct branch modes under LD_PRELOAD and CUDA_INJECTION64_PATH, and
// verifies basic-block differentiation, stable Digest, and non-zero Counters.
//
// Gated on NVBITTEST_NATIVE=1, NVBIT_PATH, and nvcc; skips cleanly otherwise.
func TestNVBitNative(t *testing.T) {
	if os.Getenv(EnvNativeGate) != "1" {
		t.Skip("native GPU test skipped: set NVBITTEST_NATIVE=1 and NVBIT_PATH")
	}
	inst, err := LocateNVBit("")
	if err != nil {
		t.Skipf("native GPU test skipped: %v", err)
	}
	nvcc, err := FindNVCC("")
	if err != nil {
		t.Skipf("native GPU test skipped: %v", err)
	}

	arch := strings.TrimSpace(os.Getenv("NVBITTEST_GPU_ARCH"))
	if arch == "" {
		arch = "sm_121a"
	}

	workDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	toolSO, err := BuildTool(ctx, BuildConfig{
		NVBitPath: inst.CoreDir,
		OutDir:    workDir,
		Arch:      arch,
		NVCC:      nvcc,
	})
	if err != nil {
		t.Fatalf("BuildTool: %v", err)
	}

	probeCU := filepath.Join(workDir, "branch_probe.cu")
	probeBin := filepath.Join(workDir, "branch_probe")
	if err := os.WriteFile(probeCU, []byte(branchingProbeCU), 0o644); err != nil {
		t.Fatalf("write probe cu: %v", err)
	}
	if out, err := exec.CommandContext(ctx, nvcc, "-arch="+arch, "-o", probeBin, probeCU).CombinedOutput(); err != nil {
		t.Fatalf("nvcc probe binary: %v\n%s", err, out)
	}

	runMode := func(label string, mode int, useInjection bool) *CoverageMap {
		t.Helper()
		covFile := filepath.Join(workDir, label+".cov")
		cmd := exec.CommandContext(ctx, probeBin, strconv.Itoa(mode))
		cmd.Env = HarnessEnv(os.Environ(), toolSO, covFile, useInjection)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s (mode=%d, injection=%v): %v\n%s", label, mode, useInjection, err, out)
		}
		if !strings.Contains(string(out), "NVBITTEST_PROBE_OK") {
			t.Fatalf("%s missing NVBITTEST_PROBE_OK:\n%s", label, out)
		}
		cm, err := ParseFile(covFile)
		if err != nil {
			t.Fatalf("%s ParseFile(%s): %v", label, covFile, err)
		}
		if err := cm.CheckLiveness(); err != nil {
			t.Fatalf("%s CheckLiveness: %v", label, err)
		}
		k := cm.Kernel("nvbittest_branch_probe")
		if k == nil {
			t.Fatalf("%s missing kernel nvbittest_branch_probe (got %d kernels)", label, len(cm.Kernels))
		}
		t.Logf("%s: launches=%d bbs=%d/%d edges=%d hits=%d",
			label, k.Launches, k.CoveredBlocks(), k.TotalBlocks(), cm.CoveredEdges(), k.TotalHits())
		return cm
	}

	cm0 := runMode("ld_preload_mode0", 0, false)
	cm1 := runMode("ld_preload_mode1", 1, false)
	cm2 := runMode("ld_preload_mode2", 2, false)

	if cm0.Digest() != cm1.Digest() || cm1.Digest() != cm2.Digest() {
		t.Fatalf("Digest drifted across modes: %s / %s / %s", cm0.Digest(), cm1.Digest(), cm2.Digest())
	}
	if cm1.DiffBlocks(cm0) == 0 && cm0.DiffBlocks(cm1) == 0 {
		t.Fatalf("mode=0 and mode=1 covered identical basic blocks; expected branch differentiation")
	}

	var merged CoverageMap
	merged.Merge(cm0)
	merged.Merge(cm1)
	merged.Merge(cm2)
	if merged.CoveredBlocks() <= cm0.CoveredBlocks() {
		t.Fatalf("merged covered BBs (%d) did not grow over single-mode run (%d)",
			merged.CoveredBlocks(), cm0.CoveredBlocks())
	}

	cmInj := runMode("cuda_injection_mode0", 0, true)
	if cmInj.CoveredBlocks() != cm0.CoveredBlocks() {
		t.Fatalf("CUDA_INJECTION64_PATH covered %d BBs, LD_PRELOAD covered %d BBs",
			cmInj.CoveredBlocks(), cm0.CoveredBlocks())
	}
}
