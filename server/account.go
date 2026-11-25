package server

import "os/exec"

// account is the user the server runs as when the job runs as root, which
// PostgreSQL refuses. nil means the job's own user. Only Linux makes one.
type account struct {
	uid int //nolint:unused // read on Linux only
	gid int //nolint:unused // read on Linux only
}

func (a *account) apply(cmd *exec.Cmd) {
	if a != nil {
		setCredential(cmd, a)
	}
}

func (a *account) chown(path string) error {
	if a == nil {
		return nil
	}
	return chownTo(path, a)
}
