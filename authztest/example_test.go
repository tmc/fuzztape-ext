package authztest_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-ext/authztest"
)

func Example() {
	ctx := context.Background()
	schema := authztest.Schema{
		Types: []authztest.TypeDef{
			{Name: "user"},
			{
				Name: "doc",
				Relations: []authztest.Relation{
					{Name: "viewer", Expr: authztest.Direct(authztest.TypeRef{Type: "user"})},
				},
			},
		},
	}
	eng := authztest.NewRefEngine()
	_ = eng.Load(ctx, schema)
	_ = eng.Write(ctx, authztest.Tuple{Object: "doc:1", Relation: "viewer", User: "user:alice"})
	ok, _ := eng.Check(ctx, "doc:1", "viewer", "user:alice")
	fmt.Println(ok)
	// Output:
	// true
}

func ExampleTypeRef_String() {
	fmt.Println(authztest.TypeRef{Type: "user"})
	fmt.Println(authztest.TypeRef{Type: "user", Wildcard: true})
	fmt.Println(authztest.TypeRef{Type: "group", Relation: "member"})
	// Output:
	// user
	// user:*
	// group#member
}

func ExampleDirect() {
	fmt.Println(authztest.Direct(authztest.TypeRef{Type: "user"}, authztest.TypeRef{Type: "user", Wildcard: true}))
	// Output:
	// [user, user:*]
}

func ExampleComputed() {
	fmt.Println(authztest.Computed("owner"))
	// Output:
	// owner
}

func ExampleTTU() {
	fmt.Println(authztest.TTU("parent", "viewer"))
	// Output:
	// viewer from parent
}

func ExampleUnion() {
	fmt.Println(authztest.Union(authztest.Direct(authztest.TypeRef{Type: "user"}), authztest.Computed("owner")))
	// Output:
	// [user] or owner
}

func ExampleIntersection() {
	fmt.Println(authztest.Intersection(authztest.Computed("viewer"), authztest.Computed("approved")))
	// Output:
	// viewer and approved
}

func ExampleExclusion() {
	fmt.Println(authztest.Exclusion(authztest.Computed("viewer"), authztest.Computed("blocked")))
	// Output:
	// (viewer) but not (blocked)
}

func ExampleSchema_DSL() {
	s := authztest.Schema{
		Types: []authztest.TypeDef{
			{Name: "user"},
			{Name: "doc", Relations: []authztest.Relation{{Name: "viewer", Expr: authztest.Direct(authztest.TypeRef{Type: "user"})}}},
		},
	}
	fmt.Print(s.DSL())
	// Output:
	// model
	//   schema 1.1
	// type user
	// type doc
	//   relations
	//     define viewer: [user]
}

func ExampleSchema_HasExclusion() {
	s := authztest.Schema{
		Types: []authztest.TypeDef{
			{Name: "doc", Relations: []authztest.Relation{{Name: "viewer", Expr: authztest.Exclusion(authztest.Computed("base"), authztest.Computed("blocked"))}}},
		},
	}
	fmt.Println(s.HasExclusion())
	// Output:
	// true
}

func ExampleTuple_String() {
	fmt.Println(authztest.Tuple{Object: "doc:1", Relation: "viewer", User: "user:alice"})
	// Output:
	// (doc:1, viewer, user:alice)
}

func ExampleOpKind_String() {
	fmt.Println(authztest.OpWrite, authztest.OpDelete, authztest.OpCheck, authztest.OpListObjects, authztest.OpListUsers)
	// Output:
	// write delete check list_objects list_users
}

func ExampleOp_String() {
	fmt.Println(authztest.Op{Kind: authztest.OpCheck, Object: "doc:1", Relation: "viewer", User: "user:alice"})
	// Output:
	// check(doc:1, viewer, user:alice)
}

func ExampleSchedule_String() {
	s := authztest.Schedule{Ops: []authztest.Op{{Kind: authztest.OpCheck, Object: "doc:1", Relation: "viewer", User: "user:alice"}}}
	fmt.Println(s)
	// Output:
	// 0: check(doc:1, viewer, user:alice)
}

func ExampleDraw() {
	ft := fuzztape.NewT(new(testing.T), []byte{0})
	sched := authztest.Draw(ft, authztest.DrawSpec{MaxOps: 4})
	fmt.Println(len(sched.Ops))
	// Output:
	// 0
}

func ExampleDrawSchema() {
	ft := fuzztape.NewT(new(testing.T), []byte{0, 0, 0})
	s := authztest.DrawSchema(ft, true)
	fmt.Println(len(s.Types), s.HasExclusion())
	// Output:
	// 4 false
}

func ExampleDefaultTuples() {
	ft := fuzztape.NewT(new(testing.T), []byte{0, 0, 0})
	s := authztest.DrawSchema(ft, false)
	fmt.Println(len(authztest.DefaultTuples(s)) > 0)
	// Output:
	// true
}

func ExampleNewRefEngine() {
	eng := authztest.NewRefEngine()
	fmt.Println(eng != nil)
	// Output:
	// true
}

func ExampleVerify() {
	ctx := context.Background()
	s := authztest.Schema{
		Types: []authztest.TypeDef{
			{Name: "user"},
			{Name: "doc", Relations: []authztest.Relation{{Name: "viewer", Expr: authztest.Direct(authztest.TypeRef{Type: "user"})}}},
		},
	}
	sched := authztest.Schedule{
		Ops: []authztest.Op{
			{Kind: authztest.OpWrite, Tuple: authztest.Tuple{Object: "doc:1", Relation: "viewer", User: "user:alice"}},
			{Kind: authztest.OpCheck, Object: "doc:1", Relation: "viewer", User: "user:alice"},
		},
	}
	fmt.Println(authztest.Verify(ctx, authztest.NewRefEngine(), s, sched))
	// Output:
	// <nil>
}
