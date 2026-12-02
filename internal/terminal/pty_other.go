//go:build !linux

package terminal

// Supported reports whether the helper can run on this system.
const Supported = false

func startShell(Config, uint16, uint16) (process, error) { return nil, ErrUnsupported }
