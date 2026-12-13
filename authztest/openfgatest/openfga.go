package openfgatest

import (
	"context"
	"fmt"
	"sort"
	"strings"

	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	parser "github.com/openfga/language/pkg/go/transformer"
	"github.com/openfga/openfga/pkg/logger"
	"github.com/openfga/openfga/pkg/server"
	"github.com/openfga/openfga/pkg/storage"
	"github.com/openfga/openfga/pkg/storage/memory"
	"github.com/openfga/openfga/pkg/typesystem"

	"github.com/tmc/fuzztape-ext/authztest"
)

// Engine wraps an in-process OpenFGA server backed by an in-memory datastore.
// It implements [authztest.Engine]. Call [Engine.Close] when done.
type Engine struct {
	ds      storage.OpenFGADatastore
	srv     *server.Server
	storeID string
	modelID string
}

// New constructs a fresh in-process OpenFGA [Engine] using the in-memory store.
func New() *Engine {
	ds := memory.New()
	srv := server.MustNewServerWithOpts(
		server.WithDatastore(ds),
		server.WithLogger(logger.NewNoopLogger()),
	)
	return &Engine{ds: ds, srv: srv}
}

// Close releases the underlying OpenFGA server and in-memory datastore.
func (e *Engine) Close() error {
	if e.srv != nil {
		e.srv.Close()
	}
	if e.ds != nil {
		e.ds.Close()
	}
	return nil
}

// Load loads schema into a fresh OpenFGA store.
func (e *Engine) Load(ctx context.Context, schema authztest.Schema) error {
	return e.LoadDSL(ctx, schema.DSL())
}

// LoadDSL parses an OpenFGA schema 1.1 DSL string and loads it into a fresh
// in-memory store. Use LoadDSL to test real application authorization models
// directly.
func (e *Engine) LoadDSL(ctx context.Context, dsl string) error {
	model, err := parser.TransformDSLToProto(dsl)
	if err != nil {
		return fmt.Errorf("openfgatest: parse DSL: %w", err)
	}
	st, err := e.srv.CreateStore(ctx, &openfgav1.CreateStoreRequest{Name: "authztest"})
	if err != nil {
		return fmt.Errorf("openfgatest: create store: %w", err)
	}
	e.storeID = st.GetId()

	wm, err := e.srv.WriteAuthorizationModel(ctx, &openfgav1.WriteAuthorizationModelRequest{
		StoreId:         e.storeID,
		TypeDefinitions: model.GetTypeDefinitions(),
		SchemaVersion:   typesystem.SchemaVersion1_1,
		Conditions:      model.GetConditions(),
	})
	if err != nil {
		return fmt.Errorf("openfgatest: write model: %w", err)
	}
	e.modelID = wm.GetAuthorizationModelId()
	return nil
}

// Write inserts tuple t into the active store (ignoring duplicates).
func (e *Engine) Write(ctx context.Context, t authztest.Tuple) error {
	_, err := e.srv.Write(ctx, &openfgav1.WriteRequest{
		StoreId:              e.storeID,
		AuthorizationModelId: e.modelID,
		Writes: &openfgav1.WriteRequestWrites{
			TupleKeys: []*openfgav1.TupleKey{
				{Object: t.Object, Relation: t.Relation, User: t.User},
			},
			OnDuplicate: "ignore",
		},
	})
	if err != nil {
		return fmt.Errorf("openfgatest: write %s: %w", t, err)
	}
	return nil
}

// Delete removes tuple t from the active store (ignoring missing tuples).
func (e *Engine) Delete(ctx context.Context, t authztest.Tuple) error {
	_, err := e.srv.Write(ctx, &openfgav1.WriteRequest{
		StoreId:              e.storeID,
		AuthorizationModelId: e.modelID,
		Deletes: &openfgav1.WriteRequestDeletes{
			TupleKeys: []*openfgav1.TupleKeyWithoutCondition{
				{Object: t.Object, Relation: t.Relation, User: t.User},
			},
			OnMissing: "ignore",
		},
	})
	if err != nil {
		return fmt.Errorf("openfgatest: delete %s: %w", t, err)
	}
	return nil
}

// Check evaluates whether user has relation on object with HIGHER_CONSISTENCY.
func (e *Engine) Check(ctx context.Context, object, relation, user string) (bool, error) {
	resp, err := e.srv.Check(ctx, &openfgav1.CheckRequest{
		StoreId:              e.storeID,
		AuthorizationModelId: e.modelID,
		TupleKey: &openfgav1.CheckRequestTupleKey{
			Object:   object,
			Relation: relation,
			User:     user,
		},
		Consistency: openfgav1.ConsistencyPreference_HIGHER_CONSISTENCY,
	})
	if err != nil {
		if isResolutionTooComplex(err) {
			return false, authztest.ErrResolutionTooComplex
		}
		return false, fmt.Errorf("openfgatest: check: %w", err)
	}
	return resp.GetAllowed(), nil
}

// ListObjects returns all objects of objectType for which user has relation,
// sorted lexicographically, using HIGHER_CONSISTENCY.
func (e *Engine) ListObjects(ctx context.Context, objectType, relation, user string) ([]string, error) {
	resp, err := e.srv.ListObjects(ctx, &openfgav1.ListObjectsRequest{
		StoreId:              e.storeID,
		AuthorizationModelId: e.modelID,
		Type:                 objectType,
		Relation:             relation,
		User:                 user,
		Consistency:          openfgav1.ConsistencyPreference_HIGHER_CONSISTENCY,
	})
	if err != nil {
		if isResolutionTooComplex(err) {
			return nil, authztest.ErrResolutionTooComplex
		}
		return nil, fmt.Errorf("openfgatest: list_objects: %w", err)
	}
	out := append([]string(nil), resp.GetObjects()...)
	sort.Strings(out)
	return out, nil
}

// ListUsers returns all users of userType (including wildcard type:* when
// granted) who have relation on object, sorted lexicographically, using
// HIGHER_CONSISTENCY.
func (e *Engine) ListUsers(ctx context.Context, object, relation, userType string) ([]string, error) {
	objType, objID, _ := strings.Cut(object, ":")
	resp, err := e.srv.ListUsers(ctx, &openfgav1.ListUsersRequest{
		StoreId:              e.storeID,
		AuthorizationModelId: e.modelID,
		Object:               &openfgav1.Object{Type: objType, Id: objID},
		Relation:             relation,
		UserFilters:          []*openfgav1.UserTypeFilter{{Type: userType}},
		Consistency:          openfgav1.ConsistencyPreference_HIGHER_CONSISTENCY,
	})
	if err != nil {
		if isResolutionTooComplex(err) {
			return nil, authztest.ErrResolutionTooComplex
		}
		return nil, fmt.Errorf("openfgatest: list_users: %w", err)
	}
	var out []string
	for _, u := range resp.GetUsers() {
		switch v := u.GetUser().(type) {
		case *openfgav1.User_Object:
			out = append(out, v.Object.GetType()+":"+v.Object.GetId())
		case *openfgav1.User_Wildcard:
			out = append(out, v.Wildcard.GetType()+":*")
		}
	}
	sort.Strings(out)
	return out, nil
}

func isResolutionTooComplex(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "resolution_too_complex") || strings.Contains(s, "resolution depth")
}
