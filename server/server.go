// Package server starts a throwaway PostgreSQL server and seeds it.
package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Host is the only address the server listens on.
const Host = "127.0.0.1"

// Options says how to run the server.
type Options struct {
	// BinDir holds the PostgreSQL executables.
	BinDir string
	// RunDir holds the data directory and the server log. Whatever is there
	// is removed first.
	RunDir   string
	Port     int
	User     string
	Password string
	Database string
	// Settings are applied after Durability, so they override it.
	Settings []Setting
	// Timeout bounds how long to wait for the server to accept connections.
	Timeout time.Duration
	// Out gets the output of the commands run.
	Out io.Writer
}

// DataDir is the server's data directory.
func (o Options) DataDir() string { return filepath.Join(o.RunDir, "data") }

// LogFile is where the server logs.
func (o Options) LogFile() string { return filepath.Join(o.RunDir, "postgres.log") }

// URL is the connection URL for Database.
func (o Options) URL() string {
	u := url.URL{
		Scheme: "postgresql",
		User:   userinfo(o.User, o.Password),
		Host:   net.JoinHostPort(Host, strconv.Itoa(o.Port)),
		Path:   "/" + o.Database,
	}
	return u.String()
}

// userinfo leaves the password out of a URL for a trusted server.
func userinfo(user, password string) *url.Userinfo {
	if password == "" {
		return url.User(user)
	}
	return url.UserPassword(user, password)
}

// Env is the libpq environment that connects to Database, so psql and most
// drivers need no arguments.
func (o Options) Env() map[string]string {
	env := map[string]string{
		"PGHOST":     Host,
		"PGPORT":     strconv.Itoa(o.Port),
		"PGUSER":     o.User,
		"PGDATABASE": o.Database,
	}
	if o.Password != "" {
		env["PGPASSWORD"] = o.Password
	}
	return env
}

func (o Options) bin(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(o.BinDir, name)
}

// Start creates a fresh cluster in RunDir, starts it and waits until it
// accepts connections, then creates Database if it is not the default.
//
// The server outlives this process: pg_ctl detaches it into a session of its
// own, so it keeps running for the rest of the job.
func Start(ctx context.Context, o Options) error {
	if err := checkPortFree(o.Port); err != nil {
		return err
	}
	acct, err := serverAccount(o.Out)
	if err != nil {
		return err
	}

	if err := os.RemoveAll(o.RunDir); err != nil {
		return err
	}
	if err := os.MkdirAll(o.RunDir, 0o700); err != nil {
		return err
	}
	if err := acct.chown(o.RunDir); err != nil {
		return err
	}

	if err := initdb(ctx, o, acct); err != nil {
		return err
	}
	if err := writeConf(o); err != nil {
		return err
	}

	deadline := time.Now().Add(o.Timeout)
	secs := strconv.Itoa(int(math.Ceil(o.Timeout.Seconds())))
	start := exec.CommandContext(ctx, o.bin("pg_ctl"), "start", "-D", o.DataDir(), "-l", o.LogFile(), "-w", "-t", secs)
	if err := runDetached(start, o, acct); err != nil {
		return fmt.Errorf("start PostgreSQL: %w%s", err, logTail(o.LogFile()))
	}
	if err := waitForConnection(ctx, o, "postgres", deadline); err != nil {
		return fmt.Errorf("%w%s", err, logTail(o.LogFile()))
	}
	return createDatabase(ctx, o)
}

// initdb creates the cluster. With a password, every connection must give
// it; without one, every local connection is trusted, as a service container
// with POSTGRES_HOST_AUTH_METHOD=trust allows.
func initdb(ctx context.Context, o Options, acct *account) error {
	args := []string{
		"-D", o.DataDir(),
		"-U", o.User,
		"-E", "UTF8",
		"--locale", "C",
	}
	if o.Password == "" {
		args = append(args, "--auth", "trust")
	} else {
		pwfile := filepath.Join(o.RunDir, "pwfile")
		if err := os.WriteFile(pwfile, []byte(o.Password+"\n"), 0o600); err != nil {
			return err
		}
		defer os.Remove(pwfile)
		if err := acct.chown(pwfile); err != nil {
			return err
		}
		args = append(args, "--pwfile", pwfile, "--auth", "scram-sha-256")
	}

	cmd := exec.CommandContext(ctx, o.bin("initdb"), args...)
	if err := run(cmd, o, acct); err != nil {
		return fmt.Errorf("initdb: %w", err)
	}
	fmt.Fprintf(o.Out, "setup-postgres: created a cluster in %s\n", o.DataDir())
	return nil
}

// writeConf appends to postgresql.conf, where a later line wins over an earlier
// one, so Settings override Durability.
func writeConf(o Options) error {
	var b strings.Builder
	b.WriteString("\n# Added by setup-postgres\n")
	for _, s := range []Setting{{"listen_addresses", Host}, {"port", strconv.Itoa(o.Port)}} {
		b.WriteString(confLine(s))
	}
	for _, s := range append(append([]Setting{}, Durability...), o.Settings...) {
		b.WriteString(confLine(s))
	}
	f, err := os.OpenFile(filepath.Join(o.DataDir(), "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// checkPortFree fails early with a clear reason, rather than leaving pg_ctl
// to time out against another server's port.
func checkPortFree(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port %d is not a TCP port", port)
	}
	l, err := net.Listen("tcp", net.JoinHostPort(Host, strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("port %d is in use on %s, perhaps by a PostgreSQL the image already runs; pass another port: %w", port, Host, err)
	}
	return l.Close()
}

// waitForConnection retries a query until one succeeds: pg_ctl -w reports a
// server that is ready, but only a connection proves the password works.
func waitForConnection(ctx context.Context, o Options, database string, deadline time.Time) error {
	for {
		out, err := psql(ctx, o, database, "-tAc", "select 1").CombinedOutput()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("PostgreSQL did not accept connections within %s: %s", o.Timeout, bytes.TrimSpace(out))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func createDatabase(ctx context.Context, o Options) error {
	if o.Database == "postgres" {
		return nil
	}
	ident := `"` + strings.ReplaceAll(o.Database, `"`, `""`) + `"`
	cmd := psql(ctx, o, "postgres", "-v", "ON_ERROR_STOP=1", "-qc", "CREATE DATABASE "+ident)
	if err := run(cmd, o, nil); err != nil {
		return fmt.Errorf("create database %s: %w", ident, err)
	}
	return nil
}

// Seed runs each file against Database in order with psql, stopping at the
// first statement that fails.
func Seed(ctx context.Context, o Options, files []string) error {
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
		fmt.Fprintf(o.Out, "setup-postgres: running %s\n", f)
		cmd := psql(ctx, o, o.Database, "-v", "ON_ERROR_STOP=1", "-q", "-f", f)
		if err := run(cmd, o, nil); err != nil {
			return fmt.Errorf("seed %s: %w", f, err)
		}
	}
	return nil
}

// psql runs as the job's own user: only the server refuses root.
func psql(ctx context.Context, o Options, database string, args ...string) *exec.Cmd {
	base := []string{"-X", "-h", Host, "-p", strconv.Itoa(o.Port), "-U", o.User, "-d", database}
	cmd := exec.CommandContext(ctx, o.bin("psql"), append(base, args...)...)
	cmd.Env = append(os.Environ(),
		"PGPASSWORD="+o.Password,
		"PGCONNECT_TIMEOUT=5",
		"PGSSLMODE=disable",
	)
	return cmd
}

// run runs cmd with its output on o.Out, as acct when that is set. initdb's
// progress report goes nowhere: it ends by suggesting a pg_ctl command that
// has already been run for the job.
func run(cmd *exec.Cmd, o Options, acct *account) error {
	cmd.Stdout = o.Out
	if filepath.Base(cmd.Path) == filepath.Base(o.bin("initdb")) {
		cmd.Stdout = io.Discard
	}
	cmd.Stderr = o.Out
	if acct != nil {
		acct.apply(cmd)
		// The job's working directory may be one the server's user can't
		// enter, which initdb and pg_ctl complain about.
		cmd.Dir = o.RunDir
	}
	return cmd.Run()
}

// runDetached runs a command that leaves a server running, with its output
// in a file rather than on o.Out. On Windows, pg_ctl passes the handles it
// inherited on to the server, so a server started with this step's output
// would hold that open and the step would never finish.
func runDetached(cmd *exec.Cmd, o Options, acct *account) error {
	path := filepath.Join(o.RunDir, "pg_ctl.out")
	f, err := os.Create(path) //nolint:gosec // in the run directory this package made
	if err != nil {
		return err
	}
	defer os.Remove(path)
	defer f.Close()
	if err := acct.chown(path); err != nil {
		return err
	}
	cmd.Stdout = f
	cmd.Stderr = f
	acct.apply(cmd)
	// The server keeps the directory it starts in open, and on Windows an open
	// directory can't be deleted, so it starts in its own rather than the
	// job's.
	cmd.Dir = o.RunDir
	runErr := cmd.Run()
	if _, err := f.Seek(0, io.SeekStart); err == nil {
		_, _ = io.Copy(o.Out, f)
	}
	return runErr
}

// logTail returns the end of the server log, for an error to carry.
func logTail(path string) string {
	data, err := os.ReadFile(path) //nolint:gosec // the log this package told the server to write
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > 30 {
		lines = lines[len(lines)-30:]
	}
	return "\nserver log (" + path + "):\n" + strings.Join(lines, "\n")
}
