package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/circleci-functions/toolkit/sdk/sdktest"
	"gotest.tools/v3/assert"

	"github.com/circleci-functions/setup-postgres/pgversion"
)

func TestTarget(t *testing.T) {
	tests := []struct {
		goos, goarch string
		musl         bool
		want         string
	}{
		{"linux", "amd64", false, "x86_64-unknown-linux-gnu"},
		{"linux", "arm64", true, "aarch64-unknown-linux-musl"},
		{"darwin", "arm64", false, "aarch64-apple-darwin"},
		{"darwin", "amd64", false, "x86_64-apple-darwin"},
		{"windows", "amd64", false, "x86_64-pc-windows-msvc"},
	}
	for _, tt := range tests {
		got, err := Target(tt.goos, tt.goarch, tt.musl)
		assert.NilError(t, err)
		assert.Equal(t, got, tt.want)
	}

	_, err := Target("linux", "s390x", false)
	assert.ErrorContains(t, err, "not available for linux/s390x")
	_, err = Target("freebsd", "amd64", false)
	assert.ErrorContains(t, err, "not available for freebsd/amd64")
}

type entry struct {
	name, body, link string
	dir              bool
}

func tarball(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o755}
		switch {
		case e.dir:
			hdr.Typeflag = tar.TypeDir
		case e.link != "":
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = e.link
		default:
			hdr.Typeflag = tar.TypeReg
			hdr.Size = int64(len(e.body))
		}
		assert.NilError(t, tw.WriteHeader(hdr))
		if hdr.Typeflag == tar.TypeReg {
			_, err := tw.Write([]byte(e.body))
			assert.NilError(t, err)
		}
	}
	assert.NilError(t, tw.Close())
	assert.NilError(t, gz.Close())
	return buf.Bytes()
}

// release serves archive as b's asset, with checksum as its .sha256 (the
// archive's real digest when empty), and counts the archive downloads.
func release(t *testing.T, archive []byte, checksum string) (Build, *int) {
	t.Helper()
	if checksum == "" {
		sum := sha256.Sum256(archive)
		checksum = hex.EncodeToString(sum[:])
	}
	b := Build{Version: pgversion.Version{Major: 17, Minor: 6, Build: 0}, Target: "x86_64-unknown-linux-gnu"}
	downloads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/o/r/releases/download/17.6.0/" + b.name() + ".tar.gz":
			downloads++
			_, _ = w.Write(archive)
		case "/o/r/releases/download/17.6.0/" + b.name() + ".tar.gz.sha256":
			_, _ = w.Write([]byte(checksum + "  " + b.name() + ".tar.gz\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	b.RepoURL = srv.URL + "/o/r"
	return b, &downloads
}

const top = "postgresql-17.6.0-x86_64-unknown-linux-gnu/"

func TestInstall(t *testing.T) {
	b, _ := release(t, tarball(t,
		entry{name: top, dir: true},
		entry{name: top + "bin/psql", body: "psql"},
		entry{name: top + "lib/libpq.so.5", body: "libpq"},
		entry{name: top + "lib/libpq.so", link: "libpq.so.5"},
	), "")
	dir := t.TempDir()

	assert.NilError(t, Install(t.Context(), b, dir))

	assert.Assert(t, b.Installed(dir))
	got, err := os.ReadFile(filepath.Join(b.BinDir(dir), "psql"))
	assert.NilError(t, err)
	assert.Equal(t, string(got), "psql")
	if runtime.GOOS != "windows" {
		link, err := os.Readlink(filepath.Join(b.Dir(dir), "lib", "libpq.so"))
		assert.NilError(t, err)
		assert.Equal(t, link, "libpq.so.5")
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, "*"))
	assert.NilError(t, err)
	assert.DeepEqual(t, leftovers, []string{b.Dir(dir)})
}

func TestInstall_RejectsAChecksumMismatch(t *testing.T) {
	b, _ := release(t, tarball(t, entry{name: top + "bin/psql", body: "psql"}), strings.Repeat("0", 64))
	dir := t.TempDir()

	err := Install(t.Context(), b, dir)
	assert.ErrorContains(t, err, "sha256 is")
	assert.Assert(t, !b.Installed(dir))
}

func TestInstall_RejectsEntriesOutsideTheArchive(t *testing.T) {
	for name, e := range map[string]entry{
		"path": {name: top + "../escape", body: "x"},
		"link": {name: top + "lib/evil", link: "../../../etc/passwd"},
	} {
		t.Run(name, func(t *testing.T) {
			b, _ := release(t, tarball(t, e), "")
			dir := t.TempDir()
			err := Install(t.Context(), b, dir)
			assert.ErrorContains(t, err, "outside the archive")
			assert.Assert(t, !b.Installed(dir))
		})
	}
}

func TestInstall_MissingBuild(t *testing.T) {
	b, _ := release(t, nil, "")
	b.Version.Minor = 99
	err := Install(t.Context(), b, t.TempDir())
	assert.ErrorContains(t, err, "404")
}

func TestEnsureCached_RestoresWhatItSaved(t *testing.T) {
	b, downloads := release(t, tarball(t, entry{name: top + "bin/psql", body: "psql"}), "")
	s := sdktest.NewSandbox(t)
	opts := CachedOptions{InstallDir: s.InstallDir, CacheNonce: s.CacheKeyNonce}

	assert.NilError(t, EnsureCached(t.Context(), s.Client, b, opts))
	assert.Equal(t, *downloads, 1)

	// Already unpacked: nothing to fetch.
	assert.NilError(t, EnsureCached(t.Context(), s.Client, b, opts))
	assert.Equal(t, *downloads, 1)

	// A fresh executor: the cache has it.
	assert.NilError(t, os.RemoveAll(s.InstallDir))
	assert.NilError(t, EnsureCached(t.Context(), s.Client, b, opts))
	assert.Equal(t, *downloads, 1)
	assert.Assert(t, b.Installed(s.InstallDir))
}

func TestEnsureCached_NoCache(t *testing.T) {
	b, downloads := release(t, tarball(t, entry{name: top + "bin/psql", body: "psql"}), "")
	s := sdktest.NewSandbox(t)
	opts := CachedOptions{InstallDir: s.InstallDir, NoCache: true, CacheNonce: s.CacheKeyNonce}

	assert.NilError(t, EnsureCached(t.Context(), s.Client, b, opts))
	assert.NilError(t, os.RemoveAll(s.InstallDir))
	assert.NilError(t, EnsureCached(t.Context(), s.Client, b, opts))
	assert.Equal(t, *downloads, 2)
	assert.Equal(t, len(s.Cache.SavedKeys()), 0)
}
