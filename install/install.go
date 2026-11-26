// Package install downloads, verifies and unpacks a PostgreSQL build.
package install

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/circleci-functions/toolkit/archive"
	"github.com/circleci-functions/toolkit/download"
	"github.com/circleci-functions/toolkit/sdk"

	"github.com/circleci-functions/setup-postgres/musl"
	"github.com/circleci-functions/setup-postgres/pgversion"
)

// DefaultRepoURL publishes PostgreSQL builds for every platform this function
// supports, each with a .sha256 beside it.
const DefaultRepoURL = "https://github.com/theseus-rs/postgresql-binaries"

// completeMarker is written once a build is fully unpacked, so a half-finished
// unpack is never mistaken for an install.
// Its name changes with cacheKey's version, for the same reason.
const completeMarker = ".setup-postgres-complete-v2"

// Target returns the build's platform name (a Rust target triple). On Linux
// it is always the musl build: the glibc ones need a newer glibc than many
// images have, while the musl one runs anywhere once it has its loader (see
// package musl).
func Target(goos, goarch string) (string, error) {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
	if arch == "" {
		return "", fmt.Errorf("PostgreSQL builds are not available for %s/%s; supported: amd64 and arm64 on linux, darwin and windows", goos, goarch)
	}
	switch goos {
	case "linux":
		return arch + "-unknown-linux-musl", nil
	case "darwin":
		return arch + "-apple-darwin", nil
	case "windows":
		return arch + "-pc-windows-msvc", nil
	}
	return "", fmt.Errorf("PostgreSQL builds are not available for %s/%s; supported: amd64 and arm64 on linux, darwin and windows", goos, goarch)
}

// HostTarget is Target for the running machine.
func HostTarget() (string, error) {
	return Target(runtime.GOOS, runtime.GOARCH)
}

// Build is one PostgreSQL build for one platform.
type Build struct {
	Version pgversion.Version
	Target  string
	RepoURL string
}

func (b Build) name() string {
	return fmt.Sprintf("postgresql-%s-%s", b.Version.Tag(), b.Target)
}

// URL is where the build's archive is published.
func (b Build) URL() string {
	return fmt.Sprintf("%s/releases/download/%s/%s.tar.gz", strings.TrimSuffix(b.RepoURL, "/"), b.Version.Tag(), b.name())
}

// Dir is where the build is unpacked under installDir.
func (b Build) Dir(installDir string) string {
	return filepath.Join(installDir, b.name())
}

// BinDir holds the build's executables once unpacked under installDir.
func (b Build) BinDir(installDir string) string {
	return filepath.Join(b.Dir(installDir), "bin")
}

// muslArch is the musl architecture name for a Linux build, and "" for
// any other.
func (b Build) muslArch() string {
	arch, ok := strings.CutSuffix(b.Target, "-unknown-linux-musl")
	if !ok {
		return ""
	}
	return arch
}

// loaderPath is where a Linux build keeps its copy of the musl loader, so the
// job cache carries it along with the rest.
func (b Build) loaderPath(dir string) string {
	return filepath.Join(dir, "musl", "ld-musl-"+b.muslArch()+".so.1")
}

// Installed reports whether the build is fully unpacked under installDir.
func (b Build) Installed(installDir string) bool {
	_, err := os.Stat(filepath.Join(b.Dir(installDir), completeMarker))
	return err == nil
}

// CachedOptions configures EnsureCached.
type CachedOptions struct {
	InstallDir string
	NoCache    bool
	// CacheNonce partitions the cache. Only tests set it, so a run cannot
	// restore an earlier run's build.
	CacheNonce string
}

// EnsureCached makes the build available under InstallDir: as already
// unpacked, restored from the job cache, or downloaded (and then saved to the
// cache). A cache failure never fails the install.
func EnsureCached(ctx context.Context, client *sdk.Client, b Build, opts CachedOptions) error {
	if b.Installed(opts.InstallDir) {
		fmt.Fprintf(os.Stderr, "setup-postgres: PostgreSQL %s already installed at %s\n", b.Version.PostgreSQL(), b.Dir(opts.InstallDir))
		return activate(b, opts.InstallDir)
	}
	key := cacheKey(b, opts.CacheNonce)
	if !opts.NoCache {
		_, err := client.RestoreCache(ctx, []string{key}, sdk.WithStepName("Restoring PostgreSQL cache"))
		sdk.LogCacheErr("restore", err)
		if err == nil && b.Installed(opts.InstallDir) {
			fmt.Fprintf(os.Stderr, "setup-postgres: PostgreSQL %s restored from cache\n", b.Version.PostgreSQL())
			return activate(b, opts.InstallDir)
		}
	}

	if err := Install(ctx, b, opts.InstallDir); err != nil {
		return err
	}
	if !opts.NoCache {
		sdk.LogCacheErr("save", client.SaveCache(ctx, key, []string{b.Dir(opts.InstallDir)},
			sdk.WithStepName("Saving PostgreSQL cache")))
	}
	return activate(b, opts.InstallDir)
}

// activate does what an unpacked build needs on each machine before it runs:
// for Linux, putting its musl loader where its executables look for it.
func activate(b Build, installDir string) error {
	if b.muslArch() == "" {
		return nil
	}
	// A cache restore recreates the tree with whatever umask it ran under.
	if err := makeReadable(installDir, b.Dir(installDir)); err != nil {
		return err
	}
	return musl.Install(b.loaderPath(b.Dir(installDir)), b.muslArch())
}

// makeReadable lets other users enter installDir and read the build in it,
// adding permission bits and never removing any: as root, the server runs as
// a user of its own.
func makeReadable(installDir, buildDir string) error {
	if err := addPerm(installDir, 0o055); err != nil {
		return err
	}
	return filepath.WalkDir(buildDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return addPerm(path, 0o055)
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			bits := os.FileMode(0o044)
			if info.Mode().Perm()&0o100 != 0 {
				bits |= 0o011
			}
			return addPerm(path, bits)
		}
		return nil
	})
}

func addPerm(path string, bits os.FileMode) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&bits == bits {
		return nil
	}
	return os.Chmod(path, info.Mode().Perm()|bits)
}

// cacheKey names the cache entry for b. The version changes whenever what's
// unpacked changes, so an older, different tree is never restored: v2 holds
// the hard links v1 left out.
func cacheKey(b Build, nonce string) string {
	key := fmt.Sprintf("setup-postgres-v2-%s-%s", sdk.OSArch(), b.name())
	if nonce != "" {
		key += "-" + nonce
	}
	return key
}

// Install downloads b, checks it against the .sha256 published beside it, and
// unpacks it to b.Dir(installDir).
func Install(ctx context.Context, b Build, installDir string) error {
	fmt.Fprintf(os.Stderr, "setup-postgres: downloading %s\n", b.URL())
	if err := makeInstallDir(installDir); err != nil {
		return err
	}
	want, err := fetchChecksum(ctx, b.URL()+".sha256")
	if err != nil {
		return err
	}

	// A directory of its own, so whatever the downloader lays out under it
	// goes when the install is done.
	tmp, err := os.MkdirTemp(installDir, ".download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	dl, err := download.NewDownloader(ctx, 30*time.Minute, tmp)
	if err != nil {
		return fmt.Errorf("create downloader: %w", err)
	}
	archivePath, err := dl.Download(ctx, b.URL(), 0o600)
	if err != nil {
		return fmt.Errorf("download %s: %w", b.URL(), err)
	}

	if err := verifySHA256(archivePath, want); err != nil {
		return fmt.Errorf("verify %s: %w", b.URL(), err)
	}

	dest := b.Dir(installDir)
	staging := dest + ".partial"
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	if err := extract(archivePath, staging, b.name()+"/"); err != nil {
		_ = os.RemoveAll(staging)
		return fmt.Errorf("unpack %s: %w", b.URL(), err)
	}
	if err := prepareMusl(ctx, b, staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	if err := os.WriteFile(filepath.Join(staging, completeMarker), nil, 0o600); err != nil {
		return err
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	return os.Rename(staging, dest)
}

// prepareMusl gives a Linux build unpacked in dir its own musl loader, and
// points its executables at the place activate will put it.
func prepareMusl(ctx context.Context, b Build, dir string) error {
	if b.muslArch() == "" {
		return nil
	}
	loader := b.loaderPath(dir)
	if err := os.MkdirAll(filepath.Dir(loader), 0o755); err != nil { //nolint:gosec // read by the server's user too
		return err
	}
	if err := fetchLoader(ctx, b.muslArch(), loader); err != nil {
		return err
	}
	n, err := musl.Patch(filepath.Join(dir, "bin"))
	if err != nil {
		return fmt.Errorf("point PostgreSQL at its musl loader: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("found no musl executables in %s", filepath.Join(dir, "bin"))
	}
	return nil
}

// fetchLoader is musl.Fetch, swapped out by tests that serve a fake build.
var fetchLoader = musl.Fetch

// makeInstallDir creates installDir readable by everyone, whatever the umask:
// as root, the server runs as a user of its own, which has to reach the
// build inside it. A directory that already exists is left as it is.
func makeInstallDir(installDir string) error {
	if _, err := os.Stat(installDir); err == nil {
		return nil
	}
	if err := os.MkdirAll(installDir, 0o755); err != nil { //nolint:gosec // see above
		return err
	}
	return os.Chmod(installDir, 0o755) //nolint:gosec // see above
}

// manifestURL is published beside every build that bundles the libraries
// it needs. Older builds, all of PostgreSQL 13 and early minors of 14, have
// none, and on Linux need OpenSSL and Kerberos built for musl, which only
// Alpine has.
func (b Build) manifestURL() string {
	return b.URL() + ".manifest.json"
}

// CheckSelfContained fails early, naming a version that would work, when a
// Linux build is one that needs libraries from the system. Other platforms'
// builds are always self-contained.
func CheckSelfContained(ctx context.Context, b Build, available []pgversion.Version) error {
	if b.muslArch() == "" {
		return nil
	}
	ok, err := exists(ctx, b.manifestURL())
	if err != nil || ok {
		return err
	}
	msg := fmt.Sprintf("PostgreSQL %s has no Linux build that runs without system libraries", b.Version.PostgreSQL())
	newest, rerr := pgversion.Resolve(strconv.Itoa(b.Version.Major), available)
	if rerr == nil && newest != b.Version {
		alt := b
		alt.Version = newest
		if ok, err := exists(ctx, alt.manifestURL()); err == nil && ok {
			return fmt.Errorf("%s; PostgreSQL %s does: set version to %q", msg, newest.PostgreSQL(), newest.PostgreSQL())
		}
	}
	return fmt.Errorf("%s; use a newer major version (14 or later)", msg)
}

// exists reports whether url answers a HEAD request with 200.
func exists(ctx context.Context, url string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("check %s: %w", url, err)
	}
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, fmt.Errorf("check %s: %s", url, resp.Status)
}

// hardLink makes target the same file as from, or a copy of it on a
// filesystem without hard links.
func hardLink(from, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil { //nolint:gosec // read by the server's user too
		return err
	}
	_ = os.Remove(target)
	if err := os.Link(from, target); err == nil {
		return nil
	}
	f, err := os.Open(from) //nolint:gosec // inside the archive, checked by the caller
	if err != nil {
		return fmt.Errorf("link %s: %w", target, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	return archive.WriteFile(target, f, info.Mode().Perm())
}

// fetchChecksum reads a sha256sum-style file: the hex digest, then the name.
func fetchChecksum(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch checksum: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch checksum: GET %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", fmt.Errorf("fetch checksum: %w", err)
	}
	fields := strings.Fields(string(body))
	if len(fields) == 0 || len(fields[0]) != sha256.Size*2 {
		return "", fmt.Errorf("fetch checksum: %s holds no sha256 digest", url)
	}
	return strings.ToLower(fields[0]), nil
}

func verifySHA256(path, want string) error {
	f, err := os.Open(path) //nolint:gosec // a path this package downloaded to
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("sha256 is %s, want %s", got, want)
	}
	return nil
}

// extract unpacks a .tar.gz into dest, dropping prefix (the archive's top
// directory) from every entry and refusing any that would land outside dest.
func extract(archivePath, dest, prefix string) error {
	f, err := os.Open(archivePath) //nolint:gosec // a path this package downloaded to
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := strings.CutPrefix(hdr.Name, prefix)
		if !ok || rel == "" {
			continue
		}
		if err := extractEntry(tr, hdr, dest, prefix, rel); err != nil {
			return err
		}
	}
}

// extractEntry writes one archive entry to dest/rel. prefix is the archive's
// top directory, which a hard link's target names too.
func extractEntry(r io.Reader, hdr *tar.Header, dest, prefix, rel string) error {
	root := filepath.Clean(dest) + string(os.PathSeparator)
	inside := func(p string) bool {
		return strings.HasPrefix(filepath.Clean(p)+string(os.PathSeparator), root)
	}
	target := filepath.Join(dest, filepath.FromSlash(rel)) //nolint:gosec // G305: checked by inside below
	if !inside(target) {
		return fmt.Errorf("entry %q is outside the archive", hdr.Name)
	}
	// Directories stay readable by others: as root, the server runs as a user
	// of its own, which has to load these files.
	switch hdr.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(target, 0o755) //nolint:gosec // see above
	case tar.TypeReg:
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil { //nolint:gosec // see above
			return err
		}
		return archive.WriteFile(target, r, os.FileMode(hdr.Mode).Perm())
	case tar.TypeSymlink:
		if filepath.IsAbs(hdr.Linkname) || !inside(filepath.Join(filepath.Dir(target), hdr.Linkname)) { //nolint:gosec // G305: this is the check
			return fmt.Errorf("link %q points outside the archive", hdr.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil { //nolint:gosec // see above
			return err
		}
		return os.Symlink(hdr.Linkname, target)
	case tar.TypeLink:
		// A hard link to a file earlier in the archive. The time zone data
		// is mostly these: Etc/UTC is UTC, Europe/London is GB-Eire.
		src, ok := strings.CutPrefix(hdr.Linkname, prefix)
		from := filepath.Join(dest, filepath.FromSlash(src)) //nolint:gosec // G305: checked by inside
		if !ok || !inside(from) {
			return fmt.Errorf("link %q points outside the archive", hdr.Name)
		}
		return hardLink(from, target)
	}
	return nil
}
