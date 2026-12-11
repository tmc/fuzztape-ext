package macostest

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrUnsupported is returned on non-darwin platforms where the macOS
	// Accessibility API is unavailable.
	ErrUnsupported = errors.New("macostest: accessibility requires darwin")

	// ErrNotTrusted is returned by Launch when the current process does not
	// have macOS Accessibility permission.
	ErrNotTrusted = errors.New("macostest: accessibility permission not granted")

	// ErrNotFound is returned when no accessibility element matches a Selector.
	ErrNotFound = errors.New("macostest: element not found")
)

// Config configures an application session started by [Launch].
// Exactly one of BundleID or Path must be set. Zero Timeout and Settle
// values default to 5s and 25ms.
type Config struct {
	BundleID string
	Path     string
	Args     []string
	Env      []string
	Timeout  time.Duration
	Settle   time.Duration
}

// Selector identifies an element in a macOS application's accessibility tree.
// Non-empty fields are ANDed together.
type Selector struct {
	Role        string
	Title       string
	Identifier  string
	Description string
}

// String formats s as a compact key=value label suitable for op logs.
func (s Selector) String() string {
	var parts []string
	if s.Role != "" {
		parts = append(parts, "role="+s.Role)
	}
	if s.Title != "" {
		parts = append(parts, fmt.Sprintf("title=%q", s.Title))
	}
	if s.Identifier != "" {
		parts = append(parts, "id="+s.Identifier)
	}
	if s.Description != "" {
		parts = append(parts, fmt.Sprintf("desc=%q", s.Description))
	}
	if len(parts) == 0 {
		return "<empty>"
	}
	return strings.Join(parts, " ")
}
