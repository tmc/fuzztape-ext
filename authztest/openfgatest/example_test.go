package openfgatest_test

import (
	"context"
	"fmt"

	"github.com/tmc/fuzztape-exp/authztest"
	"github.com/tmc/fuzztape-exp/authztest/openfgatest"
)

func Example() {
	ctx := context.Background()
	eng := openfgatest.New()
	defer func() { _ = eng.Close() }()

	_ = eng.LoadDSL(ctx, `
model
  schema 1.1
type user
type doc
  relations
    define viewer: [user, user:*]
`)
	_ = eng.Write(ctx, authztest.Tuple{Object: "doc:1", Relation: "viewer", User: "user:*"})
	ok, _ := eng.Check(ctx, "doc:1", "viewer", "user:alice")
	objs, _ := eng.ListObjects(ctx, "doc", "viewer", "user:alice")
	fmt.Println(ok, objs)
	// Output:
	// true [doc:1]
}

func ExampleNew() {
	eng := openfgatest.New()
	defer func() { _ = eng.Close() }()
	fmt.Println(eng != nil)
	// Output:
	// true
}

func ExampleEngine_LoadDSL() {
	ctx := context.Background()
	eng := openfgatest.New()
	defer func() { _ = eng.Close() }()
	err := eng.LoadDSL(ctx, "model\n  schema 1.1\ntype user\ntype doc\n  relations\n    define viewer: [user]\n")
	fmt.Println(err)
	// Output:
	// <nil>
}

func ExampleEngine_Check() {
	ctx := context.Background()
	eng := openfgatest.New()
	defer func() { _ = eng.Close() }()
	_ = eng.LoadDSL(ctx, "model\n  schema 1.1\ntype user\ntype doc\n  relations\n    define viewer: [user]\n")
	_ = eng.Write(ctx, authztest.Tuple{Object: "doc:1", Relation: "viewer", User: "user:alice"})
	ok, _ := eng.Check(ctx, "doc:1", "viewer", "user:alice")
	fmt.Println(ok)
	// Output:
	// true
}

func ExampleEngine_ListObjects() {
	ctx := context.Background()
	eng := openfgatest.New()
	defer func() { _ = eng.Close() }()
	_ = eng.LoadDSL(ctx, "model\n  schema 1.1\ntype user\ntype doc\n  relations\n    define viewer: [user]\n")
	_ = eng.Write(ctx, authztest.Tuple{Object: "doc:1", Relation: "viewer", User: "user:alice"})
	objs, _ := eng.ListObjects(ctx, "doc", "viewer", "user:alice")
	fmt.Println(objs)
	// Output:
	// [doc:1]
}

func ExampleEngine_ListUsers() {
	ctx := context.Background()
	eng := openfgatest.New()
	defer func() { _ = eng.Close() }()
	_ = eng.LoadDSL(ctx, "model\n  schema 1.1\ntype user\ntype doc\n  relations\n    define viewer: [user]\n")
	_ = eng.Write(ctx, authztest.Tuple{Object: "doc:1", Relation: "viewer", User: "user:alice"})
	users, _ := eng.ListUsers(ctx, "doc:1", "viewer", "user")
	fmt.Println(users)
	// Output:
	// [user:alice]
}
