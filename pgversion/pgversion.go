// Package pgversion lists the PostgreSQL builds a release repository has and
// picks the one a version spec asks for.
//
// Builds are tagged MAJOR.MINOR.BUILD: 18.7.0 is PostgreSQL 18.7, and 18.7.1 a
// rebuild of it. Tags are read from the git ref advertisement rather than the
// GitHub API, which limits unauthenticated callers to 60 requests an hour per
// address, and CI jobs share addresses.
package pgversion

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Version is one build: PostgreSQL Major.Minor, build number Build.
type Version struct {
	Major, Minor, Build int
}

// Tag is the release tag the build is published under.
func (v Version) Tag() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Build)
}

// PostgreSQL is the version the server reports, without the build number.
func (v Version) PostgreSQL() string {
	return fmt.Sprintf("%d.%d", v.Major, v.Minor)
}

func (v Version) compare(o Version) int {
	if c := v.Major - o.Major; c != 0 {
		return c
	}
	if c := v.Minor - o.Minor; c != 0 {
		return c
	}
	return v.Build - o.Build
}

var tagPattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

// ParseTag parses a MAJOR.MINOR.BUILD tag. Anything else, such as a
// pre-release tag, is reported as not a build.
func ParseTag(tag string) (Version, bool) {
	m := tagPattern.FindStringSubmatch(tag)
	if m == nil {
		return Version{}, false
	}
	nums := make([]int, 3)
	for i := range nums {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return Version{}, false
		}
		nums[i] = n
	}
	return Version{Major: nums[0], Minor: nums[1], Build: nums[2]}, true
}

var specPattern = regexp.MustCompile(`^\d+(\.\d+){0,2}$`)

// Resolve picks the newest build that spec allows: "" or "latest" for the
// newest of all, "17" for the newest 17.x, "17.6" for the newest build of 17.6,
// and "17.6.0" for exactly that build.
func Resolve(spec string, available []Version) (Version, error) {
	spec = strings.TrimSpace(spec)
	if spec == "latest" {
		spec = ""
	}
	if spec != "" && !specPattern.MatchString(spec) {
		return Version{}, fmt.Errorf("version %q is not a PostgreSQL version: use a major version such as \"17\", a minor such as \"17.6\", or leave it empty for the newest", spec)
	}

	var want []int
	if spec != "" {
		for _, part := range strings.Split(spec, ".") {
			n, err := strconv.Atoi(part)
			if err != nil {
				return Version{}, fmt.Errorf("version %q: %w", spec, err)
			}
			want = append(want, n)
		}
	}

	var best *Version
	for i, v := range available {
		if !matches(v, want) {
			continue
		}
		if best == nil || v.compare(*best) > 0 {
			best = &available[i]
		}
	}
	if best == nil {
		if len(available) == 0 {
			return Version{}, errors.New("no PostgreSQL builds were found")
		}
		return Version{}, fmt.Errorf("no PostgreSQL build matches version %q; available major versions: %s", spec, majors(available))
	}
	return *best, nil
}

func matches(v Version, want []int) bool {
	have := []int{v.Major, v.Minor, v.Build}
	for i, n := range want {
		if have[i] != n {
			return false
		}
	}
	return true
}

func majors(vs []Version) string {
	seen := map[int]bool{}
	var out []int
	for _, v := range vs {
		if !seen[v.Major] {
			seen[v.Major] = true
			out = append(out, v.Major)
		}
	}
	slices.Sort(out)
	parts := make([]string, len(out))
	for i, m := range out {
		parts[i] = strconv.Itoa(m)
	}
	return strings.Join(parts, ", ")
}

// List returns the builds tagged in the git repository at repoURL, such as
// https://github.com/theseus-rs/postgresql-binaries.
func List(ctx context.Context, client *http.Client, repoURL string) ([]Version, error) {
	u := strings.TrimSuffix(repoURL, "/") + ".git/info/refs?service=git-upload-pack"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list PostgreSQL builds: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("list PostgreSQL builds: GET %s: %s", u, resp.Status)
	}
	tags, err := ParseRefs(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("list PostgreSQL builds: %w", err)
	}
	var out []Version
	for _, tag := range tags {
		if v, ok := ParseTag(tag); ok {
			out = append(out, v)
		}
	}
	return out, nil
}

// ParseRefs reads a smart-HTTP ref advertisement (git's pkt-line format) and
// returns the tag names in it, without peeled duplicates.
func ParseRefs(r io.Reader) ([]string, error) {
	br := bufio.NewReader(r)
	var tags []string
	for {
		var lenHex [4]byte
		if _, err := io.ReadFull(br, lenHex[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return tags, nil
			}
			return nil, fmt.Errorf("read ref advertisement: %w", err)
		}
		n, err := strconv.ParseUint(string(lenHex[:]), 16, 16)
		if err != nil {
			return nil, fmt.Errorf("read ref advertisement: bad packet length %q", lenHex)
		}
		if n == 0 { // flush packet
			continue
		}
		if n < 4 {
			return nil, fmt.Errorf("read ref advertisement: bad packet length %d", n)
		}
		payload := make([]byte, n-4)
		if _, err := io.ReadFull(br, payload); err != nil {
			return nil, fmt.Errorf("read ref advertisement: %w", err)
		}
		if i := bytes.IndexByte(payload, 0); i >= 0 {
			payload = payload[:i]
		}
		line := strings.TrimRight(string(payload), "\n")
		_, ref, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		tag, ok := strings.CutPrefix(ref, "refs/tags/")
		if !ok || strings.HasSuffix(tag, "^{}") {
			continue
		}
		tags = append(tags, tag)
	}
}
