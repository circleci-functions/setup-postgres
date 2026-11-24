package pgversion

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

func versions(t *testing.T, tags ...string) []Version {
	t.Helper()
	var out []Version
	for _, tag := range tags {
		v, ok := ParseTag(tag)
		assert.Assert(t, ok, tag)
		out = append(out, v)
	}
	return out
}

func TestResolve(t *testing.T) {
	available := versions(t, "16.9.0", "17.5.0", "17.6.0", "17.6.1", "17.10.0", "18.0.0", "18.1.0")

	tests := []struct {
		spec, want string
	}{
		{"", "18.1.0"},
		{"latest", "18.1.0"},
		{"17", "17.10.0"},
		{"17.6", "17.6.1"},
		{"17.6.0", "17.6.0"},
		{" 16 ", "16.9.0"},
	}
	for _, tt := range tests {
		t.Run(tt.spec, func(t *testing.T) {
			got, err := Resolve(tt.spec, available)
			assert.NilError(t, err)
			assert.Equal(t, got.Tag(), tt.want)
		})
	}
}

func TestResolve_NoMatchNamesTheMajors(t *testing.T) {
	_, err := Resolve("12", versions(t, "17.0.0", "16.1.0", "17.1.0"))
	assert.ErrorContains(t, err, `no PostgreSQL build matches version "12"; available major versions: 16, 17`)
}

func TestResolve_RejectsWhatIsNotAVersion(t *testing.T) {
	for _, spec := range []string{"v17", "17.x", "17.6.0.1", "stable"} {
		_, err := Resolve(spec, versions(t, "17.0.0"))
		assert.ErrorContains(t, err, "is not a PostgreSQL version", spec)
	}
}

func TestResolve_NothingAvailable(t *testing.T) {
	_, err := Resolve("", nil)
	assert.ErrorContains(t, err, "no PostgreSQL builds were found")
}

func TestParseTag(t *testing.T) {
	v, ok := ParseTag("18.7.1")
	assert.Assert(t, ok)
	assert.Equal(t, v, Version{Major: 18, Minor: 7, Build: 1})
	assert.Equal(t, v.PostgreSQL(), "18.7")

	for _, tag := range []string{"18.7", "v18.7.0", "19.0.0-beta1", ""} {
		_, ok := ParseTag(tag)
		assert.Assert(t, !ok, tag)
	}
}

// pkt encodes one pkt-line.
func pkt(s string) string {
	return fmt.Sprintf("%04x%s", len(s)+4, s)
}

// advertisement returns a smart-HTTP ref advertisement listing tags, shaped like
// GitHub's: a service line, a flush, HEAD with capabilities, then refs.
func advertisement(tags ...string) string {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	var b strings.Builder
	b.WriteString(pkt("# service=git-upload-pack\n"))
	b.WriteString("0000")
	b.WriteString(pkt(sha + " HEAD\x00multi_ack side-band-64k symref=HEAD:refs/heads/main\n"))
	b.WriteString(pkt(sha + " refs/heads/main\n"))
	for _, tag := range tags {
		b.WriteString(pkt(sha + " refs/tags/" + tag + "\n"))
		b.WriteString(pkt(sha + " refs/tags/" + tag + "^{}\n"))
	}
	b.WriteString("0000")
	return b.String()
}

func TestParseRefs(t *testing.T) {
	tags, err := ParseRefs(strings.NewReader(advertisement("17.6.0", "18.0.0", "nightly")))
	assert.NilError(t, err)
	assert.DeepEqual(t, tags, []string{"17.6.0", "18.0.0", "nightly"})
}

func TestParseRefs_Truncated(t *testing.T) {
	_, err := ParseRefs(strings.NewReader("00ff0123"))
	assert.ErrorContains(t, err, "read ref advertisement")
}

func TestList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, r.URL.Path, "/owner/repo.git/info/refs")
		assert.Equal(t, r.URL.Query().Get("service"), "git-upload-pack")
		_, _ = w.Write([]byte(advertisement("17.6.0", "19.0.0-beta1", "18.0.0")))
	}))
	defer srv.Close()

	got, err := List(t.Context(), srv.Client(), srv.URL+"/owner/repo/")
	assert.NilError(t, err)
	assert.DeepEqual(t, got, versions(t, "17.6.0", "18.0.0"))
}

func TestList_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	_, err := List(t.Context(), srv.Client(), srv.URL+"/owner/repo")
	assert.ErrorContains(t, err, "404 Not Found")
}
