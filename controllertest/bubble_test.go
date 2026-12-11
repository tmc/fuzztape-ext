package controllertest_test

import (
	"testing"
)

// TestBubbleLayer1 verifies that controllertest Layer 1 (fake client, in-process)
// runs cleanly inside a testing/synctest bubble via Machine.Bubble = true.
func TestBubbleLayer1(t *testing.T) {
	m := fooMachine("", false)
	m.Bubble = true
	m.Run(t, 20)
}
