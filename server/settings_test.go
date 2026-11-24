package server

import (
	"testing"

	"gotest.tools/v3/assert"
)

func TestParseSettings(t *testing.T) {
	tests := []struct {
		in   string
		want []Setting
	}{
		{"", nil},
		{"max_connections=200", []Setting{{"max_connections", "200"}}},
		{"max_connections=200,fsync=on", []Setting{{"max_connections", "200"}, {"fsync", "on"}}},
		{"max_connections = 200\nfsync=on\n", []Setting{{"max_connections", "200"}, {"fsync", "on"}}},
		{"search_path=app,public", []Setting{{"search_path", "app,public"}}},
		{"shared_preload_libraries='pg_stat_statements,auto_explain',work_mem=64MB",
			[]Setting{{"shared_preload_libraries", "pg_stat_statements,auto_explain"}, {"work_mem", "64MB"}}},
		{"auto_explain.log_min_duration=0", []Setting{{"auto_explain.log_min_duration", "0"}}},
		{"application_name='it''s'", []Setting{{"application_name", "it's"}}},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseSettings(tt.in)
			assert.NilError(t, err)
			assert.DeepEqual(t, got, tt.want)
		})
	}
}

func TestParseSettings_Rejects(t *testing.T) {
	for _, in := range []string{"fsync", "=on", "bad name=1"} {
		_, err := ParseSettings(in)
		assert.ErrorContains(t, err, "is not name=value", in)
	}
}

func TestConfLine(t *testing.T) {
	assert.Equal(t, confLine(Setting{"application_name", `it's a \ path`}), `application_name = 'it''s a \\ path'`+"\n")
}
