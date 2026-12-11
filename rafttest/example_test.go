package rafttest_test

import (
	"fmt"

	"github.com/tmc/fuzztape-exp/rafttest"
)

func Example() {
	c, err := rafttest.NewCluster(3)
	if err != nil {
		fmt.Println(err)
		return
	}
	_ = c.Tick(1)
	snap := c.Snapshot()
	fmt.Println(len(snap["currentTerm"].(map[int]int)))
	// Output:
	// 3
}

func ExampleSpec() {
	spec, err := rafttest.Spec(3)
	fmt.Println(spec != nil, err)
	// Output:
	// true <nil>
}

func ExampleNewCluster() {
	c, err := rafttest.NewCluster(3)
	fmt.Println(c != nil, err)
	// Output:
	// true <nil>
}

func ExampleCluster_Tick() {
	c, _ := rafttest.NewCluster(3)
	fmt.Println(c.Tick(1))
	// Output:
	// <nil>
}

func ExampleCluster_Propose() {
	c, _ := rafttest.NewCluster(3)
	fmt.Println(c.Propose(1, []byte("hello")))
	// Output:
	// <nil>
}

func ExampleCluster_PendingMessages() {
	c, _ := rafttest.NewCluster(3)
	fmt.Println(c.PendingMessages() >= 0)
	// Output:
	// true
}

func ExampleCluster_Deliver() {
	c, _ := rafttest.NewCluster(3)
	// Tick node 1 until it starts an election and queues RequestVote messages.
	for range 12 {
		_ = c.Tick(1)
	}
	fmt.Println(c.PendingMessages() > 0, c.Deliver(0))
	// Output:
	// true <nil>
}

func ExampleCluster_Drop() {
	c, _ := rafttest.NewCluster(3)
	for range 12 {
		_ = c.Tick(1)
	}
	fmt.Println(c.PendingMessages() > 0, c.Drop(0))
	// Output:
	// true <nil>
}

func ExampleCluster_Campaign() {
	c, _ := rafttest.NewCluster(3)
	fmt.Println(c.Campaign(1), c.PendingMessages() > 0)
	// Output:
	// <nil> true
}

func ExampleNewClusterWithOptions() {
	c, err := rafttest.NewClusterWithOptions(3, rafttest.ClusterOptions{
		OnReady: rafttest.DefaultReadyHandler,
	})
	fmt.Println(c != nil, err)
	// Output:
	// true <nil>
}

func ExampleDefaultReadyHandler() {
	var h rafttest.ReadyHandler = rafttest.DefaultReadyHandler
	fmt.Println(h != nil)
	// Output:
	// true
}

func ExampleCluster_Restart() {
	c, _ := rafttest.NewCluster(3)
	_ = c.Campaign(1)
	fmt.Println(c.Restart(1))
	// Output:
	// <nil>
}

func ExampleCluster_Snapshot() {
	c, _ := rafttest.NewCluster(3)
	snap := c.Snapshot()
	fmt.Println(snap["state"].(map[int]string)[1])
	// Output:
	// Follower
}
