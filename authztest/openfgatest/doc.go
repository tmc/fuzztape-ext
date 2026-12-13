// Package openfgatest is an in-process OpenFGA adapter for
// github.com/tmc/fuzztape-ext/authztest.
//
// It embeds [server.Server] directly against OpenFGA's in-memory datastore
// ([memory.New]) with no network sockets and no external processes. All Check,
// ListObjects, and ListUsers calls use HIGHER_CONSISTENCY so deletions are
// immediately visible.
package openfgatest
