//go:build !windows

package install

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"gotest.tools/v3/assert"
)

func TestInstall_MakesTheInstallDirReadableByOthers(t *testing.T) {
	b, _ := release(t, tarball(t, entry{name: top + "bin/psql", body: "psql"}), "")
	dir := filepath.Join(t.TempDir(), "a", "install")
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })

	assert.NilError(t, Install(t.Context(), b, dir))

	info, err := os.Stat(dir)
	assert.NilError(t, err)
	assert.Equal(t, info.Mode().Perm(), os.FileMode(0o755))
}

func TestMakeReadable(t *testing.T) {
	install := filepath.Join(t.TempDir(), "install")
	build := filepath.Join(install, "build")
	assert.NilError(t, os.MkdirAll(filepath.Join(build, "bin"), 0o700))
	assert.NilError(t, os.WriteFile(filepath.Join(build, "bin", "psql"), nil, 0o700))
	assert.NilError(t, os.WriteFile(filepath.Join(build, "data.sql"), nil, 0o600))
	assert.NilError(t, os.Chmod(install, 0o700)) //nolint:gosec // a directory, as restrictive as a cache restore leaves it

	assert.NilError(t, makeReadable(install, build))

	for path, want := range map[string]os.FileMode{
		install:                             0o755,
		build:                               0o755,
		filepath.Join(build, "bin"):         0o755,
		filepath.Join(build, "bin", "psql"): 0o755,
		filepath.Join(build, "data.sql"):    0o644,
	} {
		info, err := os.Stat(path)
		assert.NilError(t, err)
		assert.Equal(t, info.Mode().Perm(), want, path)
	}
}
