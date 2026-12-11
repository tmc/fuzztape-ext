//go:build !darwin

package macostest

import "context"

// Trusted reports whether the current process has macOS Accessibility permission.
// On non-darwin platforms it always returns false.
func Trusted() bool { return false }

// App owns a running macOS application and its accessibility handle.
// On non-darwin platforms it is a stub whose methods return [ErrUnsupported].
type App struct{}

// Launch returns [ErrUnsupported] on non-darwin platforms.
func Launch(context.Context, Config) (*App, error) { return nil, ErrUnsupported }

// PID returns 0 on non-darwin platforms.
func (*App) PID() int32 { return 0 }

// Close returns nil on non-darwin platforms.
func (*App) Close() error { return nil }

// Press returns [ErrUnsupported] on non-darwin platforms.
func (*App) Press(Selector) error { return ErrUnsupported }

// SetValue returns [ErrUnsupported] on non-darwin platforms.
func (*App) SetValue(Selector, string) error { return ErrUnsupported }

// Key returns [ErrUnsupported] on non-darwin platforms.
func (*App) Key(string) error { return ErrUnsupported }

// Value returns [ErrUnsupported] on non-darwin platforms.
func (*App) Value(Selector) (string, error) { return "", ErrUnsupported }

// Exists returns false on non-darwin platforms.
func (*App) Exists(Selector) bool { return false }

// WaitQuiet returns [ErrUnsupported] on non-darwin platforms.
func (*App) WaitQuiet(context.Context) error { return ErrUnsupported }

// Tree returns an empty string on non-darwin platforms.
func (*App) Tree() string { return "" }

// String returns an empty string on non-darwin platforms.
func (*App) String() string { return "" }
