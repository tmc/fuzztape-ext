// Package machinegen generates a [fuzztape.Machine] test skeleton from a Go
// type's exported methods using golang.org/x/tools/go/packages.
//
// Each supported exported method becomes one [fuzztape.Op] with arguments
// drawn by type from the tape, a state struct holding the value under test
// (plus any pointer handles returned by methods), and TODO hooks for a
// reference model and Check invariants.
//
//	res, err := machinegen.Generate(machinegen.Config{
//		Package:  "container/list",
//		TypeName: "List",
//	})
package machinegen
