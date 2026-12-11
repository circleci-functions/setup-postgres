package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"

	"github.com/circleci-functions/toolkit/functionyaml"
	"github.com/circleci-functions/toolkit/sdk"
	"github.com/circleci-functions/toolkit/sdk/sdktest"

	"github.com/circleci-functions/setup-postgres/server"
)

//nolint:gosec // the URLs are fixtures, not credentials
func TestSetOutputs(t *testing.T) {
	cases := []struct {
		name    string
		opts    server.Options
		version string
		want    map[string]any
	}{
		{
			name:    "defaults",
			opts:    server.Options{Port: 5432, User: "postgres", Password: "postgres", Database: "postgres"},
			version: "17.2",
			want: map[string]any{
				"database-url": "postgresql://postgres:postgres@127.0.0.1:5432/postgres",
				"host":         "127.0.0.1",
				"port":         5432,
				"user":         "postgres",
				"database":     "postgres",
				"version":      "17.2",
			},
		},
		{
			name:    "custom connection with an escaped password",
			opts:    server.Options{Port: 5433, User: "app", Password: "p@ss/word", Database: "app_test"},
			version: "18.1",
			want: map[string]any{
				"database-url": "postgresql://app:p%40ss%2Fword@127.0.0.1:5433/app_test",
				"host":         "127.0.0.1",
				"port":         5433,
				"user":         "app",
				"database":     "app_test",
				"version":      "18.1",
			},
		},
		{
			name:    "no password",
			opts:    server.Options{Port: 5432, User: "postgres", Database: "app"},
			version: "16.9",
			want: map[string]any{
				"database-url": "postgresql://postgres@127.0.0.1:5432/app",
				"host":         "127.0.0.1",
				"port":         5432,
				"user":         "postgres",
				"database":     "app",
				"version":      "16.9",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := sdktest.NewServer(t)
			assert.NilError(t, setOutputs(context.Background(), srv.Client(), tc.opts, tc.version))
			assert.Check(t, cmp.DeepEqual(srv.Outputs(), tc.want))
		})
	}
}

func TestSetOutputs_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"output \"port\" is not declared"}`))
	}))
	t.Cleanup(srv.Close)

	opts := server.Options{Port: 5432, User: "postgres", Database: "postgres"}
	err := setOutputs(context.Background(), sdk.NewWithBaseURL(srv.URL), opts, "17.2")
	assert.ErrorContains(t, err, "set output database-url")
}

func TestSetOutputsAreDeclared(t *testing.T) {
	srv := sdktest.NewServer(t)
	opts := server.Options{Port: 5432, User: "postgres", Password: "postgres", Database: "postgres"}
	assert.NilError(t, setOutputs(context.Background(), srv.Client(), opts, "17.2"))

	declared := map[string]string{}
	for _, o := range outputs {
		declared[o.Name] = o.Type
	}
	assert.Check(t, cmp.Len(srv.Outputs(), len(declared)))
	for name, value := range srv.Outputs() {
		typ, ok := declared[name]
		assert.Check(t, ok, "output %s is set but not declared", name)
		switch value.(type) {
		case string:
			assert.Check(t, cmp.Equal(typ, "string"), name)
		case int:
			assert.Check(t, cmp.Equal(typ, "int"), name)
		default:
			t.Errorf("output %s has unexpected type %T", name, value)
		}
	}
}

func TestOutputsAreValid(t *testing.T) {
	err := functionyaml.Validate(functionyaml.Descriptor{Name: "setup-postgres", Outputs: outputs})
	assert.NilError(t, err)
}

func TestSetOutput_OutputsUnavailable(t *testing.T) {
	srv := sdktest.NewServer(t)
	srv.RefuseOutputs()

	err := setOutput(context.Background(), srv.Client(), outputs[0].Name, "value")
	assert.NilError(t, err)
	assert.Check(t, cmp.Len(srv.Outputs(), 0))
}
