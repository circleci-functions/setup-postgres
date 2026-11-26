// Package extensions makes extensions available to CREATE EXTENSION in a
// PostgreSQL build, beyond the contrib ones every build ships.
//
// pg_partman is bundled here, built from upstream releases the way its
// Makefile builds it with NO_BGW=1: SQL only, so it works on every platform
// (see `task update-pg-partman`). Its optional background worker is left out;
// run its maintenance from a step instead. More than one version is bundled,
// because 5.0 changed its API: code written for 4.x needs 4.x.
package extensions

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// bundled holds <name>/<version>/ for each bundled version.
//
//go:embed pg_partman/*/*.control pg_partman/*/*.sql
var bundled embed.FS

// minMajor is the oldest PostgreSQL each bundled major version supports.
var minMajor = map[string]map[int]int{"pg_partman": {4: 11, 5: 14}}

// unsupported says why an extension people ask for isn't here.
var unsupported = map[string]string{
	"pg_cron": "it has to be compiled for each PostgreSQL version and platform",
	"postgis": "it has to be compiled for each PostgreSQL version and platform, with its libraries",
	"vector":  "it has to be compiled for each PostgreSQL version and platform",
}

// Bundled lists the extensions this package can add, with their versions,
// newest first.
func Bundled() map[string][]string {
	out := map[string][]string{}
	for name := range minMajor {
		out[name] = versions(name)
	}
	return out
}

// Install makes each of specs available in the build at buildDir, PostgreSQL
// major version major. A spec is a name, or name@version for a bundled one,
// where version may be a prefix ("4", "4.7"); without one the newest bundled
// version is used. A contrib extension the build already has needs nothing.
func Install(buildDir string, major int, specs []string) error {
	dir, err := extensionDir(buildDir)
	if err != nil {
		return err
	}
	for _, spec := range specs {
		name, want, hasVersion := strings.Cut(spec, "@")
		if !hasVersion {
			if _, err := os.Stat(filepath.Join(dir, name+".control")); err == nil {
				continue
			}
		}
		if err := installBundled(dir, major, name, want); err != nil {
			return err
		}
	}
	return nil
}

func installBundled(dir string, pgMajor int, name, want string) error {
	all := versions(name)
	if len(all) == 0 {
		if why, ok := unsupported[name]; ok {
			return fmt.Errorf("extension %q isn't supported yet: %s", name, why)
		}
		return fmt.Errorf("extension %q isn't available: setup-postgres provides PostgreSQL's contrib extensions and %s",
			name, describe())
	}
	version, ok := pick(all, want)
	if !ok {
		return fmt.Errorf("extension %s has no bundled version %q; bundled: %s", name, want, strings.Join(all, ", "))
	}
	extMajor, _ := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	if pgMajor < minMajor[name][extMajor] {
		return fmt.Errorf("extension %s %s needs PostgreSQL %d or later", name, version, minMajor[name][extMajor])
	}

	files, err := fs.Glob(bundled, name+"/"+version+"/*")
	if err != nil {
		return err
	}
	for _, f := range files {
		data, err := bundled.ReadFile(f)
		if err != nil {
			return err
		}
		//nolint:gosec // read by the server, which may run as a user of its own
		if err := os.WriteFile(filepath.Join(dir, path.Base(f)), data, 0o644); err != nil {
			return fmt.Errorf("install extension %s %s: %w", name, version, err)
		}
	}
	return nil
}

// versions lists name's bundled versions, newest first.
func versions(name string) []string {
	entries, err := fs.ReadDir(bundled, name)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	slices.SortFunc(out, func(a, b string) int { return compare(b, a) })
	return out
}

// pick returns the newest of all (newest first) that want is a prefix of,
// component by component: "4" matches 4.7.4, "4.7" matches 4.7.4, "4.1" does
// not match 4.12.0.
func pick(all []string, want string) (string, bool) {
	if want == "" {
		return all[0], true
	}
	for _, v := range all {
		if v == want || strings.HasPrefix(v, want+".") {
			return v, true
		}
	}
	return "", false
}

// compare orders dotted numeric versions.
func compare(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, _ := strconv.Atoi(as[i])
		y, _ := strconv.Atoi(bs[i])
		if x != y {
			return x - y
		}
	}
	return len(as) - len(bs)
}

// describe names the bundled extensions and their versions for an error.
func describe() string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(minMajor)) {
		parts = append(parts, fmt.Sprintf("%s (%s)", name, strings.Join(versions(name), ", ")))
	}
	return strings.Join(parts, ", ")
}

// extensionDir finds where the build keeps its extensions: beside plpgsql's,
// which every build has.
func extensionDir(buildDir string) (string, error) {
	var found string
	err := filepath.WalkDir(buildDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == "plpgsql.control" {
			found = filepath.Dir(p)
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", errors.New("no extension directory in " + buildDir)
	}
	return found, nil
}
