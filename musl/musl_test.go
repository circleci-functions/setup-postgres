package musl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

// fakeELF returns a minimal 64-bit little-endian ELF executable whose
// PT_INTERP segment holds interp, NUL-terminated.
func fakeELF(t *testing.T, interp string) []byte {
	t.Helper()
	const ehsize, phsize = 64, 56
	seg := append([]byte(interp), 0)
	var b bytes.Buffer
	b.Write([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0})
	b.Write(make([]byte, 8))
	le := binary.LittleEndian
	w := func(v any) { assert.NilError(t, binary.Write(&b, le, v)) }
	w(uint16(2))  // e_type: ET_EXEC
	w(uint16(62)) // e_machine: x86-64
	w(uint32(1))  // e_version
	w(uint64(0))  // e_entry
	w(uint64(ehsize))
	w(uint64(0)) // e_shoff
	w(uint32(0)) // e_flags
	w(uint16(ehsize))
	w(uint16(phsize))
	w(uint16(1)) // e_phnum
	w(uint16(0)) // e_shentsize
	w(uint16(0)) // e_shnum
	w(uint16(0)) // e_shstrndx
	w(uint32(3)) // p_type: PT_INTERP
	w(uint32(4)) // p_flags
	w(uint64(ehsize + phsize))
	w(uint64(0))
	w(uint64(0))
	w(uint64(len(seg)))
	w(uint64(len(seg)))
	w(uint64(1))
	b.Write(seg)
	return b.Bytes()
}

func readInterp(t *testing.T, path string) string {
	t.Helper()
	_, _, interp, err := interpOf(path)
	assert.NilError(t, err)
	return interp
}

func TestPatch(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		assert.NilError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		assert.NilError(t, os.WriteFile(p, data, mode))
		return p
	}
	psql := write("bin/psql", fakeELF(t, "/lib/ld-musl-x86_64.so.1"), 0o755)
	readOnly := write("bin/initdb", fakeELF(t, "/lib/ld-musl-aarch64.so.1"), 0o555)
	glibc := write("bin/other", fakeELF(t, "/lib64/ld-linux-x86-64.so.2"), 0o755)
	script := write("bin/pg_config.sh", []byte("#!/bin/sh\n"), 0o755)
	write("lib/libpq.so", []byte("\x7fELF but truncated"), 0o644)

	n, err := Patch(dir)
	assert.NilError(t, err)
	assert.Equal(t, n, 2)

	assert.Equal(t, readInterp(t, psql), Interp)
	assert.Equal(t, readInterp(t, readOnly), Interp)
	assert.Equal(t, readInterp(t, glibc), "/lib64/ld-linux-x86-64.so.2")
	info, err := os.Stat(readOnly)
	assert.NilError(t, err)
	assert.Equal(t, info.Mode().Perm(), os.FileMode(0o555))
	got, err := os.ReadFile(script)
	assert.NilError(t, err)
	assert.Equal(t, string(got), "#!/bin/sh\n")

	// Patching again changes nothing.
	n, err = Patch(dir)
	assert.NilError(t, err)
	assert.Equal(t, n, 0)
}

func TestPatch_PathTooLong(t *testing.T) {
	p := filepath.Join(t.TempDir(), "psql")
	assert.NilError(t, os.WriteFile(p, fakeELF(t, "/lib/ld-musl-x.so"), 0o755))
	_, err := Patch(filepath.Dir(p))
	assert.ErrorContains(t, err, "does not fit")
}

func TestInterpFitsEveryOriginal(t *testing.T) {
	for arch := range sources {
		assert.Assert(t, len(Interp) <= len(originalPrefix+arch+".so.1"), arch)
	}
}

func rootfs(t *testing.T, loader []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range []struct {
		name string
		data []byte
	}{{"./etc/os-release", []byte("ID=alpine\n")}, {"./lib/ld-musl-test.so.1", loader}} {
		assert.NilError(t, tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.data)), Typeflag: tar.TypeReg}))
		_, err := tw.Write(e.data)
		assert.NilError(t, err)
	}
	assert.NilError(t, tw.Close())
	assert.NilError(t, gz.Close())
	return buf.Bytes()
}

// withSource registers a fake architecture serving tarball.
func withSource(t *testing.T, tarball, loader []byte) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(tarball)
	}))
	t.Cleanup(srv.Close)
	sources["test"] = source{url: srv.URL + "/alpine-minirootfs-test.tar.gz", sha256: digest(tarball), loader: "lib/ld-musl-test.so.1", loaderSHA256: digest(loader)}
	t.Cleanup(func() { delete(sources, "test") })
}

func TestFetch(t *testing.T) {
	loader := []byte("the loader")
	withSource(t, rootfs(t, loader), loader)
	dest := filepath.Join(t.TempDir(), "ld-musl")

	assert.NilError(t, Fetch(t.Context(), "test", dest))

	got, err := os.ReadFile(dest)
	assert.NilError(t, err)
	assert.DeepEqual(t, got, loader)
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(dest), "*"))
	assert.NilError(t, err)
	assert.DeepEqual(t, leftovers, []string{dest})
}

func TestFetch_RejectsAnUnpinnedTarball(t *testing.T) {
	loader := []byte("the loader")
	withSource(t, rootfs(t, loader), loader)
	s := sources["test"]
	s.sha256 = digest([]byte("something else"))
	sources["test"] = s

	err := Fetch(t.Context(), "test", filepath.Join(t.TempDir(), "ld-musl"))
	assert.ErrorContains(t, err, "sha256 is")
}

func TestFetch_RejectsAnUnpinnedLoader(t *testing.T) {
	withSource(t, rootfs(t, []byte("tampered")), []byte("the loader"))
	err := Fetch(t.Context(), "test", filepath.Join(t.TempDir(), "ld-musl"))
	assert.ErrorContains(t, err, "verify lib/ld-musl-test.so.1")
}

func TestFetch_UnknownArch(t *testing.T) {
	assert.ErrorContains(t, Fetch(t.Context(), "riscv64", t.TempDir()), "no musl loader for riscv64")
}
