// Package linearize checks whether a concurrent execution history of
// invocation/return operations is linearizable with respect to a sequential
// [Model].
//
// It uses a stdlib-only Porcupine/Wing-and-Gong memoized search over
// linearized operation bitsets. An operation may be linearized next whenever
// its [Op.Call] timestamp is no greater than the earliest [Op.Return]
// timestamp among all remaining un-linearized operations.
package linearize
