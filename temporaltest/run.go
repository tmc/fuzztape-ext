package temporaltest

import (
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
)

// QueryResult records the result of one [KindQuery] event during [Run].
type QueryResult struct {
	At   time.Duration
	Name string
	Val  converter.EncodedValue
	Err  error
}

// UpdateResult records the outcome of one [KindUpdate] event during [Run].
type UpdateResult struct {
	At       time.Duration
	Name     string
	Accepted bool
	Val      any
	Err      error
}

// Options configures [Run].
type Options struct {
	Args        []any
	TestTimeout time.Duration // defaults to 10s
	// Activities maps activity names (matching Schedule.Activities keys) to
	// their Go function values so Run can register them and install typed mocks.
	Activities map[string]any
	// Setup runs after activities are registered and before ExecuteWorkflow.
	Setup func(*testsuite.TestWorkflowEnvironment)
}

// Outcome is the result of executing a workflow under a [Schedule].
type Outcome struct {
	Completed bool
	Err       error
	Duration  time.Duration // elapsed virtual time inside the test environment
	Calls     map[string]int
	Queries   []QueryResult
	Updates   []UpdateResult

	env *testsuite.TestWorkflowEnvironment
}

// Decode decodes the workflow's return value into dst.
func (o Outcome) Decode(dst any) error {
	if o.env == nil {
		return fmt.Errorf("temporaltest: no workflow environment")
	}
	return o.env.GetWorkflowResult(dst)
}

// Run executes wf once in an in-process [testsuite.TestWorkflowEnvironment]
// using virtual time, injecting all events and pre-drawn activity outcomes
// from sched. No tape draws occur during Run.
func Run(wf any, sched Schedule, opts Options) Outcome {
	var s testsuite.WorkflowTestSuite
	s.SetLogger(noopLogger{})
	env := s.NewTestWorkflowEnvironment()
	timeout := opts.TestTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	env.SetTestTimeout(timeout)

	var (
		mu      sync.Mutex
		calls   = make(map[string]int, len(opts.Activities))
		queries []QueryResult
		updates []UpdateResult
	)

	// Register all activities before installing any OnActivity mocks (the SDK
	// forbids RegisterActivity calls after OnActivity).
	for name, fn := range opts.Activities {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	for name, fn := range opts.Activities {
		installActivityMock(env, name, fn, sched.Activities[name], &mu, calls)
	}

	if opts.Setup != nil {
		opts.Setup(env)
	}

	// Schedule all external events as delayed callbacks at their virtual times.
	for _, ev := range sched.Events {
		ev := ev
		env.RegisterDelayedCallback(func() {
			switch ev.Kind {
			case KindSignal:
				env.SignalWorkflow(ev.Name, ev.Arg)
			case KindCancel:
				env.CancelWorkflow()
			case KindQuery:
				var (
					val converter.EncodedValue
					err error
				)
				if ev.Arg != nil {
					val, err = env.QueryWorkflow(ev.Name, ev.Arg)
				} else {
					val, err = env.QueryWorkflow(ev.Name)
				}
				mu.Lock()
				queries = append(queries, QueryResult{At: ev.At, Name: ev.Name, Val: val, Err: err})
				mu.Unlock()
			case KindUpdate:
				var rec UpdateResult
				rec.At = ev.At
				rec.Name = ev.Name
				cb := &testsuite.TestUpdateCallback{
					OnAccept: func() { rec.Accepted = true },
					OnReject: func(err error) { rec.Err = err },
					OnComplete: func(val any, err error) {
						rec.Val = val
						rec.Err = err
						mu.Lock()
						updates = append(updates, rec)
						mu.Unlock()
					},
				}
				if ev.Arg != nil {
					env.UpdateWorkflow(ev.Name, "", cb, ev.Arg)
				} else {
					env.UpdateWorkflow(ev.Name, "", cb)
				}
			}
		}, ev.At)
	}

	start := env.Now()
	env.ExecuteWorkflow(wf, opts.Args...)

	return Outcome{
		Completed: env.IsWorkflowCompleted(),
		Err:       env.GetWorkflowError(),
		Duration:  env.Now().Sub(start),
		Calls:     calls,
		Queries:   queries,
		Updates:   updates,
		env:       env,
	}
}

func installActivityMock(
	env *testsuite.TestWorkflowEnvironment,
	name string,
	fn any,
	outcomes []ActivityOutcome,
	mu *sync.Mutex,
	calls map[string]int,
) {
	ft := reflect.TypeOf(fn)
	if ft == nil || ft.Kind() != reflect.Func {
		panic(fmt.Sprintf("temporaltest: activity %q must be a func, got %T", name, fn))
	}
	anyArgs := make([]any, ft.NumIn())
	for i := range anyArgs {
		anyArgs[i] = mock.Anything
	}
	recordCall := func(mock.Arguments) {
		mu.Lock()
		calls[name]++
		mu.Unlock()
	}

	for _, o := range outcomes {
		c := env.OnActivity(name, anyArgs...).Return(returnValues(ft, o)...).Run(recordCall).Once()
		if o.Delay > 0 {
			c.After(o.Delay)
		}
	}
	// Fallback for any calls beyond the pre-drawn slice: succeed with zero value.
	env.OnActivity(name, anyArgs...).Return(returnValues(ft, ActivityOutcome{})...).Run(recordCall).Maybe()
}

func returnValues(ft reflect.Type, o ActivityOutcome) []any {
	n := ft.NumOut()
	vals := make([]any, n)
	if n == 0 {
		return vals
	}
	// Last return value in Temporal activities is error (when present).
	lastIsErr := ft.Out(n - 1).Implements(errorType)
	if lastIsErr {
		vals[n-1] = o.Err
	}
	for i := 0; i < n; i++ {
		if i == n-1 && lastIsErr {
			continue
		}
		if i == 0 && o.Result != nil {
			vals[i] = o.Result
		} else {
			vals[i] = reflect.Zero(ft.Out(i)).Interface()
		}
	}
	return vals
}

var errorType = reflect.TypeOf((*error)(nil)).Elem()

type noopLogger struct{}

func (noopLogger) Debug(string, ...any) {}
func (noopLogger) Info(string, ...any)  {}
func (noopLogger) Warn(string, ...any)  {}
func (noopLogger) Error(string, ...any) {}
