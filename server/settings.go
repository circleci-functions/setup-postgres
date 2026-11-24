package server

import (
	"fmt"
	"regexp"
	"strings"
)

// Setting is one postgresql.conf parameter.
type Setting struct {
	Name, Value string
}

// Durability are the defaults that make a throwaway server fast: nothing a
// job writes needs to survive a crash, since the data goes with the job.
var Durability = []Setting{
	{"fsync", "off"},
	{"synchronous_commit", "off"},
	{"full_page_writes", "off"},
}

var settingName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// ParseSettings reads name=value pairs separated by newlines or commas. A comma
// not followed by another name= belongs to the value, so
// search_path=app,public stays one setting.
func ParseSettings(s string) ([]Setting, error) {
	var parts []string
	for _, line := range strings.Split(s, "\n") {
		for _, field := range strings.Split(line, ",") {
			name, _, isPair := strings.Cut(field, "=")
			if (!isPair || !settingName.MatchString(strings.TrimSpace(name))) && len(parts) > 0 && strings.TrimSpace(field) != "" {
				parts[len(parts)-1] += "," + field
				continue
			}
			parts = append(parts, field)
		}
	}

	var out []Setting
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		name, value, ok := strings.Cut(p, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || !settingName.MatchString(name) {
			return nil, fmt.Errorf("setting %q is not name=value", p)
		}
		out = append(out, Setting{Name: name, Value: unquote(value)})
	}
	return out, nil
}

// unquote drops one pair of single quotes, for a value written the way
// postgresql.conf spells it.
func unquote(v string) string {
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	return v
}

// confLine renders s for postgresql.conf, quoted so any value is taken
// literally.
func confLine(s Setting) string {
	return fmt.Sprintf("%s = '%s'\n", s.Name, strings.ReplaceAll(strings.ReplaceAll(s.Value, `\`, `\\`), "'", "''"))
}
