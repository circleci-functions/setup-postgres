# setup-postgres

A CircleCI function that starts a PostgreSQL server for the rest of the job. It installs the
version you ask for, waits until the server accepts connections, runs your seed files, and
exports `DATABASE_URL`.

```yaml
functions:
  setup-postgres: github.com/circleci-functions/setup-postgres@v0.1.0

jobs:
  test:
    docker:
      - image: cimg/node:22.12
    steps:
      - checkout
      - setup-postgres:
          with:
            version: "17"
            database: app_test
            seed: db/schema.sql,db/seed.sql
      - run: npm test
```

`circleci function add setup-postgres` adds the `functions:` entry for the latest version.

Later steps get:

| Variable | Value |
|---|---|
| `DATABASE_URL` | `postgresql://postgres:postgres@127.0.0.1:5432/app_test` |
| `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD`, `PGDATABASE` | With `pg-env: true` only: the same connection, so `psql` and libpq-based drivers need no arguments |

A variable a later step already has is never replaced: one the job, that step's own
`environment:`, or an earlier step set keeps its value. So a job that sets `DATABASE_URL` to a
JDBC URL keeps it; set `env-var` to get this one under another name.

`psql`, `pg_dump`, `pg_dumpall`, `pg_restore`, `pg_isready`, `createdb` and `dropdb` are on
`PATH`, matching the server's version.

## Outputs

A step with an `id` hands these to later steps in the job. Unlike the variables above, they
always describe this server, even when the job already had a `DATABASE_URL`.

| Output | Type | Value |
|---|---|---|
| `database-url` | string | The connection URL, the same value exported as `DATABASE_URL` (or the `env-var` name). It holds the password, so it is a secret. |
| `host` | string | `127.0.0.1` |
| `port` | int | The `port` the server listens on. |
| `user` | string | The superuser. |
| `database` | string | The database that was created. |
| `version` | string | The exact PostgreSQL version that was started, such as `17.2`, not the major version `version` asked for. |

```yaml
- setup-postgres:
    id: db
    with:
      version: "17"
- run: ./migrate --url "${{ steps.db.outputs.database-url }}"
```

Outputs can be read in a `run` step's `command`, but not in `environment:`. To give one command the URL
as a variable, set it in the command:

```yaml
- run: DATABASE_URL="${{ steps.db.outputs.database-url }}" npm test
```

Rather than repeating the user, password and database in a `DATABASE_URL` under `environment:`, rely on
the variable setup-postgres exports for the later steps in the job, and set `env-var` to name it.

## Flags

| Flag | Default | Description |
|---|---|---|
| `version` | newest release | A major (`"17"`) or a minor (`"17.6"`) version. Quote it, so YAML keeps it a string. Pin it, so a new PostgreSQL release doesn't change your job. |
| `port` | `5432` | TCP port to listen on, on `127.0.0.1`. |
| `user` | `postgres` | Superuser to create. |
| `password` | `postgres` | Superuser password. Set it to `""` for none: every local connection is then trusted, as with `POSTGRES_HOST_AUTH_METHOD: trust`. |
| `database` | `postgres` | Database to create and put in the URL. |
| `seed` | | SQL files to run once the server is up, in order, comma- or newline-separated. Each runs with `psql -v ON_ERROR_STOP=1`, so the step fails at the first error. `psql` meta-commands such as `\copy` work. |
| `extensions` | | Extensions to make available to `CREATE EXTENSION`, comma- or newline-separated. PostgreSQL's contrib extensions always are; `pg_partman` needs listing here; `pg_partman@4` picks its 4.x API. |
| `settings` | | Server settings as `name=value`, comma- or newline-separated, e.g. `max_connections=200`. |
| `env-var` | `DATABASE_URL` | Name of the variable the URL is exported as. |
| `pg-env` | `false` | Also export the `PG*` variables. They change the defaults for every libpq client in the job, so they're off unless asked for. |
| `timeout` | `60s` | How long to wait for the server to accept connections. |
| `cache` | `true` | Keep the PostgreSQL download in the job cache. |
| `install-dir` | `~/.cache/setup-postgres` | Where PostgreSQL is unpacked and the server keeps its data. As root, `/opt/setup-postgres`. |
| `download-url` | | A GitHub repository publishing the same builds, for a fork or mirror. |

### Speed over durability

The data goes away with the job, so the server runs with `fsync`, `synchronous_commit` and
`full_page_writes` off, which makes writes much faster. To turn them back on, set them
with `settings`, e.g. `settings: fsync=on`.

### More than one server

Give each one its own port and URL variable. If you use `pg-env`, set it on one server only:
the `PG*` variables describe whichever exported them last.

```yaml
- setup-postgres:
    with:
      version: "17"
- setup-postgres:
    with:
      version: "14"
      port: 5433
      env-var: LEGACY_DATABASE_URL
```

## Where PostgreSQL comes from

Builds come from [theseus-rs/postgresql-binaries](https://github.com/theseus-rs/postgresql-binaries),
and each download is checked against the SHA-256 published beside it. The builds include the
contrib extensions (`pgcrypto`, `uuid-ossp`, `pg_trgm`, `hstore` and the rest).

## Extensions

The contrib extensions are always there to `CREATE EXTENSION`. The function also bundles
[pg_partman](https://github.com/pgpartman/pg_partman), installed when listed in `extensions`:

```yaml
- setup-postgres:
    with:
      version: "17"
      extensions: pg_partman
```

| Spec | Version | PostgreSQL |
|---|---|---|
| `pg_partman`, `pg_partman@5` | 5.5.1 | 14 and later |
| `pg_partman@4` | 4.7.4 | 11 and later |

pg_partman 5.0 changed its API (for example, `create_parent` no longer takes `'native'` or
interval names like `'daily'`), so code written for 4.x needs `pg_partman@4`. Images such as
`cimg/postgres` ship 4.x.

It's pg_partman's SQL only, without its optional background worker, so call
`partman.run_maintenance()` yourself when a test needs new partitions. `pg_cron`, PostGIS and
pgvector are compiled extensions and aren't available yet; asking for one fails the step.

On Linux the function uses the musl build, which runs on any image, whatever C library it has.
It brings musl's loader with it, taken from an Alpine release whose checksums are pinned, and
puts it at `/tmp/setup-pg-musl-1.2.5`.

## Caching

The download is saved to the job cache once and restored on later runs. The server's data is
never cached: each job starts with an empty cluster and your seed files. Set `cache: false` to
download every time.

## Platforms

Linux, macOS and Windows, on amd64 and arm64, on the Docker, machine, macOS and Windows
executors. It doesn't depend on the image: no particular distribution, C library, CA
certificates, Docker daemon or `sudo`.

PostgreSQL won't run as root. When the job runs as root, as many Docker Hub images do, the
server runs as a `postgres` user, which the function creates if the image has none.

The server listens on `127.0.0.1` only, so it is reachable from later steps in the same job but
not from service containers.
