# Changelog

All notable changes to setup-postgres will be documented in this file. Each release's section is added
by its release PR (see [RELEASE.md](RELEASE.md)) and becomes its GitHub release notes.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-11-24

### Added
* Start a PostgreSQL server for the rest of the job: install the version asked for, wait until
  it accepts connections, run seed files, and export `DATABASE_URL` and the libpq `PG*`
  variables, with `psql` and the other client tools on PATH.
