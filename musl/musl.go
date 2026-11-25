// Package musl lets the musl PostgreSQL build run on any Linux, whatever C
// library the image has.
//
// A musl executable names its dynamic loader by absolute path,
// /lib/ld-musl-<arch>.so.1, which only Alpine-like images have and only root
// could add. So the build's executables are pointed at a loader of our own in
// /tmp instead, which any user can write: a path no longer than the original,
// so the change fits in place. The loader is musl's own, taken from an Alpine
// release whose checksums are pinned here.
package musl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/circleci-functions/toolkit/download"
)

// Version is the musl release the loader comes from.
const Version = "1.2.5"

// Interp is where the patched executables look for their loader. It must be
// no longer than /lib/ld-musl-x86_64.so.1, the shortest original, and is
// versioned so another musl can never be mistaken for this one.
const Interp = "/tmp/setup-pg-musl-" + Version

// originalPrefix is how every musl executable's loader path starts.
const originalPrefix = "/lib/ld-musl-"

// source is an Alpine minirootfs holding the loader. Release tarballs stay
// published, unlike the package repository's, which drops old revisions.
type source struct {
	url, sha256, loader, loaderSHA256 string
}

var sources = map[string]source{
	"x86_64": {
		url:          "https://dl-cdn.alpinelinux.org/alpine/v3.22/releases/x86_64/alpine-minirootfs-3.22.8-x86_64.tar.gz",
		sha256:       "2d7f46af9b7e86ad64ebeba3fe9b75b62dd5b259e708afb2ab21268f627696e5",
		loader:       "lib/ld-musl-x86_64.so.1",
		loaderSHA256: "6600020aec4ea506e4310a4f48ce8a998e85885d90863bade0e7344dcb067552",
	},
	"aarch64": {
		url:          "https://dl-cdn.alpinelinux.org/alpine/v3.22/releases/aarch64/alpine-minirootfs-3.22.8-aarch64.tar.gz",
		sha256:       "36091efacd083c1cf5a8c837272530bff4fc72db1fbfdef559f52de0d890bca4",
		loader:       "lib/ld-musl-aarch64.so.1",
		loaderSHA256: "42fb025bc758b76e60e7b3b0fcdcfab93b6ba1694b363244c2e8e6f51847e28c",
	},
}

// Fetch downloads the loader for arch (x86_64 or aarch64) to dest, checking
// both the release tarball and the loader in it against their pinned digests.
func Fetch(ctx context.Context, arch, dest string) error {
	src, ok := sources[arch]
	if !ok {
		return fmt.Errorf("no musl loader for %s", arch)
	}
	url := src.url

	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".musl-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	dl, err := download.NewDownloader(ctx, 10*time.Minute, tmp)
	if err != nil {
		return fmt.Errorf("create downloader: %w", err)
	}
	archive, err := dl.Download(ctx, url, 0o600)
	if err != nil {
		return fmt.Errorf("download musl loader: %w", err)
	}
	if err := checkFile(archive, src.sha256); err != nil {
		return fmt.Errorf("verify %s: %w", url, err)
	}

	data, err := extractFile(archive, src.loader)
	if err != nil {
		return fmt.Errorf("read %s from %s: %w", src.loader, url, err)
	}
	if got := digest(data); got != src.loaderSHA256 {
		return fmt.Errorf("verify %s: sha256 is %s, want %s", src.loader, got, src.loaderSHA256)
	}
	return os.WriteFile(dest, data, 0o755) //nolint:gosec // an executable, run by the server's user too
}

// Install puts loader (a file Fetch wrote) at Interp, unless an identical
// copy is already there. It writes a temporary file and renames it, so a
// half-written loader is never visible.
func Install(loader, arch string) error {
	src, ok := sources[arch]
	if !ok {
		return fmt.Errorf("no musl loader for %s", arch)
	}
	if checkFile(Interp, src.loaderSHA256) == nil {
		return nil
	}
	data, err := os.ReadFile(loader) //nolint:gosec // a file this package wrote
	if err != nil {
		return err
	}
	if got := digest(data); got != src.loaderSHA256 {
		return fmt.Errorf("%s: sha256 is %s, want %s", loader, got, src.loaderSHA256)
	}
	f, err := os.CreateTemp(filepath.Dir(Interp), ".setup-pg-musl-")
	if err != nil {
		return fmt.Errorf("install the musl loader: %w", err)
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0o755); err != nil { //nolint:gosec // run by the server's user too
		return err
	}
	if err := os.Rename(f.Name(), Interp); err != nil {
		return fmt.Errorf("install the musl loader at %s: %w", Interp, err)
	}
	return nil
}

// Patch points every musl executable under dir at Interp, and returns how
// many it changed. Executables already pointing there are left alone.
func Patch(dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		changed, err := patchFile(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if changed {
			n++
		}
		return nil
	})
	return n, err
}

// patchFile rewrites the PT_INTERP string of one ELF file, padding with NULs
// to the segment's original size.
func patchFile(path string) (bool, error) {
	off, size, interp, err := interpOf(path)
	if err != nil || size == 0 || !strings.HasPrefix(interp, originalPrefix) {
		return false, err
	}
	if uint64(len(Interp)+1) > size {
		return false, fmt.Errorf("loader path %q does not fit in %d bytes", Interp, size)
	}
	buf := make([]byte, size)
	copy(buf, Interp)

	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0) //nolint:gosec // a file in the build this package unpacked
	if err != nil {
		// Unpacked read-only, as some builds ship their executables.
		if chErr := os.Chmod(path, info.Mode().Perm()|0o200); chErr != nil {
			return false, err
		}
		defer os.Chmod(path, info.Mode().Perm())                    //nolint:errcheck // best effort
		if f, err = os.OpenFile(path, os.O_WRONLY, 0); err != nil { //nolint:gosec // as above
			return false, err
		}
	}
	if _, err := f.WriteAt(buf, int64(off)); err != nil { //nolint:gosec // an ELF offset
		_ = f.Close()
		return false, err
	}
	return true, f.Close()
}

// interpOf returns where path's PT_INTERP segment is and what it says, or a
// zero size for a file that is not an ELF executable with one.
func interpOf(path string) (off, size uint64, interp string, err error) {
	f, err := elf.Open(path)
	if err != nil {
		var fe *elf.FormatError
		if errors.As(err, &fe) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, 0, "", nil
		}
		return 0, 0, "", err
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type != elf.PT_INTERP {
			continue
		}
		data := make([]byte, p.Filesz)
		if _, err := p.ReadAt(data, 0); err != nil {
			return 0, 0, "", err
		}
		return p.Off, p.Filesz, string(bytes.TrimRight(data, "\x00")), nil
	}
	return 0, 0, "", nil
}

func extractFile(archive, name string) ([]byte, error) {
	f, err := os.Open(archive) //nolint:gosec // a file this package downloaded
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("not found")
		}
		if err != nil {
			return nil, err
		}
		if strings.TrimPrefix(hdr.Name, "./") == name && hdr.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, 16<<20))
		}
	}
}

func checkFile(path, want string) error {
	data, err := os.ReadFile(path) //nolint:gosec // callers pass paths this package owns
	if err != nil {
		return err
	}
	if got := digest(data); got != want {
		return fmt.Errorf("sha256 is %s, want %s", got, want)
	}
	return nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
