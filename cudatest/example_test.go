package cudatest_test

import (
	"encoding/binary"
	"fmt"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/cudatest"
)

func Example() {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{MaxVRAMBytes: 1024})
	ptr, res := gpu.MemAlloc(16)
	if res != cudatest.CUDASuccess {
		panic(res)
	}
	_ = gpu.MemcpyHtoD(ptr, 0, false, []byte("cuda"))
	got, _ := gpu.MemcpyDtoH(ptr, 4, 0, false)
	_ = gpu.MemFree(ptr)
	fmt.Println(string(got), gpu.LeakedAllocs())
	// Output:
	// cuda 0
}

func ExampleNewMockBackend() {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{MaxVRAMBytes: 4096})
	fmt.Println(gpu)
	// Output:
	// cuda(calls=0 allocs=0 bytes=0/4096 doubleFrees=0 poisoned=0 poison=false notReady=0 failFired=false)
}

func ExampleMockBackend_FailNth() {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{})
	gpu.FailNth(2, cudatest.OpMemAlloc, cudatest.CUDAErrorOutOfMemory)
	p1, r1 := gpu.MemAlloc(64)
	_, r2 := gpu.MemAlloc(64)
	_ = gpu.MemFree(p1)
	fmt.Println(r1, r2, gpu.FailFired())
	// Output:
	// CUDA_SUCCESS CUDA_ERROR_OUT_OF_MEMORY true
}

func ExampleMockBackend_RegisterKernel() {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{})
	gpu.RegisterKernel("fill42", []cudatest.ParamInfo{{Offset: 0, Size: 8}}, func(mem cudatest.MemoryView, grid, block [3]uint32, paramBuf []byte) cudatest.CUResult {
		ptr := binary.LittleEndian.Uint64(paramBuf[0:8])
		return mem.Write(ptr, []byte{42, 42})
	})
	mod, _ := gpu.ModuleLoadData([]byte("ptx"))
	fn, _ := gpu.ModuleGetFunction(mod, "fill42")
	ptr, _ := gpu.MemAlloc(2)
	var params [8]byte
	binary.LittleEndian.PutUint64(params[:], ptr)
	_ = gpu.LaunchKernel(fn, [3]uint32{1, 1, 1}, [3]uint32{1, 1, 1}, 0, 0, params[:])
	out, _ := gpu.MemcpyDtoH(ptr, 2, 0, false)
	_ = gpu.MemFree(ptr)
	fmt.Println(out)
	// Output:
	// [42 42]
}

func ExampleMockBackend_Reset() {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{MaxVRAMBytes: 1024})
	_, _ = gpu.MemAlloc(128)
	gpu.Reset()
	fmt.Println(gpu.CallCount(), gpu.LeakedAllocs())
	// Output:
	// 0 0
}

func ExampleFailOp() {
	type state struct{ gpu *cudatest.MockBackend }
	op := cudatest.FailOp("fail-alloc", func(s *state) *cudatest.MockBackend { return s.gpu },
		[]cudatest.Op{cudatest.OpMemAlloc},
		[]cudatest.CUResult{cudatest.CUDAErrorOutOfMemory},
		3,
	)
	fmt.Println(op.Name)
	// Output:
	// fail-alloc
}

func ExamplePoisonOp() {
	type state struct{ gpu *cudatest.MockBackend }
	op := cudatest.PoisonOp("poison", func(s *state) *cudatest.MockBackend { return s.gpu })
	fmt.Println(op.Name)
	// Output:
	// poison
}

func ExampleNotReadyOp() {
	type state struct{ gpu *cudatest.MockBackend }
	op := cudatest.NotReadyOp("not-ready", func(s *state) *cudatest.MockBackend { return s.gpu }, 3)
	fmt.Println(op.Name)
	// Output:
	// not-ready
}

func ExampleCheckClean() {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{})
	m := fuzztape.Machine[*cudatest.MockBackend]{
		Init: func(t *fuzztape.T) *cudatest.MockBackend {
			gpu.Reset()
			return gpu
		},
		Ops: []fuzztape.Op[*cudatest.MockBackend]{
			{Name: "alloc-free", Apply: func(t *fuzztape.T, s *cudatest.MockBackend) {
				if p, res := s.MemAlloc(32); res == cudatest.CUDASuccess {
					_ = s.MemFree(p)
				}
			}},
		},
		Check: cudatest.CheckClean,
	}
	res := m.Exec([]byte{0, 0})
	fmt.Println(res.Failure == nil)
	// Output:
	// true
}
