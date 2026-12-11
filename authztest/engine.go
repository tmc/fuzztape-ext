package authztest

import (
	"context"
	"errors"
)

// ErrResolutionTooComplex is returned by an [Engine] when evaluation hits a
// cycle or exceeds its maximum resolution depth.
var ErrResolutionTooComplex = errors.New("authztest: resolution too complex")

// Engine is the minimal interface implemented by authorization engine adapters
// (such as OpenFGA or [RefEngine]).
type Engine interface {
	Load(ctx context.Context, schema Schema) error
	Write(ctx context.Context, t Tuple) error
	Delete(ctx context.Context, t Tuple) error
	Check(ctx context.Context, object, relation, user string) (bool, error)
	ListObjects(ctx context.Context, objectType, relation, user string) ([]string, error)
	ListUsers(ctx context.Context, object, relation, userType string) ([]string, error)
}
