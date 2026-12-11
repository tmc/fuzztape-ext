package cudatest

import (
	"fmt"

	"github.com/tmc/fuzztape"
)

var (
	defaultFaultOps  = []Op{OpAny}
	defaultFaultErrs = []CUResult{CUDAErrorOutOfMemory, CUDAErrorLaunchFailed, CUDAErrorInvalidValue}
)

// FailOp returns a [fuzztape.Op] that draws an opcode from ops, a status code
// from errs, and a 1-based match count in [1, maxNth], then arms
// [MockBackend.FailNth] on gpu(s).
//
// Empty ops defaults to [OpAny]; empty errs defaults to OOM, launch failure,
// and invalid value; maxNth <= 0 defaults to 4.
func FailOp[S any](name string, gpu func(S) *MockBackend, ops []Op, errs []CUResult, maxNth int) fuzztape.Op[S] {
	opList := append([]Op(nil), ops...)
	if len(opList) == 0 {
		opList = defaultFaultOps
	}
	errList := append([]CUResult(nil), errs...)
	if len(errList) == 0 {
		errList = defaultFaultErrs
	}
	if maxNth <= 0 {
		maxNth = 4
	}
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			op := fuzztape.Pick(t, opList)
			errCode := fuzztape.Pick(t, errList)
			nth := fuzztape.IntRange(1, maxNth)(t.Tape)
			t.RecordArgs(fmt.Sprintf("%s#%d->%s", op, nth, errCode))
			gpu(s).FailNth(nth, op, errCode)
		},
	}
}

// PoisonOp returns a [fuzztape.Op] that toggles async device-to-host copy
// poisoning on gpu(s) from the fuzztape tape.
func PoisonOp[S any](name string, gpu func(S) *MockBackend) fuzztape.Op[S] {
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			enabled := t.Bool()
			t.RecordArgs(fmt.Sprintf("poison=%t", enabled))
			gpu(s).SetPoisonAsyncDtoH(enabled)
		},
	}
}

// NotReadyOp returns a [fuzztape.Op] that draws a count in [0, maxCount] from
// the tape and configures [MockBackend.SetNotReadyCount] on gpu(s).
// maxCount <= 0 defaults to 3.
func NotReadyOp[S any](name string, gpu func(S) *MockBackend, maxCount int) fuzztape.Op[S] {
	if maxCount <= 0 {
		maxCount = 3
	}
	return fuzztape.Op[S]{
		Name: name,
		Apply: func(t *fuzztape.T, s S) {
			n := fuzztape.IntRange(0, maxCount)(t.Tape)
			t.RecordArgs(fmt.Sprintf("notReady=%d", n))
			gpu(s).SetNotReadyCount(n)
		},
	}
}

// CheckClean fails t if gpu reports any leaked allocations, double frees, or
// poisoned async reads.
func CheckClean(t *fuzztape.T, gpu *MockBackend) {
	if n := gpu.LeakedAllocs(); n > 0 {
		t.Fatalf("cudatest: leaked %d allocation(s) (%d bytes)", n, gpu.LeakedBytes())
	}
	if n := gpu.DoubleFreeCount(); n > 0 {
		t.Fatalf("cudatest: detected %d double-free(s)", n)
	}
	if n := gpu.PoisonedReadCount(); n > 0 {
		t.Fatalf("cudatest: detected %d poisoned async DtoH read(s)", n)
	}
}
