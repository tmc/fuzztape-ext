package cudatest_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/cudatest"
)

func TestCUResultAndOpStrings(t *testing.T) {
	resultTests := []struct {
		res  cudatest.CUResult
		want string
	}{
		{cudatest.CUDASuccess, "CUDA_SUCCESS"},
		{cudatest.CUDAErrorInvalidValue, "CUDA_ERROR_INVALID_VALUE"},
		{cudatest.CUDAErrorOutOfMemory, "CUDA_ERROR_OUT_OF_MEMORY"},
		{cudatest.CUDAErrorNotInitialized, "CUDA_ERROR_NOT_INITIALIZED"},
		{cudatest.CUDAErrorInvalidContext, "CUDA_ERROR_INVALID_CONTEXT"},
		{cudatest.CUDAErrorInvalidHandle, "CUDA_ERROR_INVALID_HANDLE"},
		{cudatest.CUDAErrorNotFound, "CUDA_ERROR_NOT_FOUND"},
		{cudatest.CUDAErrorNotReady, "CUDA_ERROR_NOT_READY"},
		{cudatest.CUDAErrorLaunchFailed, "CUDA_ERROR_LAUNCH_FAILED"},
		{cudatest.CUDAErrorNotSupported, "CUDA_ERROR_NOT_SUPPORTED"},
		{cudatest.CUResult(999), "CUResult(999)"},
	}
	for _, tc := range resultTests {
		if got := tc.res.String(); got != tc.want {
			t.Errorf("CUResult(%d).String() = %q, want %q", tc.res, got, tc.want)
		}
		if got := tc.res.Error(); got != tc.want {
			t.Errorf("CUResult(%d).Error() = %q, want %q", tc.res, got, tc.want)
		}
	}

	opTests := []struct {
		op   cudatest.Op
		want string
	}{
		{cudatest.OpAny, "Any"},
		{cudatest.OpInit, "Init"},
		{cudatest.OpMemAlloc, "MemAlloc"},
		{cudatest.OpMemFree, "MemFree"},
		{cudatest.OpLaunchKernel, "LaunchKernel"},
		{cudatest.OpEventElapsedTime, "EventElapsedTime"},
		{cudatest.Op(999), "Op(999)"},
	}
	for _, tc := range opTests {
		if got := tc.op.String(); got != tc.want {
			t.Errorf("Op(%d).String() = %q, want %q", tc.op, got, tc.want)
		}
	}
}

func TestMockBackendDeviceAndContexts(t *testing.T) {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{
		MaxVRAMBytes:  4096,
		DriverVersion: 12080,
		DeviceCount:   2,
		DeviceName:    "test-gpu",
		Attributes: map[int32]int32{
			cudatest.AttrMultiprocessorCount: 64,
		},
	})

	if res := gpu.Init(); res != cudatest.CUDASuccess {
		t.Fatalf("Init = %v, want CUDA_SUCCESS", res)
	}
	// Non-zero init flags must fail.
	var badInit [4]byte
	binary.LittleEndian.PutUint32(badInit[:], 1)
	if res, _ := gpu.Handle(cudatest.OpInit, badInit[:]); res != cudatest.CUDAErrorInvalidValue {
		t.Fatalf("Init(flags=1) = %v, want CUDA_ERROR_INVALID_VALUE", res)
	}

	// Driver version & device count.
	res, resp := gpu.Handle(cudatest.OpDriverGetVersion, nil)
	if res != cudatest.CUDASuccess || int32(binary.LittleEndian.Uint32(resp)) != 12080 {
		t.Fatalf("DriverGetVersion = (%v, %x), want 12080", res, resp)
	}
	res, resp = gpu.Handle(cudatest.OpDeviceGetCount, nil)
	if res != cudatest.CUDASuccess || int32(binary.LittleEndian.Uint32(resp)) != 2 {
		t.Fatalf("DeviceGetCount = (%v, %x), want 2", res, resp)
	}

	// Device name truncation to maxLen-1.
	var nameReq [8]byte
	binary.LittleEndian.PutUint32(nameReq[0:4], 0)
	binary.LittleEndian.PutUint32(nameReq[4:8], 5)
	res, resp = gpu.Handle(cudatest.OpDeviceGetName, nameReq[:])
	if res != cudatest.CUDASuccess || string(resp) != "test" {
		t.Fatalf("DeviceGetName = (%v, %q), want %q", res, string(resp), "test")
	}

	// Overridden and default device attributes.
	for _, tc := range []struct {
		name string
		attr int32
		want int32
	}{
		{"override_sm", cudatest.AttrMultiprocessorCount, 64},
		{"default_warp", cudatest.AttrWarpSize, 32},
		{"unknown", 9999, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req [8]byte
			binary.LittleEndian.PutUint32(req[0:4], uint32(tc.attr))
			binary.LittleEndian.PutUint32(req[4:8], 0)
			res, resp := gpu.Handle(cudatest.OpDeviceGetAttribute, req[:])
			if res != cudatest.CUDASuccess {
				t.Fatalf("DeviceGetAttribute = %v", res)
			}
			if got := int32(binary.LittleEndian.Uint32(resp)); got != tc.want {
				t.Fatalf("attr %d = %d, want %d", tc.attr, got, tc.want)
			}
		})
	}

	// Primary context retain/release refcounting.
	var dev0 [4]byte
	res, r1 := gpu.Handle(cudatest.OpPrimaryCtxRetain, dev0[:])
	if res != cudatest.CUDASuccess {
		t.Fatalf("PrimaryCtxRetain #1 = %v", res)
	}
	res, r2 := gpu.Handle(cudatest.OpPrimaryCtxRetain, dev0[:])
	if res != cudatest.CUDASuccess || !bytes.Equal(r1, r2) {
		t.Fatalf("PrimaryCtxRetain #2 = (%v, %x), want same handle %x", res, r2, r1)
	}
	if res, _ := gpu.Handle(cudatest.OpPrimaryCtxRelease, dev0[:]); res != cudatest.CUDASuccess {
		t.Fatalf("PrimaryCtxRelease #1 = %v", res)
	}
	if res, _ := gpu.Handle(cudatest.OpPrimaryCtxRelease, dev0[:]); res != cudatest.CUDASuccess {
		t.Fatalf("PrimaryCtxRelease #2 = %v", res)
	}

	// Explicit context create/get/set/destroy.
	var ctxReq [8]byte
	res, ctxResp := gpu.Handle(cudatest.OpCtxCreate, ctxReq[:])
	if res != cudatest.CUDASuccess {
		t.Fatalf("CtxCreate = %v", res)
	}
	res, curResp := gpu.Handle(cudatest.OpCtxGetCurrent, nil)
	if res != cudatest.CUDASuccess || !bytes.Equal(curResp, ctxResp) {
		t.Fatalf("CtxGetCurrent = (%v, %x), want %x", res, curResp, ctxResp)
	}
	if res, _ := gpu.Handle(cudatest.OpCtxDestroy, ctxResp); res != cudatest.CUDASuccess {
		t.Fatalf("CtxDestroy = %v", res)
	}
	if res, _ := gpu.Handle(cudatest.OpCtxSetCurrent, ctxResp); res != cudatest.CUDAErrorInvalidHandle {
		t.Fatalf("CtxSetCurrent(destroyed) = %v, want CUDA_ERROR_INVALID_HANDLE", res)
	}
}

func TestMockBackendMemoryAndPoisoning(t *testing.T) {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{
		MaxVRAMBytes:    1024,
		PoisonAsyncDtoH: true,
	})

	// Zero-size alloc is invalid; exceeding VRAM returns OOM.
	if _, res := gpu.MemAlloc(0); res != cudatest.CUDAErrorInvalidValue {
		t.Fatalf("MemAlloc(0) = %v, want CUDA_ERROR_INVALID_VALUE", res)
	}
	if _, res := gpu.MemAlloc(2048); res != cudatest.CUDAErrorOutOfMemory {
		t.Fatalf("MemAlloc(2048) = %v, want CUDA_ERROR_OUT_OF_MEMORY", res)
	}

	p1, res := gpu.MemAlloc(256)
	if res != cudatest.CUDASuccess {
		t.Fatalf("MemAlloc(256) = %v", res)
	}
	p2, res := gpu.MemAlloc(256)
	if res != cudatest.CUDASuccess {
		t.Fatalf("MemAlloc(256) #2 = %v", res)
	}
	if gpu.LeakedAllocs() != 2 || gpu.LeakedBytes() != 512 {
		t.Fatalf("leaked = (%d, %d), want (2, 512)", gpu.LeakedAllocs(), gpu.LeakedBytes())
	}

	// Memset + pointer-arithmetic HtoD + DtoD + sync DtoH.
	if res := gpu.MemsetD8(p1, 0xAA, 256); res != cudatest.CUDASuccess {
		t.Fatalf("MemsetD8 = %v", res)
	}
	payload := []byte("hello-cuda")
	if res := gpu.MemcpyHtoD(p1+16, 0, false, payload); res != cudatest.CUDASuccess {
		t.Fatalf("MemcpyHtoD = %v", res)
	}
	if res := gpu.MemcpyDtoD(p2, p1+16, uint64(len(payload)), 0, false); res != cudatest.CUDASuccess {
		t.Fatalf("MemcpyDtoD = %v", res)
	}
	got, res := gpu.MemcpyDtoH(p2, uint64(len(payload)), 0, false)
	if res != cudatest.CUDASuccess || !bytes.Equal(got, payload) {
		t.Fatalf("sync DtoH = (%v, %q), want %q", res, got, payload)
	}

	// Async HtoD marks stream dirty; async DtoH without sync returns 0xDEADBEEF poison.
	stream, res := gpu.StreamCreate()
	if res != cudatest.CUDASuccess {
		t.Fatalf("StreamCreate = %v", res)
	}
	if res := gpu.MemcpyHtoD(p1, stream, true, []byte{1, 2, 3, 4}); res != cudatest.CUDASuccess {
		t.Fatalf("async HtoD = %v", res)
	}
	poisoned, res := gpu.MemcpyDtoH(p1, 4, stream, true)
	if res != cudatest.CUDASuccess {
		t.Fatalf("async DtoH = %v", res)
	}
	if binary.LittleEndian.Uint32(poisoned) != 0xDEADBEEF {
		t.Fatalf("expected 0xDEADBEEF poison, got %x", poisoned)
	}
	if gpu.PoisonedReadCount() != 1 {
		t.Fatalf("PoisonedReadCount = %d, want 1", gpu.PoisonedReadCount())
	}

	// After StreamSynchronize, async DtoH returns real bytes.
	if res := gpu.StreamSynchronize(stream); res != cudatest.CUDASuccess {
		t.Fatalf("StreamSynchronize = %v", res)
	}
	clean, res := gpu.MemcpyDtoH(p1, 4, stream, true)
	if res != cudatest.CUDASuccess || !bytes.Equal(clean, []byte{1, 2, 3, 4}) {
		t.Fatalf("post-sync DtoH = (%v, %x), want 01020304", res, clean)
	}

	// Free + double-free tracking.
	if res := gpu.MemFree(p1); res != cudatest.CUDASuccess {
		t.Fatalf("MemFree(p1) = %v", res)
	}
	if res := gpu.MemFree(p1); res != cudatest.CUDAErrorInvalidValue {
		t.Fatalf("double MemFree(p1) = %v, want CUDA_ERROR_INVALID_VALUE", res)
	}
	if gpu.DoubleFreeCount() != 1 {
		t.Fatalf("DoubleFreeCount = %d, want 1", gpu.DoubleFreeCount())
	}
	if res := gpu.MemFree(p2); res != cudatest.CUDASuccess {
		t.Fatalf("MemFree(p2) = %v", res)
	}
	if res := gpu.StreamDestroy(stream); res != cudatest.CUDASuccess {
		t.Fatalf("StreamDestroy = %v", res)
	}
}

func TestMockBackendKernelStubAndEvents(t *testing.T) {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{NotReadyCount: 2})

	// Register a vector-increment kernel that persists across Reset.
	gpu.RegisterKernel("inc", []cudatest.ParamInfo{
		{Offset: 0, Size: 8},
		{Offset: 8, Size: 4},
	}, func(mem cudatest.MemoryView, grid, block [3]uint32, paramBuf []byte) cudatest.CUResult {
		if len(paramBuf) != 12 {
			return cudatest.CUDAErrorInvalidValue
		}
		ptr := binary.LittleEndian.Uint64(paramBuf[0:8])
		n := binary.LittleEndian.Uint32(paramBuf[8:12])
		slab, res := mem.Slice(ptr, uint64(n))
		if res != cudatest.CUDASuccess {
			return res
		}
		for i := range slab {
			slab[i]++
		}
		return cudatest.CUDASuccess
	})

	// Reset must preserve registered kernel stubs.
	gpu.Reset()

	mod, res := gpu.ModuleLoadData([]byte("fake-ptx"))
	if res != cudatest.CUDASuccess {
		t.Fatalf("ModuleLoadData = %v", res)
	}
	fn, res := gpu.ModuleGetFunction(mod, "inc")
	if res != cudatest.CUDASuccess {
		t.Fatalf("ModuleGetFunction = %v", res)
	}
	ptr, res := gpu.MemAlloc(4)
	if res != cudatest.CUDASuccess {
		t.Fatalf("MemAlloc = %v", res)
	}
	if res := gpu.MemcpyHtoD(ptr, 0, false, []byte{10, 20, 30, 40}); res != cudatest.CUDASuccess {
		t.Fatalf("MemcpyHtoD = %v", res)
	}

	evStart, _ := gpu.EventCreate()
	evEnd, _ := gpu.EventCreate()
	_ = gpu.EventRecord(evStart, 0)

	var params [12]byte
	binary.LittleEndian.PutUint64(params[0:8], ptr)
	binary.LittleEndian.PutUint32(params[8:12], 4)
	if res := gpu.LaunchKernel(fn, [3]uint32{1, 1, 1}, [3]uint32{4, 1, 1}, 0, 0, params[:]); res != cudatest.CUDASuccess {
		t.Fatalf("LaunchKernel = %v", res)
	}
	_ = gpu.EventRecord(evEnd, 0)

	// NotReadyCount=2 means two NotReady responses before CUDASuccess.
	for i := 0; i < 2; i++ {
		if res := gpu.StreamQuery(0); res != cudatest.CUDAErrorNotReady {
			t.Fatalf("StreamQuery #%d = %v, want CUDA_ERROR_NOT_READY", i+1, res)
		}
	}
	if res := gpu.StreamQuery(0); res != cudatest.CUDASuccess {
		t.Fatalf("StreamQuery #3 = %v, want CUDA_SUCCESS", res)
	}

	// Synchronize events and check deterministic elapsed time (2 - 1 = 1.0 ms).
	_ = gpu.EventSynchronize(evStart)
	_ = gpu.EventSynchronize(evEnd)
	ms, res := gpu.EventElapsedTime(evStart, evEnd)
	if res != cudatest.CUDASuccess || ms != 1.0 {
		t.Fatalf("EventElapsedTime = (%v, %v), want (1.0, CUDA_SUCCESS)", ms, res)
	}

	got, res := gpu.MemcpyDtoH(ptr, 4, 0, false)
	if res != cudatest.CUDASuccess || !bytes.Equal(got, []byte{11, 21, 31, 41}) {
		t.Fatalf("after kernel DtoH = (%v, %v), want [11 21 31 41]", res, got)
	}

	_ = gpu.EventDestroy(evStart)
	_ = gpu.EventDestroy(evEnd)
	_ = gpu.MemFree(ptr)
	_ = gpu.ModuleUnload(mod)
	if res := gpu.LaunchKernel(fn, [3]uint32{1, 1, 1}, [3]uint32{1, 1, 1}, 0, 0, params[:]); res != cudatest.CUDAErrorInvalidHandle {
		t.Fatalf("LaunchKernel after ModuleUnload = %v, want CUDA_ERROR_INVALID_HANDLE", res)
	}
}

func TestMockBackendFailNthAndReset(t *testing.T) {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{})
	gpu.FailNth(2, cudatest.OpMemAlloc, cudatest.CUDAErrorOutOfMemory)

	p1, res := gpu.MemAlloc(64)
	if res != cudatest.CUDASuccess || gpu.FailFired() {
		t.Fatalf("1st alloc = %v, failFired=%v", res, gpu.FailFired())
	}
	if _, res := gpu.MemAlloc(64); res != cudatest.CUDAErrorOutOfMemory || !gpu.FailFired() {
		t.Fatalf("2nd alloc = %v, failFired=%v, want OOM + fired", res, gpu.FailFired())
	}
	p3, res := gpu.MemAlloc(64)
	if res != cudatest.CUDASuccess {
		t.Fatalf("3rd alloc = %v, want CUDA_SUCCESS", res)
	}
	if gpu.OpCallCount(cudatest.OpMemAlloc) != 3 || gpu.CallCount() != 3 {
		t.Fatalf("counts = (%d, %d), want (3, 3)", gpu.OpCallCount(cudatest.OpMemAlloc), gpu.CallCount())
	}
	_ = gpu.MemFree(p1)
	_ = gpu.MemFree(p3)

	// Reset clears all counters, allocations, and armed faults.
	gpu.Reset()
	if gpu.CallCount() != 0 || gpu.LeakedAllocs() != 0 || gpu.FailFired() {
		t.Fatalf("state not cleared after Reset: %s", gpu)
	}
}

// workloadState is a small simulated CUDA pipeline used to verify planted bugs
// and their fixed twins under fuzztape.Machine.
type workloadState struct {
	gpu    *cudatest.MockBackend
	stream uint64
	fn     uint64
	bug    string
}

func (s *workloadState) String() string { return s.gpu.String() }

// runBatch allocates two device buffers, uploads input, launches the "double"
// kernel, and reads back the result. Depending on s.bug, one classic CUDA bug
// is injected; when s.bug == "", the fixed twin handles every fault cleanly.
func (s *workloadState) runBatch(t *fuzztape.T) {
	inBuf, res := s.gpu.MemAlloc(16)
	if res != cudatest.CUDASuccess {
		return
	}
	outBuf, res := s.gpu.MemAlloc(16)
	if res != cudatest.CUDASuccess {
		if s.bug != "oom-leak" {
			_ = s.gpu.MemFree(inBuf)
		}
		return
	}
	freeAll := func() {
		if inBuf != 0 {
			_ = s.gpu.MemFree(inBuf)
			inBuf = 0
		}
		if outBuf != 0 {
			_ = s.gpu.MemFree(outBuf)
			outBuf = 0
		}
	}

	input := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	if res := s.gpu.MemcpyHtoD(inBuf, s.stream, true, input); res != cudatest.CUDASuccess {
		freeAll()
		return
	}

	var params [20]byte
	binary.LittleEndian.PutUint64(params[0:8], inBuf)
	binary.LittleEndian.PutUint64(params[8:16], outBuf)
	binary.LittleEndian.PutUint32(params[16:20], uint32(len(input)))
	if res := s.gpu.LaunchKernel(s.fn, [3]uint32{1, 1, 1}, [3]uint32{16, 1, 1}, 0, s.stream, params[:]); res != cudatest.CUDASuccess {
		if s.bug == "double-free" {
			_ = s.gpu.MemFree(inBuf) // frees without clearing inBuf
		}
		freeAll()
		return
	}

	switch s.bug {
	case "missing-sync":
		// Bug: issues async DtoH without synchronizing stream.
	case "not-ready-ignore":
		// Bug: polls StreamQuery once and ignores CUDAErrorNotReady.
		_ = s.gpu.StreamQuery(s.stream)
	default:
		// Fixed twin: poll until ready (or synchronize).
		for {
			q := s.gpu.StreamQuery(s.stream)
			if q == cudatest.CUDASuccess {
				break
			}
			if q != cudatest.CUDAErrorNotReady {
				_ = s.gpu.StreamSynchronize(s.stream)
				break
			}
		}
	}

	got, res := s.gpu.MemcpyDtoH(outBuf, uint64(len(input)), s.stream, true)
	freeAll()
	if res != cudatest.CUDASuccess {
		return
	}
	for i, b := range input {
		if got[i] != b*2 {
			t.Fatalf("batch output[%d] = %d, want %d (poisoned=%d)", i, got[i], b*2, s.gpu.PoisonedReadCount())
		}
	}
}

func workloadMachine(gpu *cudatest.MockBackend, bug string) fuzztape.Machine[*workloadState] {
	return fuzztape.Machine[*workloadState]{
		Init: func(t *fuzztape.T) *workloadState {
			gpu.Reset()
			gpu.SetPoisonAsyncDtoH(false)
			gpu.SetNotReadyCount(0)
			if res := gpu.Init(); res != cudatest.CUDASuccess {
				t.Fatalf("Init: %v", res)
			}
			stream, res := gpu.StreamCreate()
			if res != cudatest.CUDASuccess {
				t.Fatalf("StreamCreate: %v", res)
			}
			mod, res := gpu.ModuleLoadData([]byte("double-ptx"))
			if res != cudatest.CUDASuccess {
				t.Fatalf("ModuleLoadData: %v", res)
			}
			fn, res := gpu.ModuleGetFunction(mod, "double")
			if res != cudatest.CUDASuccess {
				t.Fatalf("ModuleGetFunction: %v", res)
			}
			return &workloadState{gpu: gpu, stream: stream, fn: fn, bug: bug}
		},
		Ops: []fuzztape.Op[*workloadState]{
			cudatest.FailOp("fail", func(s *workloadState) *cudatest.MockBackend { return s.gpu },
				[]cudatest.Op{cudatest.OpMemAlloc, cudatest.OpLaunchKernel},
				[]cudatest.CUResult{cudatest.CUDAErrorOutOfMemory, cudatest.CUDAErrorLaunchFailed},
				3,
			),
			cudatest.PoisonOp("poison", func(s *workloadState) *cudatest.MockBackend { return s.gpu }),
			cudatest.NotReadyOp("not-ready", func(s *workloadState) *cudatest.MockBackend { return s.gpu }, 3),
			{
				Name: "run-batch",
				Apply: func(t *fuzztape.T, s *workloadState) {
					s.runBatch(t)
				},
			},
		},
		Check: func(t *fuzztape.T, s *workloadState) {
			cudatest.CheckClean(t, s.gpu)
		},
		MaxOps: 12,
	}
}

func newWorkloadGPU() *cudatest.MockBackend {
	gpu := cudatest.NewMockBackend(cudatest.MockConfig{MaxVRAMBytes: 4096})
	gpu.RegisterKernel("double", []cudatest.ParamInfo{
		{Offset: 0, Size: 8},
		{Offset: 8, Size: 8},
		{Offset: 16, Size: 4},
	}, func(mem cudatest.MemoryView, grid, block [3]uint32, paramBuf []byte) cudatest.CUResult {
		if len(paramBuf) != 20 {
			return cudatest.CUDAErrorInvalidValue
		}
		inPtr := binary.LittleEndian.Uint64(paramBuf[0:8])
		outPtr := binary.LittleEndian.Uint64(paramBuf[8:16])
		n := binary.LittleEndian.Uint32(paramBuf[16:20])
		inSlab, res := mem.Slice(inPtr, uint64(n))
		if res != cudatest.CUDASuccess {
			return res
		}
		outSlab, res := mem.Slice(outPtr, uint64(n))
		if res != cudatest.CUDASuccess {
			return res
		}
		for i := range inSlab {
			outSlab[i] = inSlab[i] * 2
		}
		return cudatest.CUDASuccess
	})
	return gpu
}

func TestFixedTwinPasses(t *testing.T) {
	gpu := newWorkloadGPU()
	workloadMachine(gpu, "").Run(t, 100)
}

func TestPlantedBugsCaught(t *testing.T) {
	cases := []struct {
		bug     string
		wantMsg string
	}{
		{"oom-leak", "leaked 1 allocation(s)"},
		{"missing-sync", "poisoned=1"},
		{"double-free", "detected 1 double-free(s)"},
		{"not-ready-ignore", "poisoned=1"},
	}

	for _, tc := range cases {
		t.Run(tc.bug, func(t *testing.T) {
			gpu := newWorkloadGPU()
			m := workloadMachine(gpu, tc.bug)

			rng := rand.New(rand.NewPCG(42, 99))
			var caughtTape []byte
			var caughtRes fuzztape.Result
			for iter := 0; iter < 500; iter++ {
				tape := make([]byte, 128)
				for i := range tape {
					tape[i] = byte(rng.UintN(256))
				}
				res := m.Exec(tape)
				if res.Failure != nil && strings.Contains(res.Failure.Message, tc.wantMsg) {
					caughtTape = tape
					caughtRes = res
					break
				}
			}
			if caughtTape == nil {
				t.Fatalf("did not catch planted bug %q within 500 deterministic cases", tc.bug)
			}

			// Verify replay determinism: re-executing the same tape yields the exact same failure.
			replay := m.Exec(caughtTape)
			if replay.Failure == nil || replay.Failure.Message != caughtRes.Failure.Message {
				t.Fatalf("non-deterministic replay for %q: got %v, want %q", tc.bug, replay.Failure, caughtRes.Failure.Message)
			}

			// Verify prefix shrinking reduces the failing tape to a minimal op sequence.
			minOps := len(caughtRes.Splits)
			for _, cut := range caughtRes.Splits {
				if cut > 0 && cut < len(caughtTape) {
					sub := m.Exec(caughtTape[:cut])
					if sub.Failure != nil && strings.Contains(sub.Failure.Message, tc.wantMsg) {
						if len(sub.Splits) < minOps {
							minOps = len(sub.Splits)
						}
						break
					}
				}
			}
			t.Logf("caught %s: failure=%q (minimal prefix ops=%d)", tc.bug, caughtRes.Failure.Message, minOps)
		})
	}
}

func TestDeterminism(t *testing.T) {
	gpu := newWorkloadGPU()
	m := workloadMachine(gpu, "")
	tape := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}

	var firstTrace string
	var firstSummary string
	for run := 0; run < 20; run++ {
		res := m.Exec(tape)
		if res.Failure != nil {
			t.Fatalf("run %d failed: %v", run, res.Failure)
		}
		var ops []string
		for _, r := range res.Records {
			ops = append(ops, fmt.Sprintf("%s(%s) %v %s", r.Name, r.Args, r.Outcome, r.Reason))
		}
		trace := strings.Join(ops, "\n")
		summary := gpu.String()
		if run == 0 {
			firstTrace = trace
			firstSummary = summary
			continue
		}
		if trace != firstTrace || summary != firstSummary {
			t.Fatalf("run %d diverged:\ntrace=%q (want %q)\nsummary=%q (want %q)",
				run, trace, firstTrace, summary, firstSummary)
		}
	}
}

func BenchmarkMockBackendReset(b *testing.B) {
	gpu := newWorkloadGPU()
	b.ReportAllocs()
	for b.Loop() {
		p, _ := gpu.MemAlloc(64)
		_ = gpu.MemFree(p)
		gpu.Reset()
	}
}
