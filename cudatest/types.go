package cudatest

import "fmt"

// CUResult is a CUDA Driver API status code.
type CUResult uint32

const (
	CUDASuccess             CUResult = 0
	CUDAErrorInvalidValue   CUResult = 1
	CUDAErrorOutOfMemory    CUResult = 2
	CUDAErrorNotInitialized CUResult = 3
	CUDAErrorInvalidContext CUResult = 201
	CUDAErrorInvalidHandle  CUResult = 400
	CUDAErrorNotFound       CUResult = 500
	CUDAErrorNotReady       CUResult = 600
	CUDAErrorLaunchFailed   CUResult = 719
	CUDAErrorNotSupported   CUResult = 801
)

// String returns the CUDA Driver API symbolic name for r.
func (r CUResult) String() string {
	switch r {
	case CUDASuccess:
		return "CUDA_SUCCESS"
	case CUDAErrorInvalidValue:
		return "CUDA_ERROR_INVALID_VALUE"
	case CUDAErrorOutOfMemory:
		return "CUDA_ERROR_OUT_OF_MEMORY"
	case CUDAErrorNotInitialized:
		return "CUDA_ERROR_NOT_INITIALIZED"
	case CUDAErrorInvalidContext:
		return "CUDA_ERROR_INVALID_CONTEXT"
	case CUDAErrorInvalidHandle:
		return "CUDA_ERROR_INVALID_HANDLE"
	case CUDAErrorNotFound:
		return "CUDA_ERROR_NOT_FOUND"
	case CUDAErrorNotReady:
		return "CUDA_ERROR_NOT_READY"
	case CUDAErrorLaunchFailed:
		return "CUDA_ERROR_LAUNCH_FAILED"
	case CUDAErrorNotSupported:
		return "CUDA_ERROR_NOT_SUPPORTED"
	default:
		return fmt.Sprintf("CUResult(%d)", uint32(r))
	}
}

// Error implements the error interface.
func (r CUResult) Error() string {
	return r.String()
}

// Op identifies a CUDA Driver API operation handled by [MockBackend].
type Op uint32

const (
	OpAny                Op = 0 // wildcard for fault injection
	OpInit               Op = 1
	OpDriverGetVersion   Op = 2
	OpDeviceGetCount     Op = 3
	OpDeviceGet          Op = 4
	OpDeviceGetName      Op = 5
	OpDeviceTotalMem     Op = 6
	OpDeviceGetAttribute Op = 7
	OpPrimaryCtxRetain   Op = 8
	OpPrimaryCtxRelease  Op = 9
	OpCtxCreate          Op = 10
	OpCtxDestroy         Op = 11
	OpCtxSetCurrent      Op = 12
	OpCtxGetCurrent      Op = 13
	OpCtxSynchronize     Op = 14
	OpModuleLoadData     Op = 15
	OpModuleUnload       Op = 16
	OpModuleGetFunction  Op = 17
	OpLaunchKernel       Op = 18
	OpMemAlloc           Op = 19
	OpMemFree            Op = 20
	OpMemcpyHtoD         Op = 21
	OpMemcpyDtoH         Op = 22
	OpMemcpyDtoD         Op = 23
	OpMemsetD8           Op = 24
	OpStreamCreate       Op = 25
	OpStreamDestroy      Op = 26
	OpStreamSynchronize  Op = 27
	OpStreamQuery        Op = 28
	OpEventCreate        Op = 29
	OpEventDestroy       Op = 30
	OpEventRecord        Op = 31
	OpEventSynchronize   Op = 32
	OpEventQuery         Op = 33
	OpEventElapsedTime   Op = 34

	maxOp = OpEventElapsedTime
)

// String returns the opcode name.
func (op Op) String() string {
	switch op {
	case OpAny:
		return "Any"
	case OpInit:
		return "Init"
	case OpDriverGetVersion:
		return "DriverGetVersion"
	case OpDeviceGetCount:
		return "DeviceGetCount"
	case OpDeviceGet:
		return "DeviceGet"
	case OpDeviceGetName:
		return "DeviceGetName"
	case OpDeviceTotalMem:
		return "DeviceTotalMem"
	case OpDeviceGetAttribute:
		return "DeviceGetAttribute"
	case OpPrimaryCtxRetain:
		return "PrimaryCtxRetain"
	case OpPrimaryCtxRelease:
		return "PrimaryCtxRelease"
	case OpCtxCreate:
		return "CtxCreate"
	case OpCtxDestroy:
		return "CtxDestroy"
	case OpCtxSetCurrent:
		return "CtxSetCurrent"
	case OpCtxGetCurrent:
		return "CtxGetCurrent"
	case OpCtxSynchronize:
		return "CtxSynchronize"
	case OpModuleLoadData:
		return "ModuleLoadData"
	case OpModuleUnload:
		return "ModuleUnload"
	case OpModuleGetFunction:
		return "ModuleGetFunction"
	case OpLaunchKernel:
		return "LaunchKernel"
	case OpMemAlloc:
		return "MemAlloc"
	case OpMemFree:
		return "MemFree"
	case OpMemcpyHtoD:
		return "MemcpyHtoD"
	case OpMemcpyDtoH:
		return "MemcpyDtoH"
	case OpMemcpyDtoD:
		return "MemcpyDtoD"
	case OpMemsetD8:
		return "MemsetD8"
	case OpStreamCreate:
		return "StreamCreate"
	case OpStreamDestroy:
		return "StreamDestroy"
	case OpStreamSynchronize:
		return "StreamSynchronize"
	case OpStreamQuery:
		return "StreamQuery"
	case OpEventCreate:
		return "EventCreate"
	case OpEventDestroy:
		return "EventDestroy"
	case OpEventRecord:
		return "EventRecord"
	case OpEventSynchronize:
		return "EventSynchronize"
	case OpEventQuery:
		return "EventQuery"
	case OpEventElapsedTime:
		return "EventElapsedTime"
	default:
		return fmt.Sprintf("Op(%d)", uint32(op))
	}
}

// Common CUDA device attribute identifiers.
const (
	AttrMaxThreadsPerBlock      int32 = 1
	AttrMaxBlockDimX            int32 = 2
	AttrMaxBlockDimY            int32 = 3
	AttrMaxBlockDimZ            int32 = 4
	AttrMaxGridDimX             int32 = 5
	AttrMaxGridDimY             int32 = 6
	AttrMaxGridDimZ             int32 = 7
	AttrMaxSharedMemoryPerBlock int32 = 8
	AttrWarpSize                int32 = 10
	AttrMultiprocessorCount     int32 = 16
	AttrComputeCapabilityMajor  int32 = 75
	AttrComputeCapabilityMinor  int32 = 76
	AttrManagedMemory           int32 = 83
	AttrConcurrentManagedAccess int32 = 89
)

// ParamInfo describes one kernel parameter's byte offset and size within
// the packed [OpLaunchKernel] parameter buffer.
type ParamInfo struct {
	Offset uint32
	Size   uint32
}
