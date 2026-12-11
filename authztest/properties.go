package authztest

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// Verify executes sched against both eng and a fresh [RefEngine] on schema,
// checking all generic authorization properties:
//  1. Reference agreement on every Check.
//  2. Consistency between Check, ListObjects, and ListUsers.
//  3. Monotonicity (for schemas without exclusion): Write never flips true to
//     false, and Delete never flips false to true.
//  4. Termination: cycles/deep nesting return an answer or
//     [ErrResolutionTooComplex] within ctx's deadline.
//  5. Freshness: immediately after Delete, Check reflects the deletion.
func Verify(ctx context.Context, eng Engine, schema Schema, sched Schedule) error {
	ref := NewRefEngine()
	if err := ref.Load(ctx, schema); err != nil {
		return fmt.Errorf("ref load: %w", err)
	}
	if err := eng.Load(ctx, schema); err != nil {
		return fmt.Errorf("engine load: %w", err)
	}

	monotone := !schema.HasExclusion()
	// Track known concrete probe triples for monotonicity checks.
	probes := collectProbes(sched)

	for i, op := range sched.Ops {
		switch op.Kind {
		case OpWrite:
			var before map[visitKey]bool
			if monotone && len(probes) > 0 {
				before = snapshotChecks(ctx, eng, probes)
			}
			if err := ref.Write(ctx, op.Tuple); err != nil {
				return fmt.Errorf("step %d (%s): ref write: %w", i, op, err)
			}
			if err := eng.Write(ctx, op.Tuple); err != nil {
				return fmt.Errorf("step %d (%s): engine write: %w", i, op, err)
			}
			if monotone && before != nil {
				for p, was := range before {
					if !was {
						continue
					}
					now, err := eng.Check(ctx, p.object, p.relation, p.user)
					if err != nil {
						if errors.Is(err, ErrResolutionTooComplex) {
							continue
						}
						return fmt.Errorf("step %d (%s): monotonicity check %v: %w", i, op, p, err)
					}
					if !now {
						return fmt.Errorf("step %d (%s): monotonicity violated: write flipped Check(%s, %s, %s) from true to false", i, op, p.object, p.relation, p.user)
					}
				}
			}

		case OpDelete:
			var before map[visitKey]bool
			if monotone && len(probes) > 0 {
				before = snapshotChecks(ctx, eng, probes)
			}
			if err := ref.Delete(ctx, op.Tuple); err != nil {
				return fmt.Errorf("step %d (%s): ref delete: %w", i, op, err)
			}
			if err := eng.Delete(ctx, op.Tuple); err != nil {
				return fmt.Errorf("step %d (%s): engine delete: %w", i, op, err)
			}
			// Freshness: if deleted tuple is a concrete user grant, immediately verify Check matches ref.
			if _, _, isUS := splitUserset(op.Tuple.User); !isUS {
				if _, id := splitRef(op.Tuple.User); id != "*" {
					want, rerr := ref.Check(ctx, op.Tuple.Object, op.Tuple.Relation, op.Tuple.User)
					got, eerr := eng.Check(ctx, op.Tuple.Object, op.Tuple.Relation, op.Tuple.User)
					if rerr == nil && eerr == nil && got != want {
						return fmt.Errorf("step %d (%s): freshness violated after delete: Check(%s, %s, %s) = %v, want %v", i, op, op.Tuple.Object, op.Tuple.Relation, op.Tuple.User, got, want)
					}
				}
			}
			if monotone && before != nil {
				for p, was := range before {
					if was {
						continue
					}
					now, err := eng.Check(ctx, p.object, p.relation, p.user)
					if err != nil {
						if errors.Is(err, ErrResolutionTooComplex) {
							continue
						}
						return fmt.Errorf("step %d (%s): monotonicity check %v: %w", i, op, p, err)
					}
					if now {
						return fmt.Errorf("step %d (%s): monotonicity violated: delete flipped Check(%s, %s, %s) from false to true", i, op, p.object, p.relation, p.user)
					}
				}
			}

		case OpCheck:
			want, rerr := ref.Check(ctx, op.Object, op.Relation, op.User)
			got, eerr := eng.Check(ctx, op.Object, op.Relation, op.User)
			if errors.Is(rerr, ErrResolutionTooComplex) || errors.Is(eerr, ErrResolutionTooComplex) {
				continue
			}
			if rerr != nil {
				return fmt.Errorf("step %d (%s): ref check: %w", i, op, rerr)
			}
			if eerr != nil {
				return fmt.Errorf("step %d (%s): engine check: %w", i, op, eerr)
			}
			if got != want {
				return fmt.Errorf("step %d (%s): reference mismatch: engine=%v, ref=%v", i, op, got, want)
			}

		case OpListObjects:
			objs, err := eng.ListObjects(ctx, op.ObjectType, op.Relation, op.User)
			if errors.Is(err, ErrResolutionTooComplex) {
				continue
			}
			if err != nil {
				return fmt.Errorf("step %d (%s): engine list_objects: %w", i, op, err)
			}
			refObjs, rerr := ref.ListObjects(ctx, op.ObjectType, op.Relation, op.User)
			if errors.Is(rerr, ErrResolutionTooComplex) {
				continue
			}
			if rerr != nil {
				return fmt.Errorf("step %d (%s): ref list_objects: %w", i, op, rerr)
			}
			// Every object returned by ListObjects must pass Check, and every
			// object passing Check in ref must appear in ListObjects.
			for _, obj := range objs {
				ok, cerr := eng.Check(ctx, obj, op.Relation, op.User)
				if cerr != nil {
					if errors.Is(cerr, ErrResolutionTooComplex) {
						continue
					}
					return fmt.Errorf("step %d (%s): consistency Check(%s): %w", i, op, obj, cerr)
				}
				if !ok {
					return fmt.Errorf("step %d (%s): consistency violated: ListObjects returned %s but Check is false", i, op, obj)
				}
			}
			for _, obj := range refObjs {
				if !slices.Contains(objs, obj) {
					return fmt.Errorf("step %d (%s): consistency violated: ref allows %s (Check=true) but ListObjects=%v omitted it", i, op, obj, objs)
				}
			}

		case OpListUsers:
			users, err := eng.ListUsers(ctx, op.Object, op.Relation, op.UserType)
			if errors.Is(err, ErrResolutionTooComplex) {
				continue
			}
			if err != nil {
				return fmt.Errorf("step %d (%s): engine list_users: %w", i, op, err)
			}
			refUsers, rerr := ref.ListUsers(ctx, op.Object, op.Relation, op.UserType)
			if errors.Is(rerr, ErrResolutionTooComplex) {
				continue
			}
			if rerr != nil {
				return fmt.Errorf("step %d (%s): ref list_users: %w", i, op, rerr)
			}
			wc := op.UserType + ":*"
			hasWC := slices.Contains(users, wc)
			for _, u := range users {
				if u == wc {
					continue
				}
				ok, cerr := eng.Check(ctx, op.Object, op.Relation, u)
				if cerr != nil {
					if errors.Is(cerr, ErrResolutionTooComplex) {
						continue
					}
					return fmt.Errorf("step %d (%s): consistency Check(%s): %w", i, op, u, cerr)
				}
				if !ok {
					return fmt.Errorf("step %d (%s): consistency violated: ListUsers returned %s but Check is false", i, op, u)
				}
			}
			for _, u := range refUsers {
				if !hasWC && !slices.Contains(users, u) {
					return fmt.Errorf("step %d (%s): consistency violated: ref allows %s but ListUsers=%v omitted it", i, op, u, users)
				}
			}
		}
	}
	return nil
}

func collectProbes(sched Schedule) []visitKey {
	seen := make(map[visitKey]struct{})
	var out []visitKey
	for _, op := range sched.Ops {
		if op.Kind == OpCheck {
			k := visitKey{op.Object, op.Relation, op.User}
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				out = append(out, k)
			}
		}
	}
	return out
}

func snapshotChecks(ctx context.Context, eng Engine, probes []visitKey) map[visitKey]bool {
	snap := make(map[visitKey]bool, len(probes))
	for _, p := range probes {
		ok, err := eng.Check(ctx, p.object, p.relation, p.user)
		if err == nil {
			snap[p] = ok
		}
	}
	return snap
}
