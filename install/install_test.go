package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/circleci-functions/toolkit/sdk/sdktest"
	"gotest.tools/v3/assert"

	"github.com/circleci-functions/setup-postgres/musl"
	"github.com/circleci-functions/setup-postgres/pgversion"
)

func TestTarget(t *testing.T) {
	tests := []struct {
		goos, goarch string
		want         string
	}{
		{"linux", "amd64", "x86_64-unknown-linux-musl"},
		{"linux", "arm64", "aarch64-unknown-linux-musl"},
		{"darwin", "arm64", "aarch64-apple-darwin"},
		{"darwin", "amd64", "x86_64-apple-darwin"},
		{"windows", "amd64", "x86_64-pc-windows-msvc"},
	}
	for _, tt := range tests {
		got, err := Target(tt.goos, tt.goarch)
		assert.NilError(t, err)
		assert.Equal(t, got, tt.want)
	}

	_, err := Target("linux", "s390x")
	assert.ErrorContains(t, err, "not available for linux/s390x")
	_, err = Target("freebsd", "amd64")
	assert.ErrorContains(t, err, "not available for freebsd/amd64")
}

type entry struct {
	name, body, link string
	dir, hard        bool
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
		case e.hard:
			hdr.Typeflag = tar.TypeLink
			hdr.Linkname = e.link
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
	return releaseFor(t, "aarch64-apple-darwin", archive, checksum)
}

func releaseFor(t *testing.T, target string, archive []byte, checksum string) (Build, *int) {
	t.Helper()
	if checksum == "" {
		sum := sha256.Sum256(archive)
		checksum = hex.EncodeToString(sum[:])
	}
	b := Build{Version: pgversion.Version{Major: 17, Minor: 6, Build: 0}, Target: target}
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

const top = "postgresql-17.6.0-aarch64-apple-darwin/"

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

// elfWithInterp returns the start of a 64-bit ELF executable with a PT_INTERP
// segment, enough for debug/elf to read.
func elfWithInterp(t *testing.T, interp string) string {
	t.Helper()
	seg := append([]byte(interp), 0)
	var b bytes.Buffer
	b.Write([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	le := binary.LittleEndian
	for _, v := range []any{
		uint16(2), uint16(62), uint32(1), uint64(0), uint64(64), uint64(0), uint32(0),
		uint16(64), uint16(56), uint16(1), uint16(0), uint16(0), uint16(0),
		uint32(3), uint32(4), uint64(120), uint64(0), uint64(0), uint64(len(seg)), uint64(len(seg)), uint64(1),
	} {
		assert.NilError(t, binary.Write(&b, le, v))
	}
	b.Write(seg)
	return b.String()
}

func TestInstall_LinuxBuildGetsItsMuslLoader(t *testing.T) {
	const linuxTop = "postgresql-17.6.0-x86_64-unknown-linux-musl/"
	b, _ := releaseFor(t, "x86_64-unknown-linux-musl", tarball(t,
		entry{name: linuxTop + "bin/psql", body: elfWithInterp(t, "/lib/ld-musl-x86_64.so.1")},
	), "")
	var fetched string
	fetchLoader = func(_ context.Context, arch, dest string) error {
		fetched = arch
		return os.WriteFile(dest, []byte("loader"), 0o755)
	}
	t.Cleanup(func() { fetchLoader = musl.Fetch })
	dir := t.TempDir()

	assert.NilError(t, Install(t.Context(), b, dir))

	assert.Equal(t, fetched, "x86_64")
	got, err := os.ReadFile(filepath.Join(b.Dir(dir), "musl", "ld-musl-x86_64.so.1"))
	assert.NilError(t, err)
	assert.Equal(t, string(got), "loader")
	f, err := elf.Open(filepath.Join(b.BinDir(dir), "psql"))
	assert.NilError(t, err)
	defer f.Close()
	interp := make([]byte, f.Progs[0].Filesz)
	_, err = f.Progs[0].ReadAt(interp, 0)
	assert.NilError(t, err)
	assert.Equal(t, string(bytes.TrimRight(interp, "\x00")), musl.Interp)
}

func TestInstall_LinuxBuildFailsWithoutItsLoader(t *testing.T) {
	const linuxTop = "postgresql-17.6.0-x86_64-unknown-linux-musl/"
	b, _ := releaseFor(t, "x86_64-unknown-linux-musl", tarball(t,
		entry{name: linuxTop + "bin/psql", body: elfWithInterp(t, "/lib/ld-musl-x86_64.so.1")},
	), "")
	fetchLoader = func(context.Context, string, string) error { return errors.New("offline") }
	t.Cleanup(func() { fetchLoader = musl.Fetch })
	dir := t.TempDir()

	assert.ErrorContains(t, Install(t.Context(), b, dir), "offline")
	assert.Assert(t, !b.Installed(dir))
}

// manifests serves a .manifest.json for the given tags' Linux builds only.
func manifests(t *testing.T, tags ...string) string {
	t.Helper()
	have := map[string]bool{}
	for _, tag := range tags {
		have["/o/r/releases/download/"+tag+"/postgresql-"+tag+"-x86_64-unknown-linux-musl.tar.gz.manifest.json"] = true
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, r.Method, http.MethodHead)
		if !have[r.URL.Path] {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/o/r"
}

func TestCheckSelfContained(t *testing.T) {
	available := []pgversion.Version{{Major: 13, Minor: 5, Build: 3}, {Major: 13, Minor: 23, Build: 0}, {Major: 14, Minor: 10, Build: 3}, {Major: 14, Minor: 25, Build: 0}, {Major: 17, Minor: 6, Build: 1}}
	repo := manifests(t, "14.25.0", "17.6.1")
	linux := func(v pgversion.Version) Build {
		return Build{Version: v, Target: "x86_64-unknown-linux-musl", RepoURL: repo}
	}

	assert.NilError(t, CheckSelfContained(t.Context(), linux(pgversion.Version{Major: 17, Minor: 6, Build: 1}), available))

	err := CheckSelfContained(t.Context(), linux(pgversion.Version{Major: 14, Minor: 10, Build: 3}), available)
	assert.ErrorContains(t, err, `PostgreSQL 14.10 has no Linux build that runs without system libraries; PostgreSQL 14.25 does: set version to "14.25"`)

	err = CheckSelfContained(t.Context(), linux(pgversion.Version{Major: 13, Minor: 5, Build: 3}), available)
	assert.ErrorContains(t, err, "PostgreSQL 13.5 has no Linux build that runs without system libraries; use a newer major version (14 or later)")

	// Other platforms are not checked at all.
	mac := Build{Version: pgversion.Version{Major: 13, Minor: 5, Build: 3}, Target: "aarch64-apple-darwin", RepoURL: "http://127.0.0.1:1/o/r"}
	assert.NilError(t, CheckSelfContained(t.Context(), mac, available))
}

func TestInstall_HardLinks(t *testing.T) {
	b, _ := release(t, tarball(t,
		entry{name: top + "share/timezone/UTC", body: "TZif"},
		entry{name: top + "share/timezone/Etc/UTC", link: top + "share/timezone/UTC", hard: true},
	), "")
	dir := t.TempDir()

	assert.NilError(t, Install(t.Context(), b, dir))

	got, err := os.ReadFile(filepath.Join(b.Dir(dir), "share", "timezone", "Etc", "UTC"))
	assert.NilError(t, err)
	assert.Equal(t, string(got), "TZif")
}

func TestInstall_RejectsAHardLinkOutsideTheArchive(t *testing.T) {
	for name, target := range map[string]string{
		"other top dir": "elsewhere/etc/passwd",
		"climbs out":    top + "../../etc/passwd",
	} {
		t.Run(name, func(t *testing.T) {
			b, _ := release(t, tarball(t, entry{name: top + "share/x", link: target, hard: true}), "")
			err := Install(t.Context(), b, t.TempDir())
			assert.ErrorContains(t, err, "outside the archive")
		})
	}
}
