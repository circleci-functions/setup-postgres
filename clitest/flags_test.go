package clitest_test

import (
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

// TestRejectsBadFlagsBeforeDownloading points the download at a closed port,
// so a test that got as far as fetching would fail with a different error.
func TestRejectsBadFlagsBeforeDownloading(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want string
	}{
		{"timeout", []string{"--timeout", "soon"}, nil, `timeout "soon" is not a duration`},
		{"zero timeout", []string{"--timeout", "0"}, nil, `is not a duration`},
		{"settings", []string{"--settings", "fsync"}, nil, `setting "fsync" is not name=value`},
		{"env var", []string{"--env-var", "DATABASE-URL"}, nil, `env-var "DATABASE-URL" is not a variable name`},
		{"database", []string{"--database", ""}, nil, `user and database must not be empty`},
		{"no BASH_ENV", nil, map[string]string{"BASH_ENV": ""}, `BASH_ENV must be set`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"--download-url", "http://127.0.0.1:1/o/r"}, tt.args...)
			out, err := run(t, tt.env, args...)
			assert.Assert(t, err != nil, "expected a failure, got: %s", out)
			assert.Assert(t, strings.Contains(out, tt.want), "want %q in: %s", tt.want, out)
		})
	}
}

func TestReportsAnUnreachableReleaseRepository(t *testing.T) {
	out, err := run(t, nil, "--download-url", "http://127.0.0.1:1/o/r")
	assert.Assert(t, err != nil, "expected a failure, got: %s", out)
	assert.Assert(t, strings.Contains(out, "list PostgreSQL builds"), out)
}
