package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gotest.tools/v3/assert"
)

func TestParseTimeout(t *testing.T) {
	for in, want := range map[string]time.Duration{"60s": time.Minute, "2m": 2 * time.Minute, "90": 90 * time.Second, " 5s ": 5 * time.Second} {
		got, err := parseTimeout(in)
		assert.NilError(t, err, in)
		assert.Equal(t, got, want, in)
	}
	for _, in := range []string{"", "soon", "0", "-5s"} {
		_, err := parseTimeout(in)
		assert.ErrorContains(t, err, "is not a duration", in)
	}
}

func TestSplitList(t *testing.T) {
	assert.DeepEqual(t, splitList(""), []string(nil))
	assert.DeepEqual(t, splitList("a.sql, b.sql"), []string{"a.sql", "b.sql"})
	assert.DeepEqual(t, splitList("a.sql\r\nb.sql\n\n"), []string{"a.sql", "b.sql"})
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	assert.Equal(t, expandHome("~/.cache/setup-postgres"), filepath.Join(home, ".cache", "setup-postgres"))
	assert.Equal(t, expandHome("~"), home)
	assert.Equal(t, expandHome("~someone/x"), "~someone/x")
	assert.Equal(t, expandHome("/opt/x"), "/opt/x")
}
