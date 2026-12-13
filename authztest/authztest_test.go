package authztest_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/tmc/fuzztape"
	"github.com/tmc/fuzztape-exp/authztest"
	"github.com/tmc/fuzztape/exp/prop"
)

func TestRefEngineOperators(t *testing.T) {
	ctx := context.Background()
	schema := authztest.Schema{
		Types: []authztest.TypeDef{
			{Name: "user"},
			{
				Name: "group",
				Relations: []authztest.Relation{
					{Name: "member", Expr: authztest.Direct(authztest.TypeRef{Type: "user"}, authztest.TypeRef{Type: "group", Relation: "member"})},
				},
			},
			{
				Name: "folder",
				Relations: []authztest.Relation{
					{Name: "viewer", Expr: authztest.Direct(authztest.TypeRef{Type: "user"}, authztest.TypeRef{Type: "user", Wildcard: true})},
				},
			},
			{
				Name: "doc",
				Relations: []authztest.Relation{
					{Name: "parent", Expr: authztest.Direct(authztest.TypeRef{Type: "folder"})},
					{Name: "owner", Expr: authztest.Direct(authztest.TypeRef{Type: "user"})},
					{Name: "blocked", Expr: authztest.Direct(authztest.TypeRef{Type: "user"})},
					{Name: "approved", Expr: authztest.Direct(authztest.TypeRef{Type: "user"})},
					{
						Name: "viewer",
						Expr: authztest.Exclusion(
							authztest.Union(
								authztest.Direct(authztest.TypeRef{Type: "user"}, authztest.TypeRef{Type: "group", Relation: "member"}),
								authztest.Computed("owner"),
								authztest.TTU("parent", "viewer"),
							),
							authztest.Computed("blocked"),
						),
					},
					{
						Name: "editor",
						Expr: authztest.Intersection(
							authztest.Computed("viewer"),
							authztest.Computed("approved"),
						),
					},
				},
			},
		},
	}

	eng := authztest.NewRefEngine()
	if err := eng.Load(ctx, schema); err != nil {
		t.Fatal(err)
	}
	for _, tup := range []authztest.Tuple{
		{Object: "group:g1", Relation: "member", User: "user:alice"},
		{Object: "group:g2", Relation: "member", User: "group:g1#member"},
		{Object: "doc:1", Relation: "viewer", User: "group:g2#member"},
		{Object: "folder:f1", Relation: "viewer", User: "user:*"},
		{Object: "doc:2", Relation: "parent", User: "folder:f1"},
		{Object: "doc:2", Relation: "blocked", User: "user:bob"},
		{Object: "doc:1", Relation: "approved", User: "user:alice"},
	} {
		_ = eng.Write(ctx, tup)
	}

	checks := []struct {
		obj, rel, user string
		want           bool
	}{
		{"doc:1", "viewer", "user:alice", true},  // nested userset
		{"doc:1", "editor", "user:alice", true},  // intersection
		{"doc:1", "viewer", "user:bob", false},   // not granted
		{"doc:2", "viewer", "user:alice", true},  // TTU -> wildcard
		{"doc:2", "viewer", "user:bob", false},   // exclusion beats wildcard
		{"doc:2", "editor", "user:alice", false}, // missing approved
	}
	for _, c := range checks {
		got, err := eng.Check(ctx, c.obj, c.rel, c.user)
		if err != nil {
			t.Fatalf("Check(%s,%s,%s): %v", c.obj, c.rel, c.user, err)
		}
		if got != c.want {
			t.Errorf("Check(%s,%s,%s) = %v, want %v", c.obj, c.rel, c.user, got, c.want)
		}
	}

	objs, err := eng.ListObjects(ctx, "doc", "viewer", "user:alice")
	if err != nil || !slices.Equal(objs, []string{"doc:1", "doc:2"}) {
		t.Fatalf("ListObjects = %v (err=%v), want [doc:1 doc:2]", objs, err)
	}
	users, err := eng.ListUsers(ctx, "doc:1", "viewer", "user")
	if err != nil || !slices.Equal(users, []string{"user:alice"}) {
		t.Fatalf("ListUsers = %v (err=%v), want [user:alice]", users, err)
	}
}

func TestRefEngineCyclesTerminate(t *testing.T) {
	ctx := context.Background()
	schema := authztest.Schema{
		Types: []authztest.TypeDef{
			{Name: "user"},
			{
				Name: "group",
				Relations: []authztest.Relation{
					{Name: "member", Expr: authztest.Direct(authztest.TypeRef{Type: "user"}, authztest.TypeRef{Type: "group", Relation: "member"})},
				},
			},
		},
	}
	eng := authztest.NewRefEngine()
	_ = eng.Load(ctx, schema)
	_ = eng.Write(ctx, authztest.Tuple{Object: "group:a", Relation: "member", User: "group:b#member"})
	_ = eng.Write(ctx, authztest.Tuple{Object: "group:b", Relation: "member", User: "group:a#member"})

	got, err := eng.Check(ctx, "group:a", "member", "user:alice")
	if err != nil || got {
		t.Fatalf("cycle Check = (%v, %v), want (false, nil)", got, err)
	}
}

func TestVerifySelfConsistencyProp(t *testing.T) {
	prop.Check(t, 50, func(ft *fuzztape.T) {
		schema := authztest.DrawSchema(ft, true)
		if !strings.Contains(schema.DSL(), "schema 1.1") {
			ft.Fatalf("invalid DSL:\n%s", schema.DSL())
		}
		sched := authztest.Draw(ft, authztest.DrawSpec{
			MaxOps:     6,
			Users:      []string{"user:alice", "user:bob"},
			Objects:    []string{"doc:d1", "doc:d2"},
			Tuples:     authztest.DefaultTuples(schema),
			Relations:  []string{"viewer", "editor"},
			ObjectType: "doc",
			UserType:   "user",
		})
		if err := authztest.Verify(context.Background(), authztest.NewRefEngine(), schema, sched); err != nil {
			ft.Fatalf("RefEngine failed self-Verify: %v\n%s", err, sched)
		}
	})
}
