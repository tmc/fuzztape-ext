package authztest

import (
	"fmt"
	"strings"
)

// TypeRef identifies an allowed subject type in a direct relation:
//   - Type="user" -> user:alice
//   - Type="user", Wildcard=true -> user:*
//   - Type="group", Relation="member" -> group:eng#member
type TypeRef struct {
	Type     string
	Wildcard bool
	Relation string
}

// String formats r in OpenFGA DSL syntax.
func (r TypeRef) String() string {
	if r.Wildcard {
		return r.Type + ":*"
	}
	if r.Relation != "" {
		return r.Type + "#" + r.Relation
	}
	return r.Type
}

// ExprKind identifies a relation rewrite expression.
type ExprKind int

const (
	ExprDirect ExprKind = iota
	ExprComputed
	ExprTTU
	ExprUnion
	ExprIntersection
	ExprExclusion
)

// Expr is a relation definition expression in the [Schema] subset.
type Expr struct {
	Kind     ExprKind
	Direct   []TypeRef // ExprDirect
	Computed string    // ExprComputed or ExprTTU computed relation
	Tupleset string    // ExprTTU tupleset relation
	Children []Expr    // ExprUnion, ExprIntersection
	Base     *Expr     // ExprExclusion
	Subtract *Expr     // ExprExclusion
}

// Direct returns a direct-assignment expression allowing refs.
func Direct(refs ...TypeRef) Expr { return Expr{Kind: ExprDirect, Direct: refs} }

// Computed returns a computed-userset expression referencing rel.
func Computed(rel string) Expr { return Expr{Kind: ExprComputed, Computed: rel} }

// TTU returns a tuple-to-userset expression ("computed from tupleset").
func TTU(tupleset, computed string) Expr {
	return Expr{Kind: ExprTTU, Tupleset: tupleset, Computed: computed}
}

// Union returns a union ("or") of exprs.
func Union(exprs ...Expr) Expr { return Expr{Kind: ExprUnion, Children: exprs} }

// Intersection returns an intersection ("and") of exprs.
func Intersection(exprs ...Expr) Expr { return Expr{Kind: ExprIntersection, Children: exprs} }

// Exclusion returns an exclusion ("base but not subtract").
func Exclusion(base, subtract Expr) Expr {
	return Expr{Kind: ExprExclusion, Base: &base, Subtract: &subtract}
}

// String renders e in OpenFGA 1.1 DSL syntax.
func (e Expr) String() string {
	switch e.Kind {
	case ExprDirect:
		parts := make([]string, len(e.Direct))
		for i, r := range e.Direct {
			parts[i] = r.String()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case ExprComputed:
		return e.Computed
	case ExprTTU:
		return e.Computed + " from " + e.Tupleset
	case ExprUnion:
		return joinExprs(e.Children, " or ")
	case ExprIntersection:
		return joinExprs(e.Children, " and ")
	case ExprExclusion:
		return fmt.Sprintf("(%s) but not (%s)", e.Base.String(), e.Subtract.String())
	default:
		return ""
	}
}

func joinExprs(es []Expr, sep string) string {
	parts := make([]string, len(es))
	for i, c := range es {
		s := c.String()
		if c.Kind == ExprUnion || c.Kind == ExprIntersection || c.Kind == ExprExclusion {
			s = "(" + s + ")"
		}
		parts[i] = s
	}
	return strings.Join(parts, sep)
}

func (e Expr) hasExclusion() bool {
	switch e.Kind {
	case ExprExclusion:
		return true
	case ExprUnion, ExprIntersection:
		for _, c := range e.Children {
			if c.hasExclusion() {
				return true
			}
		}
	}
	return false
}

// Relation is one named relation on a [TypeDef].
type Relation struct {
	Name string
	Expr Expr
}

// TypeDef defines one object type and its relations in a [Schema].
type TypeDef struct {
	Name      string
	Relations []Relation
}

// Schema is an authorization model in the engine-agnostic subset.
type Schema struct {
	Types []TypeDef
}

// HasExclusion reports whether any relation in s uses [ExprExclusion].
func (s Schema) HasExclusion() bool {
	for _, td := range s.Types {
		for _, rel := range td.Relations {
			if rel.Expr.hasExclusion() {
				return true
			}
		}
	}
	return false
}

// DSL renders s as an OpenFGA schema 1.1 DSL document.
func (s Schema) DSL() string {
	var b strings.Builder
	b.WriteString("model\n  schema 1.1\n")
	for _, td := range s.Types {
		fmt.Fprintf(&b, "type %s\n", td.Name)
		if len(td.Relations) > 0 {
			b.WriteString("  relations\n")
			for _, rel := range td.Relations {
				fmt.Fprintf(&b, "    define %s: %s\n", rel.Name, rel.Expr.String())
			}
		}
	}
	return b.String()
}

func (s Schema) findRelation(typeName, relName string) (Relation, bool) {
	for _, td := range s.Types {
		if td.Name != typeName {
			continue
		}
		for _, rel := range td.Relations {
			if rel.Name == relName {
				return rel, true
			}
		}
	}
	return Relation{}, false
}

// Tuple is one relationship tuple (object, relation, user).
type Tuple struct {
	Object   string
	Relation string
	User     string
}

// String formats t concisely.
func (t Tuple) String() string {
	return fmt.Sprintf("(%s, %s, %s)", t.Object, t.Relation, t.User)
}

func splitRef(s string) (typ, id string) {
	typ, id, _ = strings.Cut(s, ":")
	return typ, id
}

func splitUserset(s string) (obj, rel string, ok bool) {
	return strings.Cut(s, "#")
}
