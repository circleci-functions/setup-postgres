package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/circleci-functions/toolkit/functionyaml"
	"github.com/circleci-functions/toolkit/sdk"

	"github.com/circleci-functions/setup-postgres/server"
)

// outputs are the values the function hands to later steps in the job, read
// with ${{ steps.<id>.outputs.<name> }}. Unlike the exported variables, they
// always describe this server, even when a variable of the same name was
// already set.
var outputs = []functionyaml.Output{
	{Name: "database-url", Type: "string", Secret: true, Description: "Connection URL of the server, the same value exported as DATABASE_URL (or the env-var name). It includes the password."},
	{Name: "host", Type: "string", Description: "Address the server listens on, 127.0.0.1."},
	{Name: "port", Type: "int", Description: "TCP port the server listens on."},
	{Name: "user", Type: "string", Description: "Name of the superuser."},
	{Name: "database", Type: "string", Description: "Name of the database that was created."},
	{Name: "version", Type: "string", Description: "Exact PostgreSQL version of the server that was started, such as 17.2, not the major version that was asked for."},
}

// setOutputs sets the outputs that describe the running server. A run outside
// a job, or from a run step, is not an error.
func setOutputs(ctx context.Context, client *sdk.Client, opts server.Options, version string) error {
	values := []struct {
		name  string
		value any
	}{
		{"database-url", opts.URL()},
		{"host", server.Host},
		{"port", opts.Port},
		{"user", opts.User},
		{"database", opts.Database},
		{"version", version},
	}
	for _, v := range values {
		if err := setOutput(ctx, client, v.name, v.value); err != nil {
			return err
		}
	}
	return nil
}

func setOutput(ctx context.Context, client *sdk.Client, name string, value any) error {
	err := client.SetOutput(ctx, name, value)
	if err != nil && !errors.Is(err, sdk.ErrNoServer) && !errors.Is(err, sdk.ErrOutputsUnavailable) {
		return fmt.Errorf("set output %s: %w", name, err)
	}
	return nil
}
