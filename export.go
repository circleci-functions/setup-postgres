package main

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/circleci-functions/toolkit/bashenv"
)

// exportUnlessSet makes vars visible to later steps through $BASH_ENV, but
// never replaces a value a later step already has: one the job, the step's
// own environment, or an earlier step set. $BASH_ENV is sourced after a
// step's environment is applied, so a plain export would win over all of
// them.
//
// It returns the names that were already set in this step, which will keep
// their values in later steps too.
func exportUnlessSet(vars map[string]string) ([]string, error) {
	path := os.Getenv("BASH_ENV")
	if path == "" {
		return nil, bashenv.ErrNoBashEnv
	}
	var b strings.Builder
	var kept []string
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		if _, ok := os.LookupEnv(name); ok {
			kept = append(kept, name)
		}
		fmt.Fprintf(&b, "if [ -z \"${%s+set}\" ]; then export %s=%s; fi\n", name, name, shellQuote(vars[name]))
	}

	existing, err := os.ReadFile(path) //nolint:gosec // the job's own $BASH_ENV
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	content := b.String()
	if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
		content = "\n" + content
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // as above
	if err != nil {
		return nil, err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return nil, err
	}
	return kept, f.Close()
}

// shellQuote single-quotes s, so a later step gets it exactly as given.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
