// Package learn learns an sc statechart of a system by Mealy L*, with
// fuzztape's Machine.Run on the strict statechart bridge as the
// equivalence oracle.
//
// The system is seen through a mapper, a [System] whose Step applies a
// concrete event of the chart's alphabet and returns an abstract
// observation. [Learn] asks membership queries of fresh systems and
// equivalence queries of an [Oracle]. A [RunOracle] emits each
// hypothesis as a chart ([Mealy.Chart]) and runs it beside the system
// with Machine.Run, in a child test process, starting cases from the
// hypothesis's access words.
//
// A learned chart is a suggestion for review, never an accepted model.
//
// L* learns the abstract system exactly only if it is finite and small
// under the mapper. When data feeds the system's control, as when a
// calculator's arithmetic decides whether its display is zero, the
// abstract states carry the data and no small chart exists without
// registers.
package learn
