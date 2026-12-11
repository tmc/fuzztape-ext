// Package cudatest provides a CPU-only, in-memory mock CUDA Driver API backend
// and [fuzztape.Machine] op helpers for stateful property testing of CUDA
// workloads without a GPU.
//
// [NewMockBackend] creates a deterministic [MockBackend] with synthetic 64-bit
// device addresses, VRAM cap enforcement, leak and double-free tracking,
// one-shot fault injection, async-copy poisoning, and optional Go kernel stubs.
// [MockBackend.Reset] clears per-case state in place while preserving config
// and registered kernels, and [MockBackend.String] formats a compact summary
// for fuzztape's shrunk failure output.
package cudatest
