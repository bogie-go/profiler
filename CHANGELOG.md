# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project
follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

The first release, to be tagged `v0.1.0`.

### Added

- `New(Config)`: a development SQL profiler for Gin apps, safe for
  concurrent requests, keeping the last `Capacity` (100) requests in a ring.
- `ObserveQuery(ctx, sql, args, d, err)`: the query observer. It attributes
  each finished statement to the request its context belongs to, and ignores
  statements outside a profiled request. Matches the observer signature of
  Bogie's `adapter.WithQueryObserver`.
- `Middleware()`: puts the request's profile on `c.Request.Context()`, sets
  `Server-Timing` (`total`, `sql`) just before the headers go out (also for
  body-less responses), records the request and logs one line, a warning when
  a query shape ran `NPlusOneThreshold` (3) times or more.
- `RegisterRoutes(r)`: `GET /__profiler`, a self-contained HTML dashboard with
  SQL waterfalls and N+1 marks, and `GET /__profiler.json`.
- `Shape(sql)`: query normalization for N+1 detection (whitespace, comments,
  literals).
- `Enabled` / `EnabledFromEnv`: on in development unless
  `BOGIE_PROFILER=false`, on in staging only with `BOGIE_PROFILER=true`, never
  in production or test.
- Defaults that skip `/healthz` and the dashboard; `MaxQueries` per request,
  `OmitArgs` and `Quiet` options; a nil `*Profiler` is a no-op.
- Bogie recipe (`bogie-recipe.yaml` and `recipe/profiler.go.tmpl`):
  `bogie r add profiler` installs the module and wires `ObserveQuery`,
  `SetLogger`, `UseProfiler`, `Middleware` and `RegisterRoutes` into a
  generated app. Needs Bogie 1.3.0 or later (`bogie r`, `bogie:boot`,
  `bogie:middleware`, `WithQueryObserver`). The Go module stays standalone.

The logic comes from bogie-go/bogie#61 (the in-app profiler that this module
replaces), moved out so `bogie new` apps carry none of it until
`bogie r add profiler` opts in.

[Unreleased]: https://github.com/bogie-go/profiler/commits/main
