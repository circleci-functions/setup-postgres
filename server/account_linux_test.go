package server

import (
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

func TestAddToFiles(t *testing.T) {
	dir := t.TempDir()
	passwd := filepath.Join(dir, "passwd")
	group := filepath.Join(dir, "group")
	assert.NilError(t, os.WriteFile(passwd, []byte("root:x:0:0:root:/root:/bin/sh\nnobody:x:999:999::/:/bin/false"), 0o600))
	assert.NilError(t, os.WriteFile(group, []byte("root:x:0:\nsystemd:x:998:\n"), 0o600))

	assert.NilError(t, addToFiles(passwd, group))

	got, err := os.ReadFile(passwd)
	assert.NilError(t, err)
	assert.Equal(t, string(got), "root:x:0:0:root:/root:/bin/sh\nnobody:x:999:999::/:/bin/false\npostgres:x:997:997:PostgreSQL:/nonexistent:/bin/false\n")
	got, err = os.ReadFile(group)
	assert.NilError(t, err)
	assert.Equal(t, string(got), "root:x:0:\nsystemd:x:998:\npostgres:x:997:\n")
}
