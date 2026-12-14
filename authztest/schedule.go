package authztest

import (
	"fmt"
	"strings"

	"github.com/tmc/fuzztape"
)

// OpKind identifies one action in a drawn [Schedule].
type OpKind int

const (
	OpWrite OpKind = iota
	OpDelete
	OpCheck
	OpListObjects
	OpListUsers
)

// String returns the lower-case name of k.
func (k OpKind) String() string {
	switch k {
	case OpWrite:
		return "write"
	case OpDelete:
		return "delete"
	case OpCheck:
		return "check"
	case OpListObjects:
		return "list_objects"
	case OpListUsers:
		return "list_users"
	default:
		return fmt.Sprintf("OpKind(%d)", int(k))
	}
}

// Op is one operation in a [Schedule].
type Op struct {
	Kind       OpKind
	Tuple      Tuple  // OpWrite, OpDelete
	Object     string // OpCheck, OpListUsers
	ObjectType string // OpListObjects
	Relation   string // OpCheck, OpListObjects, OpListUsers
	User       string // OpCheck, OpListObjects
	UserType   string // OpListUsers
}

// String formats op concisely for failure reports.
func (op Op) String() string {
	switch op.Kind {
	case OpWrite, OpDelete:
		return fmt.Sprintf("%s %s", op.Kind, op.Tuple)
	case OpCheck:
		return fmt.Sprintf("check(%s, %s, %s)", op.Object, op.Relation, op.User)
	case OpListObjects:
		return fmt.Sprintf("list_objects(%s, %s, %s)", op.ObjectType, op.Relation, op.User)
	case OpListUsers:
		return fmt.Sprintf("list_users(%s, %s, %s)", op.Object, op.Relation, op.UserType)
	default:
		return op.Kind.String()
	}
}

// Schedule is a sequence of authorization operations drawn up front from a
// fuzztape tape.
type Schedule struct {
	Ops []Op
}

// String renders s as a multi-line script.
func (s Schedule) String() string {
	if len(s.Ops) == 0 {
		return "(empty schedule)"
	}
	var b strings.Builder
	for i, op := range s.Ops {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d: %s", i, op)
	}
	return b.String()
}

// DrawSpec configures [Draw].
type DrawSpec struct {
	MaxOps     int      // defaults to 12 when <= 0
	Users      []string // concrete users, e.g. ["user:alice", "user:bob"]
	Objects    []string // concrete objects, e.g. ["doc:1", "doc:2", "folder:1"]
	Tuples     []Tuple  // candidate tuples eligible for OpWrite / OpDelete
	Relations  []string // candidate relations on target objects for Check/List
	ObjectType string   // object type for ListObjects (default "doc")
	UserType   string   // user type for ListUsers (default "user")
}

// Draw draws a [Schedule] up front from ft's tape according to spec.
func Draw(ft *fuzztape.T, spec DrawSpec) Schedule {
	maxOps := spec.MaxOps
	if maxOps <= 0 {
		maxOps = 12
	}
	objType := spec.ObjectType
	if objType == "" {
		objType = "doc"
	}
	userType := spec.UserType
	if userType == "" {
		userType = "user"
	}

	n := ft.IntN(maxOps + 1)
	ops := make([]Op, 0, n)
	var written []Tuple

	for range n {
		// Each op draws up to four IntN calls (at most 9 bytes each).
		// Stop before reading past the end of the tape so short inputs
		// produce shorter schedules instead of overrunning.
		if len(ft.Remaining()) < 36 {
			break
		}
		// Weight OpWrite slightly higher (2/6) so short schedules populate tuples before queries.
		var kind OpKind
		switch ft.IntN(6) {
		case 0, 1:
			kind = OpWrite
		case 2:
			kind = OpDelete
		case 3:
			kind = OpCheck
		case 4:
			kind = OpListObjects
		default:
			kind = OpListUsers
		}
		switch kind {
		case OpWrite:
			if len(spec.Tuples) == 0 {
				continue
			}
			t := spec.Tuples[ft.IntN(len(spec.Tuples))]
			ops = append(ops, Op{Kind: OpWrite, Tuple: t})
			written = append(written, t)
		case OpDelete:
			if len(written) == 0 {
				if len(spec.Tuples) == 0 {
					continue
				}
				t := spec.Tuples[ft.IntN(len(spec.Tuples))]
				ops = append(ops, Op{Kind: OpDelete, Tuple: t})
			} else {
				idx := ft.IntN(len(written))
				t := written[idx]
				ops = append(ops, Op{Kind: OpDelete, Tuple: t})
			}
		case OpCheck:
			if len(spec.Objects) == 0 || len(spec.Relations) == 0 || len(spec.Users) == 0 {
				continue
			}
			ops = append(ops, Op{
				Kind:     OpCheck,
				Object:   spec.Objects[ft.IntN(len(spec.Objects))],
				Relation: spec.Relations[ft.IntN(len(spec.Relations))],
				User:     spec.Users[ft.IntN(len(spec.Users))],
			})
		case OpListObjects:
			if len(spec.Relations) == 0 || len(spec.Users) == 0 {
				continue
			}
			ops = append(ops, Op{
				Kind:       OpListObjects,
				ObjectType: objType,
				Relation:   spec.Relations[ft.IntN(len(spec.Relations))],
				User:       spec.Users[ft.IntN(len(spec.Users))],
			})
		case OpListUsers:
			if len(spec.Objects) == 0 || len(spec.Relations) == 0 {
				continue
			}
			ops = append(ops, Op{
				Kind:     OpListUsers,
				Object:   spec.Objects[ft.IntN(len(spec.Objects))],
				Relation: spec.Relations[ft.IntN(len(spec.Relations))],
				UserType: userType,
			})
		}
	}
	return Schedule{Ops: ops}
}

// DrawSchema draws a valid [Schema] from ft's tape exercising direct
// relations, wildcards, usersets, computed usersets, tuple-to-userset, union,
// intersection, and (when allowExclusion is true) exclusion.
func DrawSchema(ft *fuzztape.T, allowExclusion bool) Schema {
	useWildcard := ft.Bool()
	useIntersection := ft.Bool()
	useExclusion := allowExclusion && ft.Bool()

	viewerRefs := []TypeRef{
		{Type: "user"},
		{Type: "group", Relation: "member"},
	}
	if useWildcard {
		viewerRefs = append(viewerRefs, TypeRef{Type: "user", Wildcard: true})
	}

	var viewerExpr Expr
	base := Union(
		Direct(viewerRefs...),
		Computed("editor"),
		TTU("parent", "viewer"),
	)
	switch {
	case useExclusion:
		viewerExpr = Exclusion(base, Computed("blocked"))
	case useIntersection:
		viewerExpr = Union(
			Intersection(Direct(viewerRefs...), Computed("approved")),
			Computed("editor"),
			TTU("parent", "viewer"),
		)
	default:
		viewerExpr = base
	}

	docRels := []Relation{
		{Name: "parent", Expr: Direct(TypeRef{Type: "folder"})},
		{Name: "owner", Expr: Direct(TypeRef{Type: "user"})},
		{Name: "editor", Expr: Union(Direct(TypeRef{Type: "user"}), Computed("owner"))},
		{Name: "approved", Expr: Direct(TypeRef{Type: "user"}, TypeRef{Type: "user", Wildcard: true})},
		{Name: "blocked", Expr: Direct(TypeRef{Type: "user"})},
		{Name: "viewer", Expr: viewerExpr},
	}

	return Schema{
		Types: []TypeDef{
			{Name: "user"},
			{
				Name: "group",
				Relations: []Relation{
					{Name: "member", Expr: Direct(TypeRef{Type: "user"}, TypeRef{Type: "group", Relation: "member"})},
				},
			},
			{
				Name: "folder",
				Relations: []Relation{
					{Name: "parent", Expr: Direct(TypeRef{Type: "folder"})},
					{Name: "viewer", Expr: Union(Direct(viewerRefs...), TTU("parent", "viewer"))},
				},
			},
			{
				Name:      "doc",
				Relations: docRels,
			},
		},
	}
}

// DefaultTuples returns a compact pool of valid tuples matching [DrawSchema],
// including direct grants, wildcards, group memberships, folder parents, and
// exclusion/approval flags.
func DefaultTuples(schema Schema) []Tuple {
	var tuples []Tuple
	// Put wildcard viewer tuples near the front when the schema allows user:*
	// so short schedules exercise wildcard resolution frequently.
	if rel, ok := schema.findRelation("doc", "viewer"); ok && strings.Contains(rel.Expr.String(), "user:*") {
		tuples = append(tuples,
			Tuple{Object: "doc:d1", Relation: "viewer", User: "user:*"},
			Tuple{Object: "folder:f1", Relation: "viewer", User: "user:*"},
		)
	}
	tuples = append(tuples,
		Tuple{Object: "group:g1", Relation: "member", User: "user:alice"},
		Tuple{Object: "group:g1", Relation: "member", User: "user:bob"},
		Tuple{Object: "group:g2", Relation: "member", User: "group:g1#member"},
		Tuple{Object: "folder:f1", Relation: "viewer", User: "user:alice"},
		Tuple{Object: "folder:f1", Relation: "viewer", User: "group:g1#member"},
		Tuple{Object: "folder:f2", Relation: "parent", User: "folder:f1"},
		Tuple{Object: "doc:d1", Relation: "parent", User: "folder:f1"},
		Tuple{Object: "doc:d2", Relation: "parent", User: "folder:f2"},
		Tuple{Object: "doc:d1", Relation: "owner", User: "user:alice"},
		Tuple{Object: "doc:d1", Relation: "editor", User: "user:bob"},
		Tuple{Object: "doc:d1", Relation: "viewer", User: "user:alice"},
		Tuple{Object: "doc:d1", Relation: "viewer", User: "user:bob"},
		Tuple{Object: "doc:d1", Relation: "viewer", User: "group:g2#member"},
		Tuple{Object: "doc:d1", Relation: "approved", User: "user:alice"},
		Tuple{Object: "doc:d1", Relation: "approved", User: "user:*"},
		Tuple{Object: "doc:d1", Relation: "blocked", User: "user:bob"},
		Tuple{Object: "doc:d2", Relation: "viewer", User: "user:bob"},
	)
	return tuples
}
