// Package extensions makes extensions available to CREATE EXTENSION in a
// PostgreSQL build, beyond the contrib ones every build ships.
//
// pg_partman is bundled here, built from an upstream release the way its
// Makefile builds it with NO_BGW=1: SQL only, so it works on every platform
// (see `task update-pg-partman`). Its optional background worker is left out;
// run its maintenance from a step instead.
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
	"strings"
)

//go:embed pg_partman/*.control pg_partman/*.sql
var bundled embed.FS

// minMajor is the oldest PostgreSQL each bundled extension supports.
var minMajor = map[string]int{"pg_partman": 14}

// unsupported says why an extension people ask for isn't here.
var unsupported = map[string]string{
	"pg_cron": "it has to be compiled for each PostgreSQL version and platform",
	"postgis": "it has to be compiled for each PostgreSQL version and platform, with its libraries",
	"vector":  "it has to be compiled for each PostgreSQL version and platform",
}

// Bundled lists the extensions this package can add.
func Bundled() []string {
	return slices.Sorted(maps.Keys(minMajor))
}

// Install makes each of names available in the build at buildDir, PostgreSQL
// major version major. A contrib extension the build already has needs
// nothing; a bundled one is copied in.
func Install(buildDir string, major int, names []string) error {
	dir, err := extensionDir(buildDir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name+".control")); err == nil {
			continue
		}
		if err := installBundled(dir, major, name); err != nil {
			return err
		}
	}
	return nil
}

func installBundled(dir string, major int, name string) error {
	files, err := fs.Glob(bundled, name+"/*")
	if err != nil || len(files) == 0 {
		msg := fmt.Sprintf("extension %q isn't available: setup-postgres provides PostgreSQL's contrib extensions and %s",
			name, strings.Join(Bundled(), ", "))
		if why, ok := unsupported[name]; ok {
			msg = fmt.Sprintf("extension %q isn't supported yet: %s", name, why)
		}
		return errors.New(msg)
	}
	if major < minMajor[name] {
		return fmt.Errorf("extension %q needs PostgreSQL %d or later", name, minMajor[name])
	}
	for _, f := range files {
		data, err := bundled.ReadFile(f)
		if err != nil {
			return err
		}
		//nolint:gosec // read by the server, which may run as a user of its own
		if err := os.WriteFile(filepath.Join(dir, path.Base(f)), data, 0o644); err != nil {
			return fmt.Errorf("install extension %q: %w", name, err)
		}
	}
	return nil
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
		return "", fmt.Errorf("no extension directory in %s", buildDir)
	}
	return found, nil
}
