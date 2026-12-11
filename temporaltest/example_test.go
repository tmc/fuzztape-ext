package temporaltest_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/temporaltest"
)

func echoWorkflow(ctx workflow.Context, msg string) (string, error) {
	return "echo:" + msg, nil
}

func Example() {
	sched := temporaltest.Schedule{
		Events: []temporaltest.Event{{At: time.Second, Kind: temporaltest.KindCancel}},
	}
	out := temporaltest.Run(echoWorkflow, sched, temporaltest.Options{
		Args: []any{"hi"},
	})
	var got string
	_ = out.Decode(&got)
	fmt.Println(out.Completed, got)
	// Output:
	// true echo:hi
}

func ExampleKind_String() {
	fmt.Println(temporaltest.KindSignal, temporaltest.KindUpdate, temporaltest.KindQuery, temporaltest.KindCancel)
	// Output:
	// signal update query cancel
}

func ExampleEvent_String() {
	fmt.Println(temporaltest.Event{At: 500 * time.Millisecond, Kind: temporaltest.KindSignal, Name: "addItem", Arg: "book"})
	fmt.Println(temporaltest.Event{At: time.Second, Kind: temporaltest.KindCancel})
	// Output:
	// @500ms signal addItem(book)
	// @1s cancel
}

func ExampleActivityOutcome_String() {
	fmt.Println(temporaltest.ActivityOutcome{})
	fmt.Println(temporaltest.ActivityOutcome{Result: "ok-id", Delay: 200 * time.Millisecond})
	// Output:
	// ok
	// ok=ok-id delay=200ms
}

func ExampleSchedule_String() {
	s := temporaltest.Schedule{
		Events: []temporaltest.Event{
			{At: 100 * time.Millisecond, Kind: temporaltest.KindSignal, Name: "ping"},
		},
	}
	fmt.Println(s)
	// Output:
	// @100ms signal ping
}

func ExampleDraw() {
	ft := fuzztape.NewT(new(testing.T), []byte{0, 0})
	sched := temporaltest.Draw(ft, temporaltest.Spec{
		MaxEvents:   4,
		AllowCancel: true,
	})
	fmt.Println(len(sched.Events))
	// Output:
	// 0
}

func ExampleRun() {
	out := temporaltest.Run(echoWorkflow, temporaltest.Schedule{}, temporaltest.Options{
		Args: []any{"world"},
	})
	var got string
	_ = out.Decode(&got)
	fmt.Println(got)
	// Output:
	// echo:world
}

func ExampleOutcome_Decode() {
	out := temporaltest.Run(echoWorkflow, temporaltest.Schedule{}, temporaltest.Options{
		Args: []any{"42"},
	})
	var got string
	_ = out.Decode(&got)
	fmt.Println(got)
	// Output:
	// echo:42
}

func ExampleStartDevServer() {
	_, err := temporaltest.StartDevServer(context.Background(), "")
	fmt.Println(err)
	// Output:
	// temporaltest: TEMPORAL_CLI not set (will not download)
}

func ExampleStartDevServerFromEnv() {
	// Starts a local dev server only when TEMPORAL_CLI is set.
	srv, err := temporaltest.StartDevServerFromEnv(context.Background())
	if err == nil {
		_ = srv.Stop()
	}
}

func ExampleReplayCompat() {
	var srv *temporaltest.DevServer
	_ = temporaltest.ReplayCompat(context.Background(), srv, echoWorkflow, echoWorkflow, temporaltest.Schedule{}, temporaltest.ReplayOptions{})
}

func ExampleRunWithWorkerCrash() {
	var (
		srv *temporaltest.DevServer
		got string
	)
	_ = temporaltest.RunWithWorkerCrash(context.Background(), srv, echoWorkflow, temporaltest.Schedule{}, temporaltest.WorkerCrashOptions{}, &got)
}

func ExampleNewSideEffectLog() {
	log := temporaltest.NewSideEffectLog([]bool{true, false})
	_ = log.Apply("k", true)  // fails after recording effect
	_ = log.Apply("k", true)  // retry succeeds without duplicating effect
	fmt.Println(log.Count("k"), log.Attempts())
	// Output:
	// 1 2
}

func ExampleSideEffectLog_Apply() {
	log := temporaltest.NewSideEffectLog([]bool{true, false})
	fmt.Println(log.Apply("k", false) != nil, log.Apply("k", false) == nil, log.Count("k"))
	// Output:
	// true true 2
}

func ExampleSideEffectLog_Count() {
	log := temporaltest.NewSideEffectLog(nil)
	_ = log.Apply("order-1", true)
	fmt.Println(log.Count("order-1"))
	// Output:
	// 1
}

func ExampleSideEffectLog_Attempts() {
	log := temporaltest.NewSideEffectLog([]bool{true, false})
	_ = log.Apply("order-1", true)
	_ = log.Apply("order-1", true)
	fmt.Println(log.Attempts())
	// Output:
	// 2
}
