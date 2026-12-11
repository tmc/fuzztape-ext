package cudatest

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"sync"
)

const (
	mockBaseVA    uint64 = 0x10000000
	mockAlign     uint64 = 256
	mockGuardGap  uint64 = 256
	defaultVRAM   uint64 = 16 << 30 // 16 GiB
	defaultDriver int32  = 12060    // CUDA 12.6
	poisonWord    uint32 = 0xDEADBEEF
)

// MemoryView provides bounds-checked access to device memory allocations
// from a Go kernel stub registered with [MockBackend.RegisterKernel].
type MemoryView interface {
	// Slice returns the live host byte slice backing [ptr, ptr+size), or
	// [CUDAErrorInvalidValue] if the range is not within a live allocation.
	Slice(ptr uint64, size uint64) ([]byte, CUResult)
	// Read copies len(dst) bytes from device address ptr into dst.
	Read(ptr uint64, dst []byte) CUResult
	// Write copies src into device address ptr.
	Write(ptr uint64, src []byte) CUResult
}

// KernelFunc is a host-side Go callback invoked when [OpLaunchKernel]
// executes a function registered via [MockBackend.RegisterKernel].
type KernelFunc func(mem MemoryView, grid, block [3]uint32, paramBuf []byte) CUResult

// MockConfig configures a [MockBackend]. Zero fields use sensible defaults.
type MockConfig struct {
	// MaxVRAMBytes caps total live allocated bytes. Zero defaults to 16 GiB.
	MaxVRAMBytes uint64
	// DriverVersion is returned by OpDriverGetVersion. Zero defaults to 12060.
	DriverVersion int32
	// DeviceCount is returned by OpDeviceGetCount. Zero defaults to 1.
	DeviceCount int32
	// DeviceName is returned by OpDeviceGetName. Empty defaults to "fuzztape-mock-gpu".
	DeviceName string
	// PoisonAsyncDtoH causes OpMemcpyDtoH with async=1 to return a repeating
	// 0xDEADBEEF pattern whenever the target stream has unsynchronized
	// pending launches or async copies.
	PoisonAsyncDtoH bool
	// NotReadyCount is the number of times OpStreamQuery and OpEventQuery
	// return CUDAErrorNotReady after work is enqueued or an event is recorded
	// before reporting CUDASuccess.
	NotReadyCount int
	// Attributes overrides default values returned by OpDeviceGetAttribute.
	Attributes map[int32]int32
}

type allocEntry struct {
	base uint64
	size uint64
	data []byte
}

type kernelStub struct {
	params []ParamInfo
	fn     KernelFunc
}

type mockModule struct {
	image []byte
}

type mockFunc struct {
	mod  uint64
	name string
	stub *kernelStub
}

type mockStream struct {
	dirty    bool
	notReady int
}

type mockEvent struct {
	stream       uint64
	recorded     bool
	recordedTick uint64
	notReady     int
}

type primaryCtxState struct {
	handle uint64
	refs   int
}

// MockBackend is a CPU-only, in-memory CUDA Driver API backend with synthetic
// 64-bit device addresses, VRAM cap enforcement, leak and double-free tracking,
// deterministic fault injection, async-copy poisoning, and optional Go kernel
// stubs.
type MockBackend struct {
	mu sync.Mutex

	// Preserved across Reset.
	cfg     MockConfig
	kernels map[string]*kernelStub

	// Per-case mutable state cleared by Reset.
	initialized    bool
	nextHandle     uint64
	nextVA         uint64
	eventTick      uint64
	allocs         []allocEntry // strictly sorted by base
	freed          map[uint64]struct{}
	allocatedBytes uint64
	doubleFrees    int
	poisonedReads  int

	primaryCtxs   map[int32]*primaryCtxState
	ctxs          map[uint64]int32
	currentCtx    uint64
	modules       map[uint64]*mockModule
	funcs         map[uint64]*mockFunc
	defaultStream mockStream
	streams       map[uint64]*mockStream
	events        map[uint64]*mockEvent

	// Call counters & FailNth state.
	totalCalls     int
	opCalls        [maxOp + 1]int
	failOp         Op
	failNth        int
	failErr        CUResult
	failMatchCount int
	failFired      bool
}

// NewMockBackend returns a new [MockBackend] configured by cfg.
func NewMockBackend(cfg MockConfig) *MockBackend {
	if cfg.MaxVRAMBytes == 0 {
		cfg.MaxVRAMBytes = defaultVRAM
	}
	if cfg.DriverVersion == 0 {
		cfg.DriverVersion = defaultDriver
	}
	if cfg.DeviceCount == 0 {
		cfg.DeviceCount = 1
	}
	if cfg.DeviceName == "" {
		cfg.DeviceName = "fuzztape-mock-gpu"
	}
	if cfg.Attributes != nil {
		cp := make(map[int32]int32, len(cfg.Attributes))
		for k, v := range cfg.Attributes {
			cp[k] = v
		}
		cfg.Attributes = cp
	}
	return &MockBackend{
		cfg:         cfg,
		kernels:     make(map[string]*kernelStub),
		nextHandle:  1,
		nextVA:      mockBaseVA,
		freed:       make(map[uint64]struct{}),
		primaryCtxs: make(map[int32]*primaryCtxState),
		ctxs:        make(map[uint64]int32),
		modules:     make(map[uint64]*mockModule),
		funcs:       make(map[uint64]*mockFunc),
		streams:     make(map[uint64]*mockStream),
		events:      make(map[uint64]*mockEvent),
	}
}

// String formats a compact, deterministic summary of b's state for fuzztape's
// %v state output after each shrunk step.
func (b *MockBackend) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return fmt.Sprintf(
		"cuda(calls=%d allocs=%d bytes=%d/%d doubleFrees=%d poisoned=%d poison=%t notReady=%d failFired=%t)",
		b.totalCalls,
		len(b.allocs),
		b.allocatedBytes,
		b.cfg.MaxVRAMBytes,
		b.doubleFrees,
		b.poisonedReads,
		b.cfg.PoisonAsyncDtoH,
		b.cfg.NotReadyCount,
		b.failFired,
	)
}

// RegisterKernel registers a Go kernel stub for name. Registered stubs
// persist across [MockBackend.Reset].
func (b *MockBackend) RegisterKernel(name string, params []ParamInfo, fn KernelFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := make([]ParamInfo, len(params))
	copy(cp, params)
	b.kernels[name] = &kernelStub{
		params: cp,
		fn:     fn,
	}
}

// SetPoisonAsyncDtoH enables or disables 0xDEADBEEF poisoning of async
// device-to-host copies on unsynchronized streams.
func (b *MockBackend) SetPoisonAsyncDtoH(enabled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg.PoisonAsyncDtoH = enabled
}

// SetNotReadyCount configures how many [OpStreamQuery] / [OpEventQuery] calls
// return [CUDAErrorNotReady] after work is enqueued or an event is recorded.
func (b *MockBackend) SetNotReadyCount(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n < 0 {
		n = 0
	}
	b.cfg.NotReadyCount = n
}

// FailNth arms a one-shot fault that fails the nth (1-based) call matching op
// with err, leaving earlier and later calls untouched. If op == [OpAny] (0),
// every call counts toward n. Calling FailNth with n <= 0 or err == [CUDASuccess]
// disarms the fault.
func (b *MockBackend) FailNth(n int, op Op, err CUResult) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n <= 0 || err == CUDASuccess {
		b.failOp = OpAny
		b.failNth = 0
		b.failErr = CUDASuccess
		b.failMatchCount = 0
		b.failFired = false
		return
	}
	b.failOp = op
	b.failNth = n
	b.failErr = err
	b.failMatchCount = 0
	b.failFired = false
}

// FailFired reports whether the fault armed by [MockBackend.FailNth] has fired.
func (b *MockBackend) FailFired() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failFired
}

// CallCount returns the total number of calls handled since creation or the
// last [MockBackend.Reset].
func (b *MockBackend) CallCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalCalls
}

// OpCallCount returns the number of calls handled for op since creation or the
// last [MockBackend.Reset].
func (b *MockBackend) OpCallCount(op Op) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if op <= 0 || op > maxOp {
		return 0
	}
	return b.opCalls[op]
}

// LeakedBytes returns the number of device bytes currently allocated and not freed.
func (b *MockBackend) LeakedBytes() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.allocatedBytes
}

// LeakedAllocs returns the number of live device allocations not yet freed.
func (b *MockBackend) LeakedAllocs() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.allocs)
}

// DoubleFreeCount returns the number of double-free attempts observed since
// creation or the last [MockBackend.Reset].
func (b *MockBackend) DoubleFreeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.doubleFrees
}

// PoisonedReadCount returns the number of async DtoH reads poisoned by
// PoisonAsyncDtoH since creation or the last [MockBackend.Reset].
func (b *MockBackend) PoisonedReadCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.poisonedReads
}

// Reset clears all per-case allocations, handles, contexts, modules, functions,
// streams, events, synthetic event ticks, call counters, and armed faults while
// preserving configuration and registered kernel stubs.
func (b *MockBackend) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.initialized = false
	b.nextHandle = 1
	b.nextVA = mockBaseVA
	b.eventTick = 0
	clear(b.allocs)
	b.allocs = b.allocs[:0]
	clear(b.freed)
	b.allocatedBytes = 0
	b.doubleFrees = 0
	b.poisonedReads = 0

	clear(b.primaryCtxs)
	clear(b.ctxs)
	b.currentCtx = 0
	clear(b.modules)
	clear(b.funcs)
	b.defaultStream = mockStream{}
	clear(b.streams)
	clear(b.events)

	b.totalCalls = 0
	b.opCalls = [maxOp + 1]int{}
	b.failOp = OpAny
	b.failNth = 0
	b.failErr = CUDASuccess
	b.failMatchCount = 0
	b.failFired = false
}

// Handle dispatches a single encoded CUDA Driver API operation.
func (b *MockBackend) Handle(op Op, req []byte) (CUResult, []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.totalCalls++
	if op > 0 && op <= maxOp {
		b.opCalls[op]++
	}

	if b.failNth > 0 && (b.failOp == OpAny || b.failOp == op) {
		b.failMatchCount++
		if b.failMatchCount == b.failNth {
			b.failFired = true
			return b.failErr, nil
		}
	}

	switch op {
	case OpInit:
		return b.opInit(req)
	case OpDriverGetVersion:
		return b.opDriverGetVersion(req)
	case OpDeviceGetCount:
		return b.opDeviceGetCount(req)
	case OpDeviceGet:
		return b.opDeviceGet(req)
	case OpDeviceGetName:
		return b.opDeviceGetName(req)
	case OpDeviceTotalMem:
		return b.opDeviceTotalMem(req)
	case OpDeviceGetAttribute:
		return b.opDeviceGetAttribute(req)
	case OpPrimaryCtxRetain:
		return b.opPrimaryCtxRetain(req)
	case OpPrimaryCtxRelease:
		return b.opPrimaryCtxRelease(req)
	case OpCtxCreate:
		return b.opCtxCreate(req)
	case OpCtxDestroy:
		return b.opCtxDestroy(req)
	case OpCtxSetCurrent:
		return b.opCtxSetCurrent(req)
	case OpCtxGetCurrent:
		return b.opCtxGetCurrent(req)
	case OpCtxSynchronize:
		return b.opCtxSynchronize(req)
	case OpModuleLoadData:
		return b.opModuleLoadData(req)
	case OpModuleUnload:
		return b.opModuleUnload(req)
	case OpModuleGetFunction:
		return b.opModuleGetFunction(req)
	case OpLaunchKernel:
		return b.opLaunchKernel(req)
	case OpMemAlloc:
		return b.opMemAlloc(req)
	case OpMemFree:
		return b.opMemFree(req)
	case OpMemcpyHtoD:
		return b.opMemcpyHtoD(req)
	case OpMemcpyDtoH:
		return b.opMemcpyDtoH(req)
	case OpMemcpyDtoD:
		return b.opMemcpyDtoD(req)
	case OpMemsetD8:
		return b.opMemsetD8(req)
	case OpStreamCreate:
		return b.opStreamCreate(req)
	case OpStreamDestroy:
		return b.opStreamDestroy(req)
	case OpStreamSynchronize:
		return b.opStreamSynchronize(req)
	case OpStreamQuery:
		return b.opStreamQuery(req)
	case OpEventCreate:
		return b.opEventCreate(req)
	case OpEventDestroy:
		return b.opEventDestroy(req)
	case OpEventRecord:
		return b.opEventRecord(req)
	case OpEventSynchronize:
		return b.opEventSynchronize(req)
	case OpEventQuery:
		return b.opEventQuery(req)
	case OpEventElapsedTime:
		return b.opEventElapsedTime(req)
	default:
		return CUDAErrorNotSupported, nil
	}
}

// Init invokes [OpInit] with flags=0.
func (b *MockBackend) Init() CUResult {
	var req [4]byte
	res, _ := b.Handle(OpInit, req[:])
	return res
}

// MemAlloc invokes [OpMemAlloc] and returns a synthetic device address.
func (b *MockBackend) MemAlloc(size uint64) (uint64, CUResult) {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], size)
	res, resp := b.Handle(OpMemAlloc, req[:])
	if res != CUDASuccess || len(resp) != 8 {
		return 0, res
	}
	return binary.LittleEndian.Uint64(resp), CUDASuccess
}

// MemFree invokes [OpMemFree] on ptr.
func (b *MockBackend) MemFree(ptr uint64) CUResult {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], ptr)
	res, _ := b.Handle(OpMemFree, req[:])
	return res
}

// MemcpyHtoD invokes [OpMemcpyHtoD] copying data to device address dst.
func (b *MockBackend) MemcpyHtoD(dst, stream uint64, async bool, data []byte) CUResult {
	req := make([]byte, 20+len(data))
	binary.LittleEndian.PutUint64(req[0:8], dst)
	binary.LittleEndian.PutUint64(req[8:16], stream)
	if async {
		binary.LittleEndian.PutUint32(req[16:20], 1)
	}
	copy(req[20:], data)
	res, _ := b.Handle(OpMemcpyHtoD, req)
	return res
}

// MemcpyDtoH invokes [OpMemcpyDtoH] copying count bytes from device address src.
func (b *MockBackend) MemcpyDtoH(src, count, stream uint64, async bool) ([]byte, CUResult) {
	var req [28]byte
	binary.LittleEndian.PutUint64(req[0:8], src)
	binary.LittleEndian.PutUint64(req[8:16], count)
	binary.LittleEndian.PutUint64(req[16:24], stream)
	if async {
		binary.LittleEndian.PutUint32(req[24:28], 1)
	}
	res, resp := b.Handle(OpMemcpyDtoH, req[:])
	if res != CUDASuccess {
		return nil, res
	}
	return resp, CUDASuccess
}

// MemcpyDtoD invokes [OpMemcpyDtoD] copying count bytes between device addresses.
func (b *MockBackend) MemcpyDtoD(dst, src, count, stream uint64, async bool) CUResult {
	var req [36]byte
	binary.LittleEndian.PutUint64(req[0:8], dst)
	binary.LittleEndian.PutUint64(req[8:16], src)
	binary.LittleEndian.PutUint64(req[16:24], count)
	binary.LittleEndian.PutUint64(req[24:32], stream)
	if async {
		binary.LittleEndian.PutUint32(req[32:36], 1)
	}
	res, _ := b.Handle(OpMemcpyDtoD, req[:])
	return res
}

// MemsetD8 invokes [OpMemsetD8] filling count bytes at dst with val.
func (b *MockBackend) MemsetD8(dst uint64, val byte, count uint64) CUResult {
	var req [17]byte
	binary.LittleEndian.PutUint64(req[0:8], dst)
	req[8] = val
	binary.LittleEndian.PutUint64(req[9:17], count)
	res, _ := b.Handle(OpMemsetD8, req[:])
	return res
}

// StreamCreate invokes [OpStreamCreate] and returns the stream handle.
func (b *MockBackend) StreamCreate() (uint64, CUResult) {
	var req [4]byte
	res, resp := b.Handle(OpStreamCreate, req[:])
	if res != CUDASuccess || len(resp) != 8 {
		return 0, res
	}
	return binary.LittleEndian.Uint64(resp), CUDASuccess
}

// StreamDestroy invokes [OpStreamDestroy].
func (b *MockBackend) StreamDestroy(stream uint64) CUResult {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], stream)
	res, _ := b.Handle(OpStreamDestroy, req[:])
	return res
}

// StreamSynchronize invokes [OpStreamSynchronize].
func (b *MockBackend) StreamSynchronize(stream uint64) CUResult {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], stream)
	res, _ := b.Handle(OpStreamSynchronize, req[:])
	return res
}

// StreamQuery invokes [OpStreamQuery].
func (b *MockBackend) StreamQuery(stream uint64) CUResult {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], stream)
	res, _ := b.Handle(OpStreamQuery, req[:])
	return res
}

// ModuleLoadData invokes [OpModuleLoadData] and returns the module handle.
func (b *MockBackend) ModuleLoadData(img []byte) (uint64, CUResult) {
	res, resp := b.Handle(OpModuleLoadData, img)
	if res != CUDASuccess || len(resp) != 8 {
		return 0, res
	}
	return binary.LittleEndian.Uint64(resp), CUDASuccess
}

// ModuleUnload invokes [OpModuleUnload].
func (b *MockBackend) ModuleUnload(mod uint64) CUResult {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], mod)
	res, _ := b.Handle(OpModuleUnload, req[:])
	return res
}

// ModuleGetFunction invokes [OpModuleGetFunction] and returns the function handle.
func (b *MockBackend) ModuleGetFunction(mod uint64, name string) (uint64, CUResult) {
	req := make([]byte, 8+len(name)+1)
	binary.LittleEndian.PutUint64(req[0:8], mod)
	copy(req[8:], name)
	res, resp := b.Handle(OpModuleGetFunction, req)
	if res != CUDASuccess || len(resp) < 8 {
		return 0, res
	}
	return binary.LittleEndian.Uint64(resp[0:8]), CUDASuccess
}

// LaunchKernel invokes [OpLaunchKernel].
func (b *MockBackend) LaunchKernel(fn uint64, grid, block [3]uint32, smem uint32, stream uint64, params []byte) CUResult {
	req := make([]byte, 48+len(params))
	binary.LittleEndian.PutUint64(req[0:8], fn)
	binary.LittleEndian.PutUint32(req[8:12], grid[0])
	binary.LittleEndian.PutUint32(req[12:16], grid[1])
	binary.LittleEndian.PutUint32(req[16:20], grid[2])
	binary.LittleEndian.PutUint32(req[20:24], block[0])
	binary.LittleEndian.PutUint32(req[24:28], block[1])
	binary.LittleEndian.PutUint32(req[28:32], block[2])
	binary.LittleEndian.PutUint32(req[32:36], smem)
	binary.LittleEndian.PutUint64(req[36:44], stream)
	binary.LittleEndian.PutUint32(req[44:48], uint32(len(params)))
	copy(req[48:], params)
	res, _ := b.Handle(OpLaunchKernel, req)
	return res
}

// EventCreate invokes [OpEventCreate] and returns the event handle.
func (b *MockBackend) EventCreate() (uint64, CUResult) {
	var req [4]byte
	res, resp := b.Handle(OpEventCreate, req[:])
	if res != CUDASuccess || len(resp) != 8 {
		return 0, res
	}
	return binary.LittleEndian.Uint64(resp), CUDASuccess
}

// EventDestroy invokes [OpEventDestroy].
func (b *MockBackend) EventDestroy(ev uint64) CUResult {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], ev)
	res, _ := b.Handle(OpEventDestroy, req[:])
	return res
}

// EventRecord invokes [OpEventRecord].
func (b *MockBackend) EventRecord(ev, stream uint64) CUResult {
	var req [16]byte
	binary.LittleEndian.PutUint64(req[0:8], ev)
	binary.LittleEndian.PutUint64(req[8:16], stream)
	res, _ := b.Handle(OpEventRecord, req[:])
	return res
}

// EventSynchronize invokes [OpEventSynchronize].
func (b *MockBackend) EventSynchronize(ev uint64) CUResult {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], ev)
	res, _ := b.Handle(OpEventSynchronize, req[:])
	return res
}

// EventQuery invokes [OpEventQuery].
func (b *MockBackend) EventQuery(ev uint64) CUResult {
	var req [8]byte
	binary.LittleEndian.PutUint64(req[:], ev)
	res, _ := b.Handle(OpEventQuery, req[:])
	return res
}

// EventElapsedTime invokes [OpEventElapsedTime] and returns deterministic
// synthetic elapsed milliseconds between start and end.
func (b *MockBackend) EventElapsedTime(start, end uint64) (float32, CUResult) {
	var req [16]byte
	binary.LittleEndian.PutUint64(req[0:8], start)
	binary.LittleEndian.PutUint64(req[8:16], end)
	res, resp := b.Handle(OpEventElapsedTime, req[:])
	if res != CUDASuccess || len(resp) != 4 {
		return 0, res
	}
	return math.Float32frombits(binary.LittleEndian.Uint32(resp)), CUDASuccess
}

func (b *MockBackend) allocHandle() uint64 {
	h := b.nextHandle
	b.nextHandle++
	return h
}

func (b *MockBackend) validDevice(dev int32) bool {
	return dev >= 0 && dev < b.cfg.DeviceCount
}

func (b *MockBackend) getStream(handle uint64) (*mockStream, bool) {
	if handle == 0 {
		return &b.defaultStream, true
	}
	s, ok := b.streams[handle]
	return s, ok
}

// lookupSliceLocked returns the backing slice for [ptr, ptr+size) inside a
// single live allocation, supporting pointer arithmetic (base + offset).
func (b *MockBackend) lookupSliceLocked(ptr, size uint64) ([]byte, CUResult) {
	if size == 0 {
		return nil, CUDASuccess
	}
	if len(b.allocs) == 0 || ptr < mockBaseVA {
		return nil, CUDAErrorInvalidValue
	}
	idx := sort.Search(len(b.allocs), func(i int) bool {
		return b.allocs[i].base > ptr
	})
	if idx == 0 {
		return nil, CUDAErrorInvalidValue
	}
	a := &b.allocs[idx-1]
	off := ptr - a.base
	if off >= a.size || size > a.size-off {
		return nil, CUDAErrorInvalidValue
	}
	return a.data[off : off+size], CUDASuccess
}

// mockMemView implements MemoryView while MockBackend.mu is held.
type mockMemView struct {
	b *MockBackend
}

func (m mockMemView) Slice(ptr uint64, size uint64) ([]byte, CUResult) {
	return m.b.lookupSliceLocked(ptr, size)
}

func (m mockMemView) Read(ptr uint64, dst []byte) CUResult {
	if len(dst) == 0 {
		return CUDASuccess
	}
	s, res := m.b.lookupSliceLocked(ptr, uint64(len(dst)))
	if res != CUDASuccess {
		return res
	}
	copy(dst, s)
	return CUDASuccess
}

func (m mockMemView) Write(ptr uint64, src []byte) CUResult {
	if len(src) == 0 {
		return CUDASuccess
	}
	s, res := m.b.lookupSliceLocked(ptr, uint64(len(src)))
	if res != CUDASuccess {
		return res
	}
	copy(s, src)
	return CUDASuccess
}

func (b *MockBackend) opInit(req []byte) (CUResult, []byte) {
	if len(req) != 4 {
		return CUDAErrorInvalidValue, nil
	}
	flags := binary.LittleEndian.Uint32(req)
	if flags != 0 {
		return CUDAErrorInvalidValue, nil
	}
	b.initialized = true
	return CUDASuccess, nil
}

func (b *MockBackend) opDriverGetVersion(req []byte) (CUResult, []byte) {
	if len(req) != 0 {
		return CUDAErrorInvalidValue, nil
	}
	var out [4]byte
	binary.LittleEndian.PutUint32(out[:], uint32(b.cfg.DriverVersion))
	return CUDASuccess, out[:]
}

func (b *MockBackend) opDeviceGetCount(req []byte) (CUResult, []byte) {
	if len(req) != 0 {
		return CUDAErrorInvalidValue, nil
	}
	var out [4]byte
	binary.LittleEndian.PutUint32(out[:], uint32(b.cfg.DeviceCount))
	return CUDASuccess, out[:]
}

func (b *MockBackend) opDeviceGet(req []byte) (CUResult, []byte) {
	if len(req) != 4 {
		return CUDAErrorInvalidValue, nil
	}
	ord := int32(binary.LittleEndian.Uint32(req))
	if !b.validDevice(ord) {
		return CUDAErrorInvalidValue, nil
	}
	var out [4]byte
	binary.LittleEndian.PutUint32(out[:], uint32(ord))
	return CUDASuccess, out[:]
}

func (b *MockBackend) opDeviceGetName(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	dev := int32(binary.LittleEndian.Uint32(req[0:4]))
	maxLen := binary.LittleEndian.Uint32(req[4:8])
	if !b.validDevice(dev) || maxLen == 0 {
		return CUDAErrorInvalidValue, nil
	}
	name := b.cfg.DeviceName
	if uint32(len(name)) >= maxLen {
		name = name[:maxLen-1]
	}
	return CUDASuccess, []byte(name)
}

func (b *MockBackend) opDeviceTotalMem(req []byte) (CUResult, []byte) {
	if len(req) != 4 {
		return CUDAErrorInvalidValue, nil
	}
	dev := int32(binary.LittleEndian.Uint32(req))
	if !b.validDevice(dev) {
		return CUDAErrorInvalidValue, nil
	}
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], b.cfg.MaxVRAMBytes)
	return CUDASuccess, out[:]
}

func (b *MockBackend) opDeviceGetAttribute(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	attr := int32(binary.LittleEndian.Uint32(req[0:4]))
	dev := int32(binary.LittleEndian.Uint32(req[4:8]))
	if !b.validDevice(dev) {
		return CUDAErrorInvalidValue, nil
	}
	var val int32
	if v, ok := b.cfg.Attributes[attr]; ok {
		val = v
	} else {
		val = defaultDeviceAttribute(attr)
	}
	var out [4]byte
	binary.LittleEndian.PutUint32(out[:], uint32(val))
	return CUDASuccess, out[:]
}

func defaultDeviceAttribute(attr int32) int32 {
	switch attr {
	case AttrMaxThreadsPerBlock:
		return 1024
	case AttrMaxBlockDimX, AttrMaxBlockDimY:
		return 1024
	case AttrMaxBlockDimZ:
		return 64
	case AttrMaxGridDimX:
		return 2147483647
	case AttrMaxGridDimY, AttrMaxGridDimZ:
		return 65535
	case AttrMaxSharedMemoryPerBlock:
		return 49152
	case AttrWarpSize:
		return 32
	case AttrMultiprocessorCount:
		return 16
	case AttrComputeCapabilityMajor:
		return 9
	case AttrComputeCapabilityMinor:
		return 0
	case AttrManagedMemory:
		return 0
	case AttrConcurrentManagedAccess:
		return 0
	default:
		return 0
	}
}

func (b *MockBackend) opPrimaryCtxRetain(req []byte) (CUResult, []byte) {
	if len(req) != 4 {
		return CUDAErrorInvalidValue, nil
	}
	dev := int32(binary.LittleEndian.Uint32(req))
	if !b.validDevice(dev) {
		return CUDAErrorInvalidValue, nil
	}
	st := b.primaryCtxs[dev]
	if st == nil {
		st = &primaryCtxState{}
		b.primaryCtxs[dev] = st
	}
	if st.handle == 0 {
		st.handle = b.allocHandle()
		b.ctxs[st.handle] = dev
	}
	st.refs++
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], st.handle)
	return CUDASuccess, out[:]
}

func (b *MockBackend) opPrimaryCtxRelease(req []byte) (CUResult, []byte) {
	if len(req) != 4 {
		return CUDAErrorInvalidValue, nil
	}
	dev := int32(binary.LittleEndian.Uint32(req))
	if !b.validDevice(dev) {
		return CUDAErrorInvalidValue, nil
	}
	st := b.primaryCtxs[dev]
	if st == nil || st.refs == 0 {
		return CUDASuccess, nil
	}
	st.refs--
	if st.refs == 0 {
		delete(b.ctxs, st.handle)
		if b.currentCtx == st.handle {
			b.currentCtx = 0
		}
		st.handle = 0
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opCtxCreate(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	_ = binary.LittleEndian.Uint32(req[0:4]) // flags
	dev := int32(binary.LittleEndian.Uint32(req[4:8]))
	if !b.validDevice(dev) {
		return CUDAErrorInvalidValue, nil
	}
	h := b.allocHandle()
	b.ctxs[h] = dev
	b.currentCtx = h
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], h)
	return CUDASuccess, out[:]
}

func (b *MockBackend) opCtxDestroy(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	h := binary.LittleEndian.Uint64(req)
	if _, ok := b.ctxs[h]; !ok {
		return CUDAErrorInvalidHandle, nil
	}
	delete(b.ctxs, h)
	if b.currentCtx == h {
		b.currentCtx = 0
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opCtxSetCurrent(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	h := binary.LittleEndian.Uint64(req)
	if h != 0 {
		if _, ok := b.ctxs[h]; !ok {
			return CUDAErrorInvalidHandle, nil
		}
	}
	b.currentCtx = h
	return CUDASuccess, nil
}

func (b *MockBackend) opCtxGetCurrent(req []byte) (CUResult, []byte) {
	if len(req) != 0 {
		return CUDAErrorInvalidValue, nil
	}
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], b.currentCtx)
	return CUDASuccess, out[:]
}

func (b *MockBackend) opCtxSynchronize(req []byte) (CUResult, []byte) {
	if len(req) != 0 {
		return CUDAErrorInvalidValue, nil
	}
	b.defaultStream.dirty = false
	b.defaultStream.notReady = 0
	for _, s := range b.streams {
		s.dirty = false
		s.notReady = 0
	}
	for _, ev := range b.events {
		ev.notReady = 0
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opModuleLoadData(req []byte) (CUResult, []byte) {
	if len(req) == 0 {
		return CUDAErrorInvalidValue, nil
	}
	img := make([]byte, len(req))
	copy(img, req)
	h := b.allocHandle()
	b.modules[h] = &mockModule{image: img}
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], h)
	return CUDASuccess, out[:]
}

func (b *MockBackend) opModuleUnload(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	h := binary.LittleEndian.Uint64(req)
	if _, ok := b.modules[h]; !ok {
		return CUDAErrorInvalidHandle, nil
	}
	delete(b.modules, h)
	for fh, fn := range b.funcs {
		if fn.mod == h {
			delete(b.funcs, fh)
		}
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opModuleGetFunction(req []byte) (CUResult, []byte) {
	if len(req) < 8 {
		return CUDAErrorInvalidValue, nil
	}
	mod := binary.LittleEndian.Uint64(req[0:8])
	if _, ok := b.modules[mod]; !ok {
		return CUDAErrorInvalidHandle, nil
	}
	nameBytes := bytes.TrimRight(req[8:], "\x00")
	if len(nameBytes) == 0 {
		return CUDAErrorInvalidValue, nil
	}
	name := string(nameBytes)
	stub := b.kernels[name]
	h := b.allocHandle()
	b.funcs[h] = &mockFunc{
		mod:  mod,
		name: name,
		stub: stub,
	}

	var params []ParamInfo
	if stub != nil {
		params = stub.params
	}
	out := make([]byte, 12+8*len(params))
	binary.LittleEndian.PutUint64(out[0:8], h)
	binary.LittleEndian.PutUint32(out[8:12], uint32(len(params)))
	for i, p := range params {
		off := 12 + 8*i
		binary.LittleEndian.PutUint32(out[off:off+4], p.Offset)
		binary.LittleEndian.PutUint32(out[off+4:off+8], p.Size)
	}
	return CUDASuccess, out
}

func (b *MockBackend) opLaunchKernel(req []byte) (CUResult, []byte) {
	// Fixed header: u64 fn + 6*u32 grid/block + u32 smem + u64 stream + u32 paramLen = 48 bytes.
	if len(req) < 48 {
		return CUDAErrorInvalidValue, nil
	}
	fnHandle := binary.LittleEndian.Uint64(req[0:8])
	grid := [3]uint32{
		binary.LittleEndian.Uint32(req[8:12]),
		binary.LittleEndian.Uint32(req[12:16]),
		binary.LittleEndian.Uint32(req[16:20]),
	}
	block := [3]uint32{
		binary.LittleEndian.Uint32(req[20:24]),
		binary.LittleEndian.Uint32(req[24:28]),
		binary.LittleEndian.Uint32(req[28:32]),
	}
	_ = binary.LittleEndian.Uint32(req[32:36]) // smem
	streamHandle := binary.LittleEndian.Uint64(req[36:44])
	paramLen := binary.LittleEndian.Uint32(req[44:48])
	if uint64(len(req)-48) != uint64(paramLen) {
		return CUDAErrorInvalidValue, nil
	}

	fn, ok := b.funcs[fnHandle]
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	s, ok := b.getStream(streamHandle)
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}

	s.dirty = true
	s.notReady = b.cfg.NotReadyCount

	if fn.stub != nil && fn.stub.fn != nil {
		res := fn.stub.fn(mockMemView{b: b}, grid, block, req[48:])
		if res != CUDASuccess {
			return res, nil
		}
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opMemAlloc(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	size := binary.LittleEndian.Uint64(req)
	if size == 0 {
		return CUDAErrorInvalidValue, nil
	}
	if size > b.cfg.MaxVRAMBytes || b.allocatedBytes > b.cfg.MaxVRAMBytes-size {
		return CUDAErrorOutOfMemory, nil
	}

	base := b.nextVA
	stride := alignUp(size, mockAlign) + mockGuardGap
	b.nextVA += stride

	b.allocs = append(b.allocs, allocEntry{
		base: base,
		size: size,
		data: make([]byte, size),
	})
	b.allocatedBytes += size

	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], base)
	return CUDASuccess, out[:]
}

func (b *MockBackend) opMemFree(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	ptr := binary.LittleEndian.Uint64(req)
	if ptr == 0 {
		return CUDASuccess, nil
	}
	if _, wasFreed := b.freed[ptr]; wasFreed {
		b.doubleFrees++
		return CUDAErrorInvalidValue, nil
	}
	idx := sort.Search(len(b.allocs), func(i int) bool {
		return b.allocs[i].base >= ptr
	})
	if idx >= len(b.allocs) || b.allocs[idx].base != ptr {
		return CUDAErrorInvalidValue, nil
	}
	size := b.allocs[idx].size
	copy(b.allocs[idx:], b.allocs[idx+1:])
	b.allocs[len(b.allocs)-1] = allocEntry{}
	b.allocs = b.allocs[:len(b.allocs)-1]
	b.allocatedBytes -= size
	b.freed[ptr] = struct{}{}
	return CUDASuccess, nil
}

func (b *MockBackend) opMemcpyHtoD(req []byte) (CUResult, []byte) {
	// u64 dst + u64 stream + u32 async + dataBytes
	if len(req) < 20 {
		return CUDAErrorInvalidValue, nil
	}
	dst := binary.LittleEndian.Uint64(req[0:8])
	streamHandle := binary.LittleEndian.Uint64(req[8:16])
	async := binary.LittleEndian.Uint32(req[16:20])
	data := req[20:]

	s, ok := b.getStream(streamHandle)
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	if len(data) > 0 {
		slab, res := b.lookupSliceLocked(dst, uint64(len(data)))
		if res != CUDASuccess {
			return res, nil
		}
		copy(slab, data)
	}
	if async != 0 {
		s.dirty = true
		s.notReady = b.cfg.NotReadyCount
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opMemcpyDtoH(req []byte) (CUResult, []byte) {
	// u64 src + u64 count + u64 stream + u32 async = 28 bytes
	if len(req) != 28 {
		return CUDAErrorInvalidValue, nil
	}
	src := binary.LittleEndian.Uint64(req[0:8])
	count := binary.LittleEndian.Uint64(req[8:16])
	streamHandle := binary.LittleEndian.Uint64(req[16:24])
	async := binary.LittleEndian.Uint32(req[24:28])

	s, ok := b.getStream(streamHandle)
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	if count == 0 {
		return CUDASuccess, nil
	}
	slab, res := b.lookupSliceLocked(src, count)
	if res != CUDASuccess {
		return res, nil
	}

	out := make([]byte, count)
	if async != 0 && b.cfg.PoisonAsyncDtoH && s.dirty {
		fillPoison(out)
		b.poisonedReads++
		return CUDASuccess, out
	}
	copy(out, slab)
	return CUDASuccess, out
}

func (b *MockBackend) opMemcpyDtoD(req []byte) (CUResult, []byte) {
	// u64 dst + u64 src + u64 count + u64 stream + u32 async = 36 bytes
	if len(req) != 36 {
		return CUDAErrorInvalidValue, nil
	}
	dst := binary.LittleEndian.Uint64(req[0:8])
	src := binary.LittleEndian.Uint64(req[8:16])
	count := binary.LittleEndian.Uint64(req[16:24])
	streamHandle := binary.LittleEndian.Uint64(req[24:32])
	async := binary.LittleEndian.Uint32(req[32:36])

	s, ok := b.getStream(streamHandle)
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	if count > 0 {
		dstSlab, res := b.lookupSliceLocked(dst, count)
		if res != CUDASuccess {
			return res, nil
		}
		srcSlab, res := b.lookupSliceLocked(src, count)
		if res != CUDASuccess {
			return res, nil
		}
		copy(dstSlab, srcSlab)
	}
	if async != 0 {
		s.dirty = true
		s.notReady = b.cfg.NotReadyCount
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opMemsetD8(req []byte) (CUResult, []byte) {
	// u64 dst + u8 val + u64 count = 17 bytes
	if len(req) != 17 {
		return CUDAErrorInvalidValue, nil
	}
	dst := binary.LittleEndian.Uint64(req[0:8])
	val := req[8]
	count := binary.LittleEndian.Uint64(req[9:17])
	if count == 0 {
		return CUDASuccess, nil
	}
	slab, res := b.lookupSliceLocked(dst, count)
	if res != CUDASuccess {
		return res, nil
	}
	for i := range slab {
		slab[i] = val
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opStreamCreate(req []byte) (CUResult, []byte) {
	if len(req) != 4 {
		return CUDAErrorInvalidValue, nil
	}
	_ = binary.LittleEndian.Uint32(req) // flags
	h := b.allocHandle()
	b.streams[h] = &mockStream{}
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], h)
	return CUDASuccess, out[:]
}

func (b *MockBackend) opStreamDestroy(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	h := binary.LittleEndian.Uint64(req)
	if h == 0 {
		return CUDAErrorInvalidHandle, nil
	}
	if _, ok := b.streams[h]; !ok {
		return CUDAErrorInvalidHandle, nil
	}
	delete(b.streams, h)
	return CUDASuccess, nil
}

func (b *MockBackend) opStreamSynchronize(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	h := binary.LittleEndian.Uint64(req)
	s, ok := b.getStream(h)
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	s.dirty = false
	s.notReady = 0
	return CUDASuccess, nil
}

func (b *MockBackend) opStreamQuery(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	h := binary.LittleEndian.Uint64(req)
	s, ok := b.getStream(h)
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	if s.notReady > 0 {
		s.notReady--
		return CUDAErrorNotReady, nil
	}
	s.dirty = false
	return CUDASuccess, nil
}

func (b *MockBackend) opEventCreate(req []byte) (CUResult, []byte) {
	if len(req) != 4 {
		return CUDAErrorInvalidValue, nil
	}
	_ = binary.LittleEndian.Uint32(req) // flags
	h := b.allocHandle()
	b.events[h] = &mockEvent{}
	var out [8]byte
	binary.LittleEndian.PutUint64(out[:], h)
	return CUDASuccess, out[:]
}

func (b *MockBackend) opEventDestroy(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	h := binary.LittleEndian.Uint64(req)
	if _, ok := b.events[h]; !ok {
		return CUDAErrorInvalidHandle, nil
	}
	delete(b.events, h)
	return CUDASuccess, nil
}

func (b *MockBackend) opEventRecord(req []byte) (CUResult, []byte) {
	if len(req) != 16 {
		return CUDAErrorInvalidValue, nil
	}
	eh := binary.LittleEndian.Uint64(req[0:8])
	sh := binary.LittleEndian.Uint64(req[8:16])
	ev, ok := b.events[eh]
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	if _, ok := b.getStream(sh); !ok {
		return CUDAErrorInvalidHandle, nil
	}
	b.eventTick++
	ev.stream = sh
	ev.recorded = true
	ev.recordedTick = b.eventTick
	ev.notReady = b.cfg.NotReadyCount
	return CUDASuccess, nil
}

func (b *MockBackend) opEventSynchronize(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	eh := binary.LittleEndian.Uint64(req)
	ev, ok := b.events[eh]
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	ev.notReady = 0
	if ev.recorded {
		if s, ok := b.getStream(ev.stream); ok {
			s.dirty = false
			s.notReady = 0
		}
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opEventQuery(req []byte) (CUResult, []byte) {
	if len(req) != 8 {
		return CUDAErrorInvalidValue, nil
	}
	eh := binary.LittleEndian.Uint64(req)
	ev, ok := b.events[eh]
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	if ev.notReady > 0 {
		ev.notReady--
		return CUDAErrorNotReady, nil
	}
	if ev.recorded {
		if s, ok := b.getStream(ev.stream); ok {
			s.dirty = false
		}
	}
	return CUDASuccess, nil
}

func (b *MockBackend) opEventElapsedTime(req []byte) (CUResult, []byte) {
	if len(req) != 16 {
		return CUDAErrorInvalidValue, nil
	}
	e1h := binary.LittleEndian.Uint64(req[0:8])
	e2h := binary.LittleEndian.Uint64(req[8:16])
	e1, ok := b.events[e1h]
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	e2, ok := b.events[e2h]
	if !ok {
		return CUDAErrorInvalidHandle, nil
	}
	if !e1.recorded || !e2.recorded || e1.notReady > 0 || e2.notReady > 0 {
		return CUDAErrorNotReady, nil
	}
	ms := float32(int64(e2.recordedTick) - int64(e1.recordedTick))
	var out [4]byte
	binary.LittleEndian.PutUint32(out[:], math.Float32bits(ms))
	return CUDASuccess, out[:]
}

func alignUp(n, align uint64) uint64 {
	return (n + align - 1) &^ (align - 1)
}

func fillPoison(dst []byte) {
	var pat [4]byte
	binary.LittleEndian.PutUint32(pat[:], poisonWord)
	for i := 0; i < len(dst); i++ {
		dst[i] = pat[i&3]
	}
}
