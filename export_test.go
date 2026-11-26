package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

// laterStep sources bashEnv in a fresh bash, as a later step's shell does,
// with env as the step's own environment, and prints name.
func laterStep(t *testing.T, bashEnv string, env []string, name string) string {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	cmd := exec.CommandContext(t.Context(), bash, "-c", `printf %s "${`+name+`-<unset>}"`)
	cmd.Env = append([]string{"BASH_ENV=" + bashEnv, "PATH=" + os.Getenv("PATH")}, env...)
	out, err := cmd.CombinedOutput()
	assert.NilError(t, err, "%s", out)
	return string(out)
}

func TestExportUnlessSet(t *testing.T) {
	bashEnv := filepath.Join(t.TempDir(), "bash_env")
	assert.NilError(t, os.WriteFile(bashEnv, []byte("export EARLIER=1"), 0o600))
	t.Setenv("BASH_ENV", bashEnv)
	t.Setenv("JOB_URL", "jdbc:postgresql://localhost/job")

	kept, err := exportUnlessSet(map[string]string{
		"DATABASE_URL": "postgresql://u:it's@127.0.0.1:5432/db",
		"JOB_URL":      "postgresql://ours",
	})
	assert.NilError(t, err)
	assert.DeepEqual(t, kept, []string{"JOB_URL"})

	// Unset: a later step gets ours, quotes and all.
	assert.Equal(t, laterStep(t, bashEnv, nil, "DATABASE_URL"), "postgresql://u:it's@127.0.0.1:5432/db")
	// Set by the job or the step: theirs wins, even empty.
	assert.Equal(t, laterStep(t, bashEnv, []string{"DATABASE_URL=jdbc:postgresql://localhost/step"}, "DATABASE_URL"), "jdbc:postgresql://localhost/step")
	assert.Equal(t, laterStep(t, bashEnv, []string{"DATABASE_URL="}, "DATABASE_URL"), "")
	// What was already in $BASH_ENV is untouched, and stays on its own line.
	assert.Equal(t, laterStep(t, bashEnv, nil, "EARLIER"), "1")
}

func TestExportUnlessSet_AnEarlierExportWins(t *testing.T) {
	bashEnv := filepath.Join(t.TempDir(), "bash_env")
	t.Setenv("BASH_ENV", bashEnv)

	_, err := exportUnlessSet(map[string]string{"DATABASE_URL": "first"})
	assert.NilError(t, err)
	_, err = exportUnlessSet(map[string]string{"DATABASE_URL": "second"})
	assert.NilError(t, err)

	assert.Equal(t, laterStep(t, bashEnv, nil, "DATABASE_URL"), "first")
}

func TestExportUnlessSet_NoBashEnv(t *testing.T) {
	t.Setenv("BASH_ENV", "")
	_, err := exportUnlessSet(map[string]string{"X": "y"})
	assert.ErrorContains(t, err, "BASH_ENV must be set")
}

func TestShellQuote(t *testing.T) {
	assert.Equal(t, shellQuote(`a'b $c`), `'a'\''b $c'`)
	assert.Assert(t, !strings.Contains(shellQuote("x"), `"`))
}
