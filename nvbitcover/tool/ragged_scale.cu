// SPDX-License-Identifier: MIT
//
// Self-contained CUDA target with a planted ragged-tile boundary defect
// (-DTARGET_FIXED=0) and its fixed twin (-DTARGET_FIXED=1) for nvbitcover.
//
// Stdin format:
//   <mode> <bias> <limit> <n>
//   <v0> <v1> ... <v_{n-1}>
//
// Stdout format:
//   OK <n>
//   <out0> <out1> ... <out_{n-1}>

#include <cstdio>
#include <cstdint>
#include <vector>
#include <cuda_runtime.h>

#ifndef TARGET_FIXED
#define TARGET_FIXED 0
#endif

static constexpr int kTileSize = 32;
static constexpr int kMaxN = 256;

extern "C" __global__ void nvbittest_ragged_tile(
    const int32_t* __restrict__ in,
    int32_t* __restrict__ out,
    int n,
    int mode,
    int32_t bias,
    int32_t limit) {
    __shared__ int32_t tile[kTileSize];

    const int block_start = blockIdx.x * kTileSize;
    const int tx = threadIdx.x;
    const int i = block_start + tx;

    tile[tx] = (i < n) ? in[i] : 0;
    __syncthreads();

    if (i >= n) {
        return;
    }

    if (mode == 0) {
        // Fast linear path.
        out[i] = tile[tx] + bias;
        return;
    }

    if (mode == 1) {
        // Clamped scale path with distinct branch basic blocks.
        int32_t v = tile[tx];
        if (v < 0) {
            out[i] = 0;
        } else if (v > limit) {
            out[i] = limit;
        } else {
            out[i] = v * 2 + bias;
        }
        return;
    }

    // Mode 2: tiled right-neighbor mix with edge-replicate boundary at the end
    // of each active tile (tile_len = min(kTileSize, n - block_start)).
    int tile_len = n - block_start;
    if (tile_len > kTileSize) {
        tile_len = kTileSize;
    }

#if TARGET_FIXED
    const bool has_right = (tx + 1 < tile_len);
#else
    // Planted bug: checks static kTileSize instead of dynamic tile_len.
    // On ragged tail tiles (n % 32 != 0), the last valid element reads the
    // zero-padded neighbor tile[tx + 1] instead of edge-replicating tile[tx].
    const bool has_right = (tx + 1 < kTileSize);
#endif

    if (has_right) {
        out[i] = tile[tx] + tile[tx + 1] + bias;
    } else {
        out[i] = tile[tx] * 2 + bias;
    }
}

int main() {
    int mode = 0;
    int32_t bias = 0;
    int32_t limit = 0;
    int n = 0;
    if (std::scanf("%d %d %d %d", &mode, &bias, &limit, &n) != 4) {
        std::fprintf(stderr, "invalid header\n");
        return 2;
    }
    if (n <= 0 || n > kMaxN) {
        std::fprintf(stderr, "invalid n=%d (want 1..%d)\n", n, kMaxN);
        return 2;
    }

    std::vector<int32_t> h_in(static_cast<size_t>(n), 0);
    for (int i = 0; i < n; ++i) {
        if (std::scanf("%d", &h_in[static_cast<size_t>(i)]) != 1) {
            std::fprintf(stderr, "short input at index %d\n", i);
            return 2;
        }
    }

    int32_t* d_in = nullptr;
    int32_t* d_out = nullptr;
    const size_t bytes = static_cast<size_t>(n) * sizeof(int32_t);
    cudaError_t err = cudaMalloc(&d_in, bytes);
    if (err != cudaSuccess) {
        std::fprintf(stderr, "cudaMalloc d_in: %s\n", cudaGetErrorString(err));
        return 3;
    }
    err = cudaMalloc(&d_out, bytes);
    if (err != cudaSuccess) {
        std::fprintf(stderr, "cudaMalloc d_out: %s\n", cudaGetErrorString(err));
        cudaFree(d_in);
        return 3;
    }
    err = cudaMemcpy(d_in, h_in.data(), bytes, cudaMemcpyHostToDevice);
    if (err != cudaSuccess) {
        std::fprintf(stderr, "cudaMemcpy HtoD: %s\n", cudaGetErrorString(err));
        cudaFree(d_in);
        cudaFree(d_out);
        return 4;
    }

    const int grid = (n + kTileSize - 1) / kTileSize;
    nvbittest_ragged_tile<<<grid, kTileSize>>>(d_in, d_out, n, mode, bias, limit);
    err = cudaDeviceSynchronize();
    if (err != cudaSuccess) {
        std::fprintf(stderr, "cudaDeviceSynchronize: %s\n", cudaGetErrorString(err));
        cudaFree(d_in);
        cudaFree(d_out);
        return 5;
    }

    std::vector<int32_t> h_out(static_cast<size_t>(n), 0);
    err = cudaMemcpy(h_out.data(), d_out, bytes, cudaMemcpyDeviceToHost);
    cudaFree(d_in);
    cudaFree(d_out);
    if (err != cudaSuccess) {
        std::fprintf(stderr, "cudaMemcpy DtoH: %s\n", cudaGetErrorString(err));
        return 6;
    }

    std::printf("OK %d\n", n);
    for (int i = 0; i < n; ++i) {
        if (i > 0) {
            std::putchar(' ');
        }
        std::printf("%d", h_out[static_cast<size_t>(i)]);
    }
    std::putchar('\n');
    return 0;
}
