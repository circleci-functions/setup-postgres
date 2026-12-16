# Changelog

All notable changes to setup-postgres will be documented in this file. Each release's section is added
by its release PR (see [RELEASE.md](RELEASE.md)) and becomes its GitHub release notes.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.5.0] - 2026-12-16

### What's Changed
* Pin README example to v0.4.0 by @kevin-adoboe in https://github.com/circleci-functions/setup-postgres/pull/24

### New Contributors
* @kevin-adoboe made their first contribution in https://github.com/circleci-functions/setup-postgres/pull/24

**Full Changelog**: https://github.com/circleci-functions/setup-postgres/compare/v0.4.0...v0.5.0

## [0.4.0] - 2026-12-11

### What's Changed
* Set the server's connection as step outputs by @mangyau in https://github.com/circleci-functions/setup-postgres/pull/21

### New Contributors
* @mangyau made their first contribution in https://github.com/circleci-functions/setup-postgres/pull/21

**Full Changelog**: https://github.com/circleci-functions/setup-postgres/compare/v0.3.0...v0.4.0

## [0.3.0] - 2026-11-26

### What's Changed
* Bundle pg_partman 4.x too, picked with pg_partman@4 by @stiyyagura0901 in https://github.com/circleci-functions/setup-postgres/pull/15


**Full Changelog**: https://github.com/circleci-functions/setup-postgres/compare/v0.2.0...v0.3.0

## [0.2.0] - 2026-11-26

### What's Changed
* Make the install readable by the server's user when running as root by @stiyyagura0901 in https://github.com/circleci-functions/setup-postgres/pull/7
* Refuse Linux builds that need system libraries, naming one that works by @stiyyagura0901 in https://github.com/circleci-functions/setup-postgres/pull/8
* Export the PG* variables only when pg-env is set by @stiyyagura0901 in https://github.com/circleci-functions/setup-postgres/pull/9
* Never replace a variable a later step already has by @stiyyagura0901 in https://github.com/circleci-functions/setup-postgres/pull/10
* Trust local connections when the password is empty by @stiyyagura0901 in https://github.com/circleci-functions/setup-postgres/pull/11
* Add an extensions flag, bundling pg_partman by @stiyyagura0901 in https://github.com/circleci-functions/setup-postgres/pull/12
* Unpack hard links, which most of the time zone data is by @stiyyagura0901 in https://github.com/circleci-functions/setup-postgres/pull/14


**Full Changelog**: https://github.com/circleci-functions/setup-postgres/compare/v0.1.0...v0.2.0

## [0.1.0] - 2026-11-24

### Added
* Start a PostgreSQL server for the rest of the job: install the version asked for, wait until
  it accepts connections, run seed files, and export `DATABASE_URL` and the libpq `PG*`
  variables, with `psql` and the other client tools on PATH.
