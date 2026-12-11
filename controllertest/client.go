package controllertest

import (
	"context"
	"errors"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// Clock is a deterministic fake clock for controllers using RequeueAfter or
// timestamps. The zero value starts at Unix epoch 2026-01-01T00:00:00Z.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// NewClock returns a fake clock starting at start (or 2026-01-01 UTC if zero).
func NewClock(start time.Time) *Clock {
	if start.IsZero() {
		start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return &Clock{now: start}
}

// Now returns the current fake time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now.IsZero() {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return c.now
}

// Advance moves the fake clock forward by d.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now.IsZero() {
		c.now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	c.now = c.now.Add(d)
}

type faultQueue struct {
	mu       sync.Mutex
	enabled  bool
	queue    []Fault
	injected int
	writes   int
}

func (q *faultQueue) recordWrite() {
	q.mu.Lock()
	q.writes++
	q.mu.Unlock()
}

func (q *faultQueue) resetWrites() int {
	q.mu.Lock()
	n := q.writes
	q.writes = 0
	q.mu.Unlock()
	return n
}

func (q *faultQueue) pop(op FaultOp, name string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.enabled || len(q.queue) == 0 {
		return nil
	}
	for i, f := range q.queue {
		if f.Op == op {
			q.queue = append(q.queue[:i], q.queue[i+1:]...)
			q.injected++
			return faultError(f.Kind, name)
		}
	}
	return nil
}

func faultError(k FaultKind, name string) error {
	gr := schema.GroupResource{Group: "controllertest.fuzztape.io", Resource: "objects"}
	switch k {
	case FaultConflict:
		return apierrors.NewConflict(gr, name, errors.New("injected optimistic locking conflict"))
	case FaultAlreadyExists:
		return apierrors.NewAlreadyExists(gr, name)
	case FaultNotFound:
		return apierrors.NewNotFound(gr, name)
	case FaultTransient:
		return apierrors.NewInternalError(errors.New("injected transient apiserver error"))
	default:
		return nil
	}
}

func buildFakeClient(scheme *runtime.Scheme, statusObjs, initObjs []client.Object, fq *faultQueue) client.WithWatch {
	b := fake.NewClientBuilder().WithScheme(scheme)
	if len(statusObjs) > 0 {
		b = b.WithStatusSubresource(statusObjs...)
	}
	if len(initObjs) > 0 {
		b = b.WithObjects(initObjs...)
	}
	if fq != nil {
		b = b.WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if err := fq.pop(OpGet, key.Name); err != nil {
					return err
				}
				return c.Get(ctx, key, obj, opts...)
			},
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if err := fq.pop(OpList, ""); err != nil {
					return err
				}
				return c.List(ctx, list, opts...)
			},
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				fq.recordWrite()
				if err := fq.pop(OpCreate, obj.GetName()); err != nil {
					return err
				}
				return c.Create(ctx, obj, opts...)
			},
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				fq.recordWrite()
				if err := fq.pop(OpUpdate, obj.GetName()); err != nil {
					return err
				}
				return c.Update(ctx, obj, opts...)
			},
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				fq.recordWrite()
				if err := fq.pop(OpUpdate, obj.GetName()); err != nil {
					return err
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				fq.recordWrite()
				if err := fq.pop(OpDelete, obj.GetName()); err != nil {
					return err
				}
				return c.Delete(ctx, obj, opts...)
			},
			SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				fq.recordWrite()
				if subResourceName == "status" {
					if err := fq.pop(OpStatusUpdate, obj.GetName()); err != nil {
						return err
					}
				}
				return c.SubResource(subResourceName).Update(ctx, obj, opts...)
			},
			SubResourcePatch: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				fq.recordWrite()
				if subResourceName == "status" {
					if err := fq.pop(OpStatusUpdate, obj.GetName()); err != nil {
						return err
					}
				}
				return c.SubResource(subResourceName).Patch(ctx, obj, patch, opts...)
			},
		})
	}
	return b.Build()
}

// staleClient serves reads (Get, List) from snapshot when stale is true and
// from live otherwise. All writes always target live, matching how a
// controller-runtime client reads from an informer cache while writing to
// the apiserver.
type staleClient struct {
	live     client.WithWatch
	snapshot client.Client
	stale    bool
	scheme   *runtime.Scheme
	lists    []func() client.ObjectList
	status   []client.Object
}

func (s *staleClient) syncSnapshot(ctx context.Context) error {
	if len(s.lists) == 0 {
		s.snapshot = s.live
		return nil
	}
	var objs []client.Object
	for _, newList := range s.lists {
		lst := newList()
		if err := s.live.List(ctx, lst); err != nil {
			return err
		}
		if err := meta.EachListItem(lst, func(o runtime.Object) error {
			co, ok := o.(client.Object)
			if ok {
				objs = append(objs, co.DeepCopyObject().(client.Object))
			}
			return nil
		}); err != nil {
			return err
		}
	}
	s.snapshot = buildFakeClient(s.scheme, s.status, objs, nil)
	return nil
}

func (s *staleClient) reader() client.Reader {
	if s.stale && s.snapshot != nil {
		return s.snapshot
	}
	return s.live
}

func (s *staleClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return s.reader().Get(ctx, key, obj, opts...)
}

func (s *staleClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return s.reader().List(ctx, list, opts...)
}

func (s *staleClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	return s.live.Create(ctx, obj, opts...)
}

func (s *staleClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	return s.live.Delete(ctx, obj, opts...)
}

func (s *staleClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	return s.live.Update(ctx, obj, opts...)
}

func (s *staleClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	return s.live.Patch(ctx, obj, patch, opts...)
}

func (s *staleClient) DeleteAllOf(ctx context.Context, obj client.Object, opts ...client.DeleteAllOfOption) error {
	return s.live.DeleteAllOf(ctx, obj, opts...)
}

func (s *staleClient) Apply(ctx context.Context, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
	return s.live.Apply(ctx, obj, opts...)
}

func (s *staleClient) Status() client.SubResourceWriter {
	return s.live.Status()
}

func (s *staleClient) SubResource(subResource string) client.SubResourceClient {
	return s.live.SubResource(subResource)
}

func (s *staleClient) Scheme() *runtime.Scheme {
	return s.live.Scheme()
}

func (s *staleClient) RESTMapper() meta.RESTMapper {
	return s.live.RESTMapper()
}

func (s *staleClient) GroupVersionKindFor(obj runtime.Object) (schema.GroupVersionKind, error) {
	return s.live.GroupVersionKindFor(obj)
}

func (s *staleClient) IsObjectNamespaced(obj runtime.Object) (bool, error) {
	return s.live.IsObjectNamespaced(obj)
}
