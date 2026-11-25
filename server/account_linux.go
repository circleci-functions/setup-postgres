package server

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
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

// createUser tries useradd (Debian, Ubuntu, Red Hat), then BusyBox's adduser
// (Alpine), then writes the account files itself.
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
	if len(errs) > 0 {
		return errs[len(errs)-1]
	}
	// Neither tool: an image this minimal still has /etc/passwd, which is all
	// initdb needs to look the user up.
	return addToFiles("/etc/passwd", "/etc/group")
}

// addToFiles adds serverUser to passwd and group files, with the highest
// system ID neither uses.
func addToFiles(passwd, group string) error {
	used := map[int]bool{}
	for _, path := range []string{passwd, group} {
		data, err := os.ReadFile(path) //nolint:gosec // the system's account files
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Split(line, ":")
			if len(fields) > 2 {
				if id, err := strconv.Atoi(fields[2]); err == nil {
					used[id] = true
				}
			}
		}
	}
	id := 999
	for used[id] && id > 100 {
		id--
	}
	if used[id] {
		return errors.New("no free system user ID")
	}
	if err := appendLine(group, fmt.Sprintf("%s:x:%d:", serverUser, id)); err != nil {
		return err
	}
	return appendLine(passwd, fmt.Sprintf("%s:x:%d:%d:PostgreSQL:/nonexistent:/bin/false", serverUser, id, id))
}

func appendLine(path, line string) error {
	data, err := os.ReadFile(path) //nolint:gosec // the system's account files
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		line = "\n" + line
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // account files are world-readable
	if err != nil {
		return err
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func setCredential(cmd *exec.Cmd, a *account) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{Uid: uint32(a.uid), Gid: uint32(a.gid)},
	}
}

func chownTo(path string, a *account) error {
	return os.Lchown(path, a.uid, a.gid)
}
