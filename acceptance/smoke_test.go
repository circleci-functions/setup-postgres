//go:build acceptance

package acceptance_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

// acceptanceVersion is the version to ask for: SETUP_POSTGRES_ACCEPTANCE_VERSION
// in CI, and the newest release otherwise.
func acceptanceVersion() string {
	return os.Getenv("SETUP_POSTGRES_ACCEPTANCE_VERSION")
}

var resolvedPattern = regexp.MustCompile(`resolved to build (\d+)\.(\d+)\.\d+`)

// TestAcceptance_Smoke starts a server the way a job step would, then checks
// what a later step gets: the exported variables, a seeded database that
// accepts them, and psql on PATH. Then a second server beside it, and a third
// whose build has to come back from the cache.
func TestAcceptance_Smoke(t *testing.T) {
	s, run := sandbox(t)
	dir := t.TempDir()
	seed := filepath.Join(dir, "seed.sql")
	assert.NilError(t, os.WriteFile(seed, []byte(
		"create table users (id int primary key, name text);\n"+
			"insert into users values (1, 'ada'), (2, 'grace');\n"+
			"create schema partman;\n"+
			"create extension pg_partman schema partman;\n"+
			"create extension pgcrypto;\n"), 0o600))

	port := freePort(t)
	installDir := installRoot(t, s.InstallDir)
	stopAtCleanup(t, installDir, port)

	out, err := run(t,
		"--version", acceptanceVersion(),
		"--port", strconv.Itoa(port),
		"--database", "app_test",
		"--seed", seed,
		"--settings", "max_connections=42",
		"--extensions", "pg_partman,pgcrypto",
		"--pg-env",
		"--install-dir", installDir,
		"--bin-dir", s.BinDir,
		"--cache-nonce", s.CacheKeyNonce,
	)
	assert.NilError(t, err, "got: %s", out)
	m := resolvedPattern.FindStringSubmatch(out)
	assert.Assert(t, m != nil, "expected the resolved build in: %s", out)
	wantVersion := m[1] + "." + m[2]

	vars := laterStepVars(t, s.BashEnv, nil, "DATABASE_URL", "PGHOST", "PGPORT", "PGUSER", "PGPASSWORD", "PGDATABASE")

	t.Run("ExportsTheConnection", func(t *testing.T) {
		assert.Equal(t, vars["DATABASE_URL"], "postgresql://postgres:postgres@127.0.0.1:"+strconv.Itoa(port)+"/app_test")
		assert.Equal(t, vars["PGHOST"], "127.0.0.1")
		assert.Equal(t, vars["PGPORT"], strconv.Itoa(port))
		assert.Equal(t, vars["PGDATABASE"], "app_test")
	})

	t.Run("ServesTheSeededDatabase", func(t *testing.T) {
		got := query(t, installDir, vars, "select count(*) || ' ' || current_setting('max_connections') || ' ' || current_setting('fsync') || ' ' || current_setting('server_version') from users")
		assert.Assert(t, strings.HasPrefix(got, "2 42 off "+wantVersion), "got %q, want PostgreSQL %s", got, wantVersion)
	})

	t.Run("InstallsTheExtensions", func(t *testing.T) {
		got := query(t, installDir, vars, "select string_agg(extname, ',' order by extname) from pg_extension where extname <> 'plpgsql'")
		assert.Equal(t, got, "pg_partman,pgcrypto")
	})

	// JDBC clients send the JVM's zone, such as Etc/UTC, which the time zone
	// data holds as a hard link.
	t.Run("KnowsTheTimeZones", func(t *testing.T) {
		got := query(t, installDir, vars, "select count(*) from pg_timezone_names where name in ('Etc/UTC', 'Europe/London')")
		assert.Equal(t, got, "2")
	})

	t.Run("ConnectsWithTheURL", func(t *testing.T) {
		got := queryURL(t, installDir, vars["DATABASE_URL"], "select current_database()")
		assert.Equal(t, got, "app_test")
	})

	t.Run("KeepsTheStepsOwnValue", func(t *testing.T) {
		const theirs = "jdbc:postgresql://localhost:5432/app_test"
		got := laterStepVars(t, s.BashEnv, []string{"DATABASE_URL=" + theirs}, "DATABASE_URL")
		assert.Equal(t, got["DATABASE_URL"], theirs)
	})

	t.Run("LinksTheClientTools", func(t *testing.T) {
		_, err := os.Stat(filepath.Join(s.BinDir, "psql"))
		assert.NilError(t, err, "expected psql linked into %s", s.BinDir)
	})

	t.Run("SecondServerBesideTheFirst", func(t *testing.T) {
		port2 := freePort(t)
		stopAtCleanup(t, installDir, port2)

		out, err := run(t,
			"--version", wantVersion,
			"--port", strconv.Itoa(port2),
			"--env-var", "OTHER_DATABASE_URL",
			"--install-dir", installDir,
			"--bin-dir", s.BinDir,
			"--cache-nonce", s.CacheKeyNonce,
		)
		assert.NilError(t, err, "got: %s", out)
		assert.Assert(t, strings.Contains(out, "already installed"), "expected the build to be reused, got: %s", out)

		vars := laterStepVars(t, s.BashEnv, nil, "DATABASE_URL", "OTHER_DATABASE_URL", "PGPORT")
		assert.Equal(t, queryURL(t, installDir, vars["OTHER_DATABASE_URL"], "select 1"), "1")
		// Without --pg-env it leaves the first server's PG* alone.
		assert.Equal(t, vars["PGPORT"], strconv.Itoa(port))
		assert.Equal(t, queryURL(t, installDir, vars["DATABASE_URL"], "select count(*) from users"), "2")
	})

	// A fresh executor: the build is gone locally, so it has to come back
	// from the cache saved by the first run.
	t.Run("RestoresTheBuildFromTheCache", func(t *testing.T) {
		stopAll(t, installDir)
		assert.NilError(t, os.RemoveAll(installDir))

		port3 := freePort(t)
		stopAtCleanup(t, installDir, port3)
		out, err := run(t,
			"--version", wantVersion,
			"--port", strconv.Itoa(port3),
			"--install-dir", installDir,
			"--bin-dir", s.BinDir,
			"--cache-nonce", s.CacheKeyNonce,
		)
		assert.NilError(t, err, "got: %s", out)
		assert.Assert(t, strings.Contains(out, "restored from cache"), "expected a cache hit, got: %s", out)
	})
}

// TestAcceptance_FailingSeedFailsTheStep checks a broken seed file fails the
// step, rather than leaving a half-seeded database for the tests to trip on.
func TestAcceptance_FailingSeedFailsTheStep(t *testing.T) {
	s, run := sandbox(t)
	seed := filepath.Join(t.TempDir(), "bad.sql")
	assert.NilError(t, os.WriteFile(seed, []byte("select * from missing_table;\n"), 0o600))
	port := freePort(t)
	installDir := installRoot(t, s.InstallDir)
	stopAtCleanup(t, installDir, port)

	out, err := run(t,
		"--version", acceptanceVersion(),
		"--port", strconv.Itoa(port),
		"--seed", seed,
		"--install-dir", installDir,
		"--bin-dir", s.BinDir,
		"--cache-nonce", s.CacheKeyNonce,
	)
	assert.Assert(t, err != nil, "expected the step to fail, got: %s", out)
	assert.Assert(t, strings.Contains(out, "missing_table"), out)
}

// installRoot returns the directory to install into. As root it is the
// function's own default, which it has to create readable by the server's
// user; the test's private temp dirs could never be.
func installRoot(t *testing.T, sandboxDir string) string {
	t.Helper()
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return sandboxDir
	}
	const dir = "/opt/setup-postgres"
	assert.NilError(t, os.RemoveAll(dir))
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// laterStepVars sources bashEnv in a fresh shell, as a later step's shell
// does, with stepEnv as that step's own environment, and returns names'
// values there. It uses sh, not bash: some images, such as Alpine, have
// only sh, and what the function writes has to work there too.
func laterStepVars(t *testing.T, bashEnv string, stepEnv []string, names ...string) map[string]string {
	t.Helper()
	script := `f="$SETUP_POSTGRES_BASH_ENV"
if command -v cygpath >/dev/null 2>&1; then f="$(cygpath -u "$f")"; fi
. "$f"
for n in "$@"; do eval "v=\${$n-}"; printf '%s=%s\n' "$n" "$v"; done`
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{"-c", script, "sh"}, names...)...)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(names, name) && name != "BASH_ENV" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(append(cmd.Env, "SETUP_POSTGRES_BASH_ENV="+bashEnv), stepEnv...)
	out, err := cmd.CombinedOutput()
	assert.NilError(t, err, "bash: %s", out)
	vars := map[string]string{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\r\n"), "\n") {
		k, v, _ := strings.Cut(strings.TrimRight(line, "\r"), "=")
		vars[k] = v
	}
	return vars
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NilError(t, err)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// clientBin finds a client tool in the build unpacked under installDir.
func clientBin(t *testing.T, installDir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	matches, err := filepath.Glob(filepath.Join(installDir, "postgresql-*", "bin", name))
	assert.NilError(t, err)
	assert.Assert(t, len(matches) == 1, "expected one %s under %s, got %v", name, installDir, matches)
	return matches[0]
}

// query runs sql with only the exported libpq variables to connect with.
func query(t *testing.T, installDir string, vars map[string]string, sql string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), clientBin(t, installDir, "psql"), "-X", "-tAc", sql)
	cmd.Env = os.Environ()
	for _, k := range []string{"PGHOST", "PGPORT", "PGUSER", "PGPASSWORD", "PGDATABASE"} {
		cmd.Env = append(cmd.Env, k+"="+vars[k])
	}
	out, err := cmd.CombinedOutput()
	assert.NilError(t, err, "psql: %s", out)
	return strings.TrimSpace(string(out))
}

func queryURL(t *testing.T, installDir, url, sql string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), clientBin(t, installDir, "psql"), "-X", "-tAc", sql, url)
	out, err := cmd.CombinedOutput()
	assert.NilError(t, err, "psql: %s", out)
	return strings.TrimSpace(string(out))
}

// stopAll stops every server setup-postgres started under installDir.
func stopAll(t *testing.T, installDir string) {
	t.Helper()
	pgCtl, _ := filepath.Glob(filepath.Join(installDir, "postgresql-*", "bin", "pg_ctl*"))
	runs, _ := filepath.Glob(filepath.Join(installDir, "run-*"))
	if len(pgCtl) == 0 {
		return
	}
	for _, r := range runs {
		_ = exec.Command(pgCtl[0], "stop", "-D", filepath.Join(r, "data"), "-m", "immediate").Run()
	}
}

// stopAtCleanup stops the server setup-postgres leaves running, so a local run
// doesn't leak one.
func stopAtCleanup(t *testing.T, installDir string, port int) {
	t.Helper()
	t.Cleanup(func() {
		matches, _ := filepath.Glob(filepath.Join(installDir, "postgresql-*", "bin", "pg_ctl*"))
		if len(matches) == 0 {
			return
		}
		data := filepath.Join(installDir, "run-"+strconv.Itoa(port), "data")
		_ = exec.Command(matches[0], "stop", "-D", data, "-m", "immediate").Run()
	})
}

// TestAcceptance_Trusted checks a server with no password takes connections
// that give none, as clients written for a trust-auth service container do.
func TestAcceptance_Trusted(t *testing.T) {
	s, run := sandbox(t)
	port := freePort(t)
	installDir := installRoot(t, s.InstallDir)
	stopAtCleanup(t, installDir, port)

	out, err := run(t,
		"--version", acceptanceVersion(),
		"--port", strconv.Itoa(port),
		"--user", "app",
		"--password", "",
		"--database", "app",
		"--install-dir", installDir,
		"--bin-dir", s.BinDir,
		"--cache-nonce", s.CacheKeyNonce,
	)
	assert.NilError(t, err, "got: %s", out)
	url := laterStepVars(t, s.BashEnv, nil, "DATABASE_URL")["DATABASE_URL"]
	assert.Equal(t, url, "postgresql://app@127.0.0.1:"+strconv.Itoa(port)+"/app")
	assert.Equal(t, queryURL(t, installDir, url, "select current_user"), "app")
}

// TestAcceptance_PgPartman4 checks pg_partman@4 serves code written for the
// 4.x API, which 5.0 removed.
func TestAcceptance_PgPartman4(t *testing.T) {
	s, run := sandbox(t)
	seed := filepath.Join(t.TempDir(), "seed.sql")
	assert.NilError(t, os.WriteFile(seed, []byte(
		"create schema partman;\n"+
			"create extension pg_partman schema partman;\n"+
			"create table events (id bigint, created_at timestamp not null) partition by range (created_at);\n"+
			"select partman.create_parent('public.events', 'created_at', 'native', 'daily');\n"), 0o600))
	port := freePort(t)
	installDir := installRoot(t, s.InstallDir)
	stopAtCleanup(t, installDir, port)

	out, err := run(t,
		"--version", acceptanceVersion(),
		"--port", strconv.Itoa(port),
		"--extensions", "pg_partman@4",
		"--seed", seed,
		"--install-dir", installDir,
		"--bin-dir", s.BinDir,
		"--cache-nonce", s.CacheKeyNonce,
	)
	assert.NilError(t, err, "got: %s", out)
	url := laterStepVars(t, s.BashEnv, nil, "DATABASE_URL")["DATABASE_URL"]
	assert.Equal(t, queryURL(t, installDir, url, "select extversion from pg_extension where extname = 'pg_partman'"), "4.7.4")
}

// TestAcceptance_OldLinuxBuildFailsEarly checks a version whose Linux build
// needs system libraries is refused before anything is downloaded, with a
// version that works named instead.
func TestAcceptance_OldLinuxBuildFailsEarly(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux builds can need system libraries")
	}
	s, run := sandbox(t)
	out, err := run(t, "--version", "13", "--install-dir", s.InstallDir, "--bin-dir", s.BinDir)
	assert.Assert(t, err != nil, "expected a failure, got: %s", out)
	assert.Assert(t, strings.Contains(out, "has no Linux build that runs without system libraries"), out)
	assert.Assert(t, !strings.Contains(out, "downloading"), out)
}
