package authztest

import (
	"context"
	"fmt"
	"sort"
)

const defaultMaxDepth = 25

// RefEngine is a naive, in-memory reference evaluator for the [Schema] subset,
// written for clarity rather than speed. It implements [Engine].
type RefEngine struct {
	schema   Schema
	tuples   map[Tuple]struct{}
	maxDepth int
}

// NewRefEngine returns an empty [RefEngine] with the default resolution depth limit.
func NewRefEngine() *RefEngine {
	return &RefEngine{
		tuples:   make(map[Tuple]struct{}),
		maxDepth: defaultMaxDepth,
	}
}

// Load replaces the active schema and clears all stored tuples.
func (r *RefEngine) Load(_ context.Context, schema Schema) error {
	r.schema = schema
	r.tuples = make(map[Tuple]struct{})
	return nil
}

// Write inserts t into the in-memory tuple set (idempotent).
func (r *RefEngine) Write(_ context.Context, t Tuple) error {
	r.tuples[t] = struct{}{}
	return nil
}

// Delete removes t from the in-memory tuple set (no-op if absent).
func (r *RefEngine) Delete(_ context.Context, t Tuple) error {
	delete(r.tuples, t)
	return nil
}

// Check evaluates whether user has relation on object.
func (r *RefEngine) Check(ctx context.Context, object, relation, user string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	visited := make(map[visitKey]bool)
	return r.check(ctx, object, relation, user, 0, visited)
}

type visitKey struct {
	object, relation, user string
}

func (r *RefEngine) check(ctx context.Context, object, relation, user string, depth int, visited map[visitKey]bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if depth > r.maxDepth {
		return false, ErrResolutionTooComplex
	}
	key := visitKey{object, relation, user}
	if visited[key] {
		return false, nil
	}
	visited[key] = true
	defer delete(visited, key)

	objType, _ := splitRef(object)
	rel, ok := r.schema.findRelation(objType, relation)
	if !ok {
		return false, fmt.Errorf("authztest: unknown relation %s#%s", objType, relation)
	}
	return r.evalExpr(ctx, object, relation, user, rel.Expr, depth, visited)
}

func (r *RefEngine) evalExpr(ctx context.Context, object, relation, user string, e Expr, depth int, visited map[visitKey]bool) (bool, error) {
	switch e.Kind {
	case ExprDirect:
		return r.evalDirect(ctx, object, relation, user, e.Direct, depth, visited)
	case ExprComputed:
		return r.check(ctx, object, e.Computed, user, depth+1, visited)
	case ExprTTU:
		return r.evalTTU(ctx, object, e.Tupleset, e.Computed, user, depth, visited)
	case ExprUnion:
		var firstErr error
		for _, child := range e.Children {
			ok, err := r.evalExpr(ctx, object, relation, user, child, depth, visited)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if ok {
				return true, nil
			}
		}
		return false, firstErr
	case ExprIntersection:
		for _, child := range e.Children {
			ok, err := r.evalExpr(ctx, object, relation, user, child, depth, visited)
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
		}
		return len(e.Children) > 0, nil
	case ExprExclusion:
		baseOK, err := r.evalExpr(ctx, object, relation, user, *e.Base, depth, visited)
		if err != nil || !baseOK {
			return false, err
		}
		subOK, err := r.evalExpr(ctx, object, relation, user, *e.Subtract, depth, visited)
		if err != nil {
			return false, err
		}
		return !subOK, nil
	default:
		return false, fmt.Errorf("authztest: unknown expr kind %d", e.Kind)
	}
}

func (r *RefEngine) evalDirect(ctx context.Context, object, relation, user string, refs []TypeRef, depth int, visited map[visitKey]bool) (bool, error) {
	userType, userID := splitRef(user)
	isWildcardQuery := userID == "*"
	_, _, isUsersetQuery := splitUserset(user)

	// 1. Direct tuple match (if allowed by refs).
	if _, exists := r.tuples[Tuple{Object: object, Relation: relation, User: user}]; exists {
		for _, ref := range refs {
			if isWildcardQuery && ref.Wildcard && ref.Type == userType {
				return true, nil
			}
			if !isWildcardQuery && !isUsersetQuery && !ref.Wildcard && ref.Relation == "" && ref.Type == userType {
				return true, nil
			}
			if isUsersetQuery {
				obj, rel, _ := splitUserset(user)
				ot, _ := splitRef(obj)
				if ref.Type == ot && ref.Relation == rel {
					return true, nil
				}
			}
		}
	}

	// 2. Wildcard tuple match (type:*) for concrete users of matching type.
	if !isWildcardQuery && !isUsersetQuery {
		wc := userType + ":*"
		if _, exists := r.tuples[Tuple{Object: object, Relation: relation, User: wc}]; exists {
			for _, ref := range refs {
				if ref.Wildcard && ref.Type == userType {
					return true, nil
				}
			}
		}
	}

	// 3. Userset indirection (object, relation, group:id#member).
	var firstErr error
	for t := range r.tuples {
		if t.Object != object || t.Relation != relation {
			continue
		}
		usObj, usRel, isUS := splitUserset(t.User)
		if !isUS {
			continue
		}
		usType, _ := splitRef(usObj)
		allowed := false
		for _, ref := range refs {
			if ref.Type == usType && ref.Relation == usRel {
				allowed = true
				break
			}
		}
		if !allowed {
			continue
		}
		ok, err := r.check(ctx, usObj, usRel, user, depth+1, visited)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ok {
			return true, nil
		}
	}
	return false, firstErr
}

func (r *RefEngine) evalTTU(ctx context.Context, object, tupleset, computed, user string, depth int, visited map[visitKey]bool) (bool, error) {
	var firstErr error
	for t := range r.tuples {
		if t.Object != object || t.Relation != tupleset {
			continue
		}
		// TTU follows only concrete object references (not wildcards or usersets).
		if _, _, isUS := splitUserset(t.User); isUS {
			continue
		}
		if _, id := splitRef(t.User); id == "*" {
			continue
		}
		ok, err := r.check(ctx, t.User, computed, user, depth+1, visited)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ok {
			return true, nil
		}
	}
	return false, firstErr
}

// ListObjects returns all known objects of objectType in the tuple store for
// which Check(object, relation, user) is true, sorted lexicographically.
func (r *RefEngine) ListObjects(ctx context.Context, objectType, relation, user string) ([]string, error) {
	cands := make(map[string]struct{})
	for t := range r.tuples {
		if typ, _ := splitRef(t.Object); typ == objectType {
			cands[t.Object] = struct{}{}
		}
		if _, _, isUS := splitUserset(t.User); !isUS {
			if typ, id := splitRef(t.User); typ == objectType && id != "*" {
				cands[t.User] = struct{}{}
			}
		}
	}
	var out []string
	for obj := range cands {
		ok, err := r.Check(ctx, obj, relation, user)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, obj)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListUsers returns all known concrete users of userType in the tuple store
// for which Check(object, relation, user) is true, sorted lexicographically.
func (r *RefEngine) ListUsers(ctx context.Context, object, relation, userType string) ([]string, error) {
	cands := make(map[string]struct{})
	for t := range r.tuples {
		if _, _, isUS := splitUserset(t.User); !isUS {
			if typ, id := splitRef(t.User); typ == userType && id != "*" {
				cands[t.User] = struct{}{}
			}
		}
	}
	var out []string
	for u := range cands {
		ok, err := r.Check(ctx, object, relation, u)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return out, nil
}
