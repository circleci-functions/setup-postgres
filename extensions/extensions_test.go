package extensions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

func fakeBuild(t *testing.T) (build, extDir string) {
	t.Helper()
	build = t.TempDir()
	extDir = filepath.Join(build, "share", "extension")
	assert.NilError(t, os.MkdirAll(extDir, 0o750))
	for _, f := range []string{"plpgsql.control", "pgcrypto.control"} {
		assert.NilError(t, os.WriteFile(filepath.Join(extDir, f), nil, 0o600))
	}
	return build, extDir
}

func TestInstall_PgPartman(t *testing.T) {
	build, extDir := fakeBuild(t)

	assert.NilError(t, Install(build, 17, []string{"pg_partman", "pgcrypto"}))

	control, err := os.ReadFile(filepath.Join(extDir, "pg_partman.control"))
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(string(control), "default_version = '5.5.1'"))
	sql, err := os.ReadFile(filepath.Join(extDir, "pg_partman--5.5.1.sql"))
	assert.NilError(t, err)
	assert.Assert(t, strings.HasPrefix(string(sql), "CREATE TYPE @extschema@."))
	_, err = os.Stat(filepath.Join(extDir, "LICENSE.txt"))
	assert.Assert(t, os.IsNotExist(err))

	// Installing again is harmless.
	assert.NilError(t, Install(build, 17, []string{"pg_partman"}))
}

func TestInstall_PgPartmanVersions(t *testing.T) {
	for spec, want := range map[string]string{
		"pg_partman@4":     "4.7.4",
		"pg_partman@4.7":   "4.7.4",
		"pg_partman@4.7.4": "4.7.4",
		"pg_partman@5":     "5.5.1",
	} {
		t.Run(spec, func(t *testing.T) {
			build, extDir := fakeBuild(t)
			assert.NilError(t, Install(build, 17, []string{spec}))
			control, err := os.ReadFile(filepath.Join(extDir, "pg_partman.control"))
			assert.NilError(t, err)
			assert.Assert(t, strings.Contains(string(control), "default_version = '"+want+"'"), string(control))
			_, err = os.Stat(filepath.Join(extDir, "pg_partman--"+want+".sql"))
			assert.NilError(t, err)
		})
	}
}

func TestBundled(t *testing.T) {
	assert.DeepEqual(t, Bundled(), map[string][]string{"pg_partman": {"5.5.1", "4.7.4"}})
}

func TestPick(t *testing.T) {
	all := []string{"4.12.0", "4.7.4", "4.1.0"}
	for want, got := range map[string]string{"": "4.12.0", "4": "4.12.0", "4.1": "4.1.0", "4.7": "4.7.4"} {
		v, ok := pick(all, want)
		assert.Assert(t, ok, want)
		assert.Equal(t, v, got, want)
	}
	_, ok := pick(all, "3")
	assert.Assert(t, !ok)
}

func TestInstall_Refuses(t *testing.T) {
	build, _ := fakeBuild(t)
	tests := map[string]struct {
		spec  string
		major int
		want  string
	}{
		"unknown":    {"made_up", 17, `extension "made_up" isn't available: setup-postgres provides PostgreSQL's contrib extensions and pg_partman (5.5.1, 4.7.4)`},
		"pg_cron":    {"pg_cron", 17, `extension "pg_cron" isn't supported yet: it has to be compiled`},
		"too old":    {"pg_partman", 13, `extension pg_partman 5.5.1 needs PostgreSQL 14 or later`},
		"no version": {"pg_partman@3", 17, `extension pg_partman has no bundled version "3"; bundled: 5.5.1, 4.7.4`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.ErrorContains(t, Install(build, tt.major, []string{tt.spec}), tt.want)
		})
	}
	// 4.x still runs on 13.
	assert.NilError(t, Install(build, 13, []string{"pg_partman@4"}))
}

func TestInstall_NoExtensionDir(t *testing.T) {
	assert.ErrorContains(t, Install(t.TempDir(), 17, []string{"pg_partman"}), "no extension directory")
}
