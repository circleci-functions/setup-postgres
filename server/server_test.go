package server

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

func TestURL_EscapesCredentials(t *testing.T) {
	o := Options{Port: 5433, User: "app", Password: "p@ss/w:rd", Database: "app_test"}
	assert.Equal(t, o.URL(), "postgresql://app:p%40ss%2Fw%3Ard@127.0.0.1:5433/app_test")
}

func TestURL_Trusted(t *testing.T) {
	o := Options{Port: 5432, User: "app", Database: "app"}
	assert.Equal(t, o.URL(), "postgresql://app@127.0.0.1:5432/app")
	_, ok := o.Env()["PGPASSWORD"]
	assert.Assert(t, !ok)
}

func TestEnv(t *testing.T) {
	o := Options{Port: 5432, User: "postgres", Password: "secret", Database: "postgres"}
	assert.DeepEqual(t, o.Env(), map[string]string{
		"PGHOST": "127.0.0.1", "PGPORT": "5432", "PGUSER": "postgres",
		"PGPASSWORD": "secret", "PGDATABASE": "postgres",
	})
}

func TestCheckPortFree(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	assert.NilError(t, err)
	defer l.Close()
	busy := l.Addr().(*net.TCPAddr).Port

	err = checkPortFree(busy)
	assert.ErrorContains(t, err, "port "+strconv.Itoa(busy)+" is in use")

	assert.ErrorContains(t, checkPortFree(70000), "is not a TCP port")
}

func TestWriteConf_SettingsOverrideDurability(t *testing.T) {
	o := Options{RunDir: t.TempDir(), Port: 5499, Settings: []Setting{{"fsync", "on"}}}
	assert.NilError(t, os.MkdirAll(o.DataDir(), 0o700))
	conf := filepath.Join(o.DataDir(), "postgresql.conf")
	assert.NilError(t, os.WriteFile(conf, []byte("#initdb's own\n"), 0o600))

	assert.NilError(t, writeConf(o))

	got, err := os.ReadFile(conf)
	assert.NilError(t, err)
	s := string(got)
	assert.Assert(t, strings.HasPrefix(s, "#initdb's own\n"))
	assert.Assert(t, strings.Contains(s, "listen_addresses = '127.0.0.1'\nport = '5499'\n"))
	assert.Assert(t, strings.Index(s, "fsync = 'off'") < strings.Index(s, "fsync = 'on'"), s)
}

func TestLogTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "postgres.log")
	assert.Equal(t, logTail(path), "")

	var lines []string
	for i := range 40 {
		lines = append(lines, "line "+strconv.Itoa(i))
	}
	assert.NilError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600))
	got := logTail(path)
	assert.Assert(t, strings.Contains(got, "line 39"))
	assert.Assert(t, strings.Contains(got, "line 10"))
	assert.Assert(t, !strings.Contains(got, "line 9\n"))
}

func TestSeed_MissingFile(t *testing.T) {
	err := Seed(t.Context(), Options{Out: os.Stderr}, []string{filepath.Join(t.TempDir(), "nope.sql")})
	assert.ErrorContains(t, err, "seed: ")
}
