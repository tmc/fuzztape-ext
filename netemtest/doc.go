// Package netemtest applies Linux netem packet impairments to a network
// device from a fuzztape tape, so a shrunk failure names the single
// impairment and the op at which it took effect.
//
// It shells out to tc and ip and requires Linux, CAP_NET_ADMIN in the
// network namespace that owns the device, and iproute2 6.15 or newer
// (for deterministic netem PRNG seeds).
//
// # Isolation
//
// Never point a [Link] at a device in the host network namespace. Run tests
// inside a dedicated container (for example, with --network=none and
// --cap-add=NET_ADMIN) or a test-owned network namespace so qdisc and MTU
// changes cannot affect host traffic.
//
// Typical usage inside a fuzztape machine:
//
//	link := &netemtest.Link{Dev: "lo", Seed: 1}
//	// Call link.Setup() once per isolated namespace, and link.Set(netemtest.Impairment{})
//	// at the start and end of each case.
//	op := netemtest.Op("netem", func(s *state) *netemtest.Link { return s.link }, netemtest.Menu)
package netemtest
