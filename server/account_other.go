//go:build !linux

package server

import (
	"io"
	"os/exec"
)

// serverAccount is nil off Linux: macOS jobs don't run as root, and on Windows
// initdb and pg_ctl drop administrator rights themselves.
func serverAccount(io.Writer) (*account, error) { return nil, nil }

func setCredential(*exec.Cmd, *account) {}

func chownTo(string, *account) error { return nil }
