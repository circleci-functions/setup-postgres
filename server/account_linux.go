package server

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

var errNoAccount = errors.New("no account to run PostgreSQL as")

// serverUser is the account created to run the server under root.
const serverUser = "postgres"

// serverAccount returns the account to run the server as: nil unless the job
// runs as root, and then a postgres user, created if the image has none.
func serverAccount(out io.Writer) (*account, error) {
	if os.Geteuid() != 0 {
		return nil, nil
	}
	u, err := user.Lookup(serverUser)
	if err != nil {
		fmt.Fprintf(out, "setup-postgres: running as root, which PostgreSQL refuses; creating user %s to run it\n", serverUser)
		if cerr := createUser(); cerr != nil {
			return nil, fmt.Errorf("%w: the job runs as root and creating user %s failed: %w", errNoAccount, serverUser, cerr)
		}
		if u, err = user.Lookup(serverUser); err != nil {
			return nil, fmt.Errorf("%w: %w", errNoAccount, err)
		}
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return nil, err
	}
	return &account{uid: uid, gid: gid}, nil
}

// createUser tries useradd (Debian, Ubuntu, Red Hat) and then BusyBox's
// adduser (Alpine).
func createUser() error {
	attempts := [][]string{
		{"useradd", "--system", "--no-create-home", "--shell", "/bin/false", serverUser},
		{"adduser", "-S", "-D", "-H", "-s", "/bin/false", serverUser},
	}
	var errs []error
	for _, args := range attempts {
		if _, err := exec.LookPath(args[0]); err != nil {
			continue
		}
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput() //nolint:gosec // fixed arguments
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("%s: %w: %s", args[0], err, out))
	}
	if len(errs) == 0 {
		return fmt.Errorf("neither useradd nor adduser is installed")
	}
	return errs[len(errs)-1]
}

func setCredential(cmd *exec.Cmd, a *account) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{Uid: uint32(a.uid), Gid: uint32(a.gid)},
	}
}

func chownTo(path string, a *account) error {
	return os.Lchown(path, a.uid, a.gid)
}
