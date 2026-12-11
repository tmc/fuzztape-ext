// Package authztest fuzz-tests relationship-based authorization (ReBAC)
// engines and application authorization models with fuzztape.
//
// This core module has no engine dependencies (stdlib and fuzztape only). It
// defines:
//   - a [Schema] subset covering direct relations, wildcards (type:*),
//     userset references (type#rel), computed usersets, tuple-to-userset,
//     union, intersection, and exclusion;
//   - a minimal [Engine] interface implemented by engine adapters (such as
//     authztest/openfgatest);
//   - a naive in-memory [RefEngine] reference evaluator for the subset;
//   - up-front schedule drawing ([Draw], [DrawSchema]); and
//   - generic property checks ([Verify]) covering reference agreement,
//     Check/ListObjects/ListUsers consistency, monotonicity without exclusion,
//     termination under cycles, and post-delete freshness.
package authztest
