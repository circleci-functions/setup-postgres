// Command setup-postgres starts a PostgreSQL server for the rest of the job:
// it installs the version asked for, waits until the server accepts
// connections, runs any seed files, and exports DATABASE_URL and the libpq
// variables. psql and the other client tools go on PATH.
//
// Supported platforms: linux, darwin, windows (amd64 and arm64).
package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	// Root certificates for images that ship none, such as a bare ubuntu or
	// debian. Used only when the system has no roots of its own.
	_ "golang.org/x/crypto/x509roots/fallback"

	"github.com/circleci-functions/toolkit/bashenv"
	"github.com/circleci-functions/toolkit/functionyaml"
	"github.com/circleci-functions/toolkit/pathlink"
	"github.com/circleci-functions/toolkit/sdk"

	"github.com/circleci-functions/setup-postgres/extensions"
	"github.com/circleci-functions/setup-postgres/install"
	"github.com/circleci-functions/setup-postgres/pgversion"
	"github.com/circleci-functions/setup-postgres/server"
)

// clientTools are linked onto PATH for later steps, psql first: it is the one
// checked to resolve.
var clientTools = []string{"psql", "pg_dump", "pg_dumpall", "pg_restore", "pg_isready", "createdb", "dropdb"}

type cli struct {
	Version    string `help:"PostgreSQL version: a major (\"17\"), a minor (\"17.6\"), or empty for the newest release. Quote it, so YAML keeps it a string." default:"" example:"17"`
	Port       int    `help:"TCP port to listen on, on 127.0.0.1." default:"5432"`
	User       string `help:"Name of the superuser to create." default:"postgres"`
	Password   string `help:"Password for the superuser. Set it to an empty string for no password at all: every local connection is then trusted, as with POSTGRES_HOST_AUTH_METHOD=trust." default:"postgres"`
	Database   string `help:"Database to create, and to connect to in the exported URL." default:"postgres" example:"app_test"`
	Seed       string `help:"SQL files to run against the database once it is up, in order, comma- or newline-separated. Run with psql, which stops at the first error." default:"" example:"db/schema.sql,db/seed.sql"`
	Extensions string `help:"Extensions to make available to CREATE EXTENSION, comma- or newline-separated. PostgreSQL's contrib extensions (pgcrypto, uuid-ossp, pg_trgm and the rest) always are; pg_partman needs listing here, as pg_partman (5.x) or pg_partman@4 for its 4.x API." default:"" example:"pg_partman"`
	Settings   string `help:"Server settings as name=value, comma- or newline-separated, e.g. max_connections=200. fsync, synchronous_commit and full_page_writes are off unless set here." default:""`
	EnvVar     string `name:"env-var" help:"Name of the environment variable the connection URL is exported as." default:"DATABASE_URL"`
	PGEnv      bool   `name:"pg-env" help:"Also export PGHOST, PGPORT, PGUSER, PGPASSWORD and PGDATABASE, so psql and libpq-based clients connect with no arguments. Off by default: they change the defaults for every client in the job." default:"false"`
	Timeout    string `help:"How long to wait for the server to accept connections, e.g. 60s or 2m." default:"60s"`
	Cache      bool   `help:"Cache the downloaded PostgreSQL build in the job cache." default:"true"`

	InstallDir  string `name:"install-dir" help:"Directory to unpack PostgreSQL and keep the server's data in. Defaults to ~/.cache/setup-postgres, or /opt/setup-postgres as root, so the server's own user can read it." default:""`
	DownloadURL string `name:"download-url" help:"GitHub repository publishing the PostgreSQL builds, for a fork or mirror. Defaults to github.com/theseus-rs/postgresql-binaries." default:""`
	BinDir      string `name:"bin-dir" help:"Link the client tools into this directory instead of discovering one on PATH." hidden:"" default:""`
	CacheNonce  string `name:"cache-nonce" help:"Partition the cache, so a test run cannot restore an earlier run's build." hidden:"" default:""`
}

var envVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (c *cli) Run(ctx context.Context, client *sdk.Client) error {
	timeout, settings, err := c.check()
	if err != nil {
		return err
	}

	build, err := c.build(ctx)
	if err != nil {
		return err
	}
	installDir := c.installDir()
	if err := install.EnsureCached(ctx, client, build, install.CachedOptions{
		InstallDir: installDir,
		NoCache:    !c.Cache,
		CacheNonce: c.CacheNonce,
	}); err != nil {
		return err
	}

	opts := server.Options{
		BinDir:   build.BinDir(installDir),
		RunDir:   filepath.Join(installDir, "run-"+strconv.Itoa(c.Port)),
		Port:     c.Port,
		User:     c.User,
		Password: c.Password,
		Database: c.Database,
		Settings: settings,
		Timeout:  timeout,
		Out:      os.Stderr,
	}
	// Keep the server log if the job fails, whichever step it fails in.
	sdk.LogCacheErr("register log upload", client.AtTeardown().OnFail().StoreArtifacts(ctx,
		opts.LogFile(), "setup-postgres/postgres-"+strconv.Itoa(c.Port)+".log"))

	if err := extensions.Install(build.Dir(installDir), build.Version.Major, splitList(c.Extensions)); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "setup-postgres: starting PostgreSQL %s on %s:%d\n", build.Version.PostgreSQL(), server.Host, c.Port)
	if err := server.Start(ctx, opts); err != nil {
		return err
	}
	if err := server.Seed(ctx, opts, splitList(c.Seed)); err != nil {
		return err
	}

	env := map[string]string{c.EnvVar: opts.URL()}
	if c.PGEnv {
		maps.Copy(env, opts.Env())
	}
	kept, err := exportUnlessSet(env)
	if err != nil {
		return fmt.Errorf("export %s: %w", c.EnvVar, err)
	}
	if err := c.linkClientTools(build, installDir); err != nil {
		return err
	}

	if err := setOutputs(ctx, client, opts, build.Version.PostgreSQL()); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "setup-postgres: PostgreSQL %s is up; exported %s, unless a later step already has them\n",
		build.Version.PostgreSQL(), strings.Join(slices.Sorted(maps.Keys(env)), ", "))
	if len(kept) > 0 {
		fmt.Fprintf(os.Stderr, "setup-postgres: %s already set, so later steps keep their own value; set env-var to export the URL under another name\n",
			strings.Join(kept, ", "))
	}
	return nil
}

// check rejects bad flags before anything is downloaded, and returns the
// timeout and settings they spell.
func (c *cli) check() (time.Duration, []server.Setting, error) {
	timeout, err := parseTimeout(c.Timeout)
	if err != nil {
		return 0, nil, err
	}
	settings, err := server.ParseSettings(c.Settings)
	if err != nil {
		return 0, nil, err
	}
	if !envVarName.MatchString(c.EnvVar) {
		return 0, nil, fmt.Errorf("env-var %q is not a variable name", c.EnvVar)
	}
	if c.User == "" || c.Database == "" {
		return 0, nil, errors.New("user and database must not be empty")
	}
	// Exporting is the point: without it, a server would start that no later
	// step could find.
	if os.Getenv("BASH_ENV") == "" {
		return 0, nil, bashenv.ErrNoBashEnv
	}
	return timeout, settings, nil
}

// build resolves --version against the builds published for this platform.
func (c *cli) build(ctx context.Context) (install.Build, error) {
	target, err := install.HostTarget()
	if err != nil {
		return install.Build{}, err
	}
	repo := c.DownloadURL
	if repo == "" {
		repo = install.DefaultRepoURL
	}
	available, err := pgversion.List(ctx, &http.Client{Timeout: time.Minute}, repo)
	if err != nil {
		return install.Build{}, err
	}
	v, err := pgversion.Resolve(c.Version, available)
	if err != nil {
		return install.Build{}, err
	}
	fmt.Fprintf(os.Stderr, "setup-postgres: version %q resolved to build %s\n", c.Version, v.Tag())
	b := install.Build{Version: v, Target: target, RepoURL: repo}
	if err := install.CheckSelfContained(ctx, b, available); err != nil {
		return install.Build{}, err
	}
	return b, nil
}

// installDir is absolute, since the server starts in a directory of its own.
func (c *cli) installDir() string {
	if c.InstallDir != "" {
		dir := expandHome(c.InstallDir)
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
		return dir
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		return "/opt/setup-postgres"
	}
	return expandHome("~/.cache/setup-postgres")
}

func (c *cli) linkClientTools(build install.Build, installDir string) error {
	want := build.Version.PostgreSQL()
	res, err := pathlink.Ensure(pathlink.Options{
		Names:     clientTools,
		FromDir:   build.BinDir(installDir),
		Preferred: pathlink.UserBinDirs(),
		Dir:       c.BinDir,
		AddToPath: bashenv.AddToPath,
		Verify: func(bin string) error {
			out, err := pathlink.Command(bin, "--version").CombinedOutput()
			if err != nil {
				return fmt.Errorf("%s --version: %w: %s", bin, err, out)
			}
			if !strings.Contains(string(out), " "+want) {
				return fmt.Errorf("%s reports %q, want PostgreSQL %s", bin, strings.TrimSpace(string(out)), want)
			}
			return nil
		},
	})
	if err != nil {
		return fmt.Errorf("put the PostgreSQL client tools on PATH: %w", err)
	}
	fmt.Fprintf(os.Stderr, "setup-postgres: psql and the other client tools resolve from %s\n", res.Dir)
	return nil
}

// parseTimeout takes a Go duration, or a bare number of seconds.
func parseTimeout(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if _, err := strconv.Atoi(s); err == nil {
		s += "s"
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("timeout %q is not a duration such as 60s or 2m", s)
	}
	return d, nil
}

// splitList splits a comma- or newline-separated flag value, dropping blanks.
func splitList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// expandHome resolves a leading ~ against the home directory, which kong leaves
// alone.
func expandHome(path string) string {
	if path == "" || path[0] != '~' || (len(path) > 1 && !os.IsPathSeparator(path[1])) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}

func main() {
	sdk.Run(run)
}

func run(ctx context.Context, client *sdk.Client) error {
	var flags cli
	kCtx := kong.Parse(&flags,
		kong.Name("setup-postgres"),
		kong.Description("Start a PostgreSQL server for later steps in the job: install the version asked for, wait until it accepts connections, run seed files, and export DATABASE_URL. Use this function instead of a PostgreSQL service container when the job needs to pick the version or seed it."),
		kong.UsageOnError(),
		functionyaml.Embed(outputs...),
	)
	kCtx.BindTo(ctx, (*context.Context)(nil))
	kCtx.Bind(client)
	return kCtx.Run()
}
