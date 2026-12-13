// Package nvbitcover collects GPU kernel basic-block and CFG-edge coverage via
// an external NVBit installation and clean-room C++/CUDA instrumentation glue.
//
// NVBit is never vendored, copied, or redistributed. Callers supply an
// external NVBit SDK via NVBIT_PATH (or [BuildConfig.NVBitPath]); [BuildTool]
// compiles libnvbit_bb_cov.so into an output directory outside the repository,
// and tests skip cleanly when NVBIT_PATH or nvcc is absent.
//
// Parsed [CoverageMap] values expose a deterministic CFG layout [CoverageMap.Digest],
// full and folded hit-bucketed counter slices ([CoverageMap.Counters],
// [CoverageMap.FoldCounters]), and fail-closed liveness checks.
package nvbitcover
