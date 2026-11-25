// Package clitest_test runs the compiled setup-postgres against a sandbox,
// for the parts of its contract that need no network: rejecting bad flags
// before downloading anything. Real downloads and a real server are covered by
// acceptance/.
package clitest_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/circleci-functions/toolkit/sdk/sdktest"
	"github.com/circleci-functions/toolkit/testing/compiler"
	"github.com/circleci-functions/toolkit/testing/runner"
)

var binaryPath string

func TestMain(m *testing.M) {
	status, err := runTests(m)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	os.Exit(status)
}

func runTests(m *testing.M) (int, error) {
	p := compiler.NewParallel(1)
	defer p.Cleanup()
	p.Add(compiler.Work{Result: &binaryPath, Name: "setup-postgres", Target: "..", Source: "."})
	if err := p.Run(context.Background()); err != nil {
		return 0, err
	}
	return m.Run(), nil
}

// run runs the binary in a fresh sandbox, with extraEnv on top of its
// environment, and returns its combined output.
func run(t *testing.T, extraEnv map[string]string, args ...string) (string, error) {
	t.Helper()
	s := sdktest.NewSandbox(t)
	env := s.Env()
	for k, v := range extraEnv {
		env[k] = v
	}
	r := runner.New(t, binaryPath, runner.WithSandboxEnv(env))
	_, err := r.Run(append(args, "--install-dir", s.InstallDir, "--bin-dir", s.BinDir)...)
	return r.StdoutString() + r.StderrString(), err
}
