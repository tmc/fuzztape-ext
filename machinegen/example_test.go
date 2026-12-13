package machinegen_test

import (
	"fmt"
	"strings"

	"github.com/tmc/fuzztape-ext/machinegen"
)

func Example() {
	res, err := machinegen.Generate(machinegen.Config{
		Package:  "sync",
		TypeName: "Map",
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(len(res.Methods) > 0, strings.Contains(string(res.Source), "TestMapMachine"))
	// Output:
	// true true
}

func ExampleGenerate() {
	res, err := machinegen.Generate(machinegen.Config{
		Package:  "container/list",
		TypeName: "List",
		NoPanic:  true,
		RaceDiff: true,
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(strings.Contains(string(res.Source), "handlesElement"))
	fmt.Println(strings.Contains(string(res.Source), "TestListMachineRaceDiff"))
	// Output:
	// true
	// true
}
