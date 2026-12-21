# profiler

A small development SQL profiler for [Gin](https://gin-gonic.com) apps. For
every request it records how long the request took and each SQL statement it
ran, and shows you three ways:

- **A `Server-Timing` header** (`total` and `sql`), which browser devtools
  show in the Network panel's *Timing* tab.
- **One line per request** in your log, and a warning when one query shape
  ran over and over in a request, the N+1 shape:

  ```
  WARN GET /posts 200 in 41.3ms · 26 SQL (18.9ms) · N+1: 25x SELECT * FROM users WHERE id = $1 profiler=/__profiler n_plus_one=1
  ```

- **A page at `/__profiler`** with the last 100 requests, newest first, each
  with a waterfall of its SQL and every N+1 shape marked, and the same data as
  JSON at `/__profiler.json`. The page is self-contained: no stylesheet,
  script or font is fetched from anywhere.

It is one package with one dependency, Gin. It does not know your database
driver: whatever runs your SQL tells it about each finished statement, with the
context the statement ran under. Pass `c.Request.Context()` to your queries
(you already do if you use pgx or `database/sql` with contexts) and that is
all a handler needs.

It works the same in any Gin app, and it is also a
[Bogie](https://github.com/bogie-go/bogie) recipe (`bogie r add profiler`).
The Go module has no Bogie dependency: after the recipe is added, the app
still builds with plain `go`.

## Install

Standalone, in any Gin app:

```sh
go get github.com/bogie-go/profiler
```

In a Bogie app (Bogie 1.3.0 or later):

```sh
bogie r add profiler
```

Requires Go 1.25 or later.

## Use

```go
import "github.com/bogie-go/profiler"

var prof *profiler.Profiler
if profiler.EnabledFromEnv(os.Getenv("APP_ENV"), os.Getenv("APP_CREDENTIALS")) {
	prof = profiler.New(profiler.Config{Logger: logger})
}

// ... report each statement to prof.ObserveQuery (see below) ...

r := gin.New()
if prof != nil {
	r.Use(prof.Middleware()) // early, before the handlers it should see
	prof.RegisterRoutes(r)   // GET /__profiler and /__profiler.json
}
```

### Reporting statements

`Profiler.ObserveQuery` is a query observer:

```go
func (p *Profiler) ObserveQuery(ctx context.Context, sql string, args []any, d time.Duration, err error)
```

Call it once each statement has finished. A statement whose context is not a
profiled request's (one run at boot, or from a background job) is ignored, so
it is safe to report everything.

With **pgx v5**, a `pgx.QueryTracer`:

```go
type tracer struct{ prof *profiler.Profiler }

type startKey struct{}

type start struct {
	sql  string
	args []any
	at   time.Time
}

func (t tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, startKey{}, start{d.SQL, d.Args, time.Now()})
}

func (t tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	if s, ok := ctx.Value(startKey{}).(start); ok {
		t.prof.ObserveQuery(ctx, s.sql, s.args, time.Since(s.at), d.Err)
	}
}

// cfg, _ := pgxpool.ParseConfig(url); cfg.ConnConfig.Tracer = tracer{prof}
```

With **`database/sql`**, call it from wherever you wrap `QueryContext` /
`ExecContext`, or from your driver's hooks.

### In a Bogie app

`bogie r add profiler` writes this wiring, and `bogie r remove profiler`
takes it out. The Store's query observer is the profiler:

```go
// app/application.go, in NewApplication, before Boot
var prof *profiler.Profiler
if profiler.EnabledFromEnv(os.Getenv(config.EnvVar), os.Getenv(config.CredentialsVar)) {
	prof = profiler.New(profiler.Config{})
	bootOpts = append(bootOpts, WithQueryObserver(prof.ObserveQuery))
}

// once the logger and the server exist:
if prof != nil {
	prof.SetLogger(log)
	server.UseProfiler(prof)
}

// app/controllers/routes.go, in SetupRoutes
if s.profiler != nil {
	r.Use(s.profiler.Middleware())
	s.profiler.RegisterRoutes(r)
}
```

The dashboard is at `/__profiler` (for example
`http://localhost:3000/__profiler` when the app listens there).

## When it is on

It is a development tool. `Enabled(env, credentials, flag)` is the rule, and
`EnabledFromEnv` reads `flag` from `BOGIE_PROFILER`:

| Environment | `BOGIE_PROFILER` unset | `=true` | `=false` |
|---|---|---|---|
| development (or unset) | on | on | **off** |
| staging (`production` env reading `staging` credentials) | off | **on** | off |
| production | off | off | off |
| test | off | off | off |

When it is off, build no Profiler at all: no observer, no middleware, no
route. A nil `*Profiler` is still safe to call (its middleware passes requests
through, `ObserveQuery` does nothing and `RegisterRoutes` mounts nothing), but
the clearest guarantee is that production never constructs one.

Mind what the dashboard shows: SQL and, unless `Config.OmitArgs` is set, the
arguments of the last 100 requests, to anyone who can reach `/__profiler`. In
a shared staging environment, set `OmitArgs` and keep the path behind your
own access control.

## Configuration

`profiler.Config`; every zero value is a default.

| Field | Default | |
|---|---|---|
| `Capacity` | 100 | requests kept for the dashboard |
| `NPlusOneThreshold` | 3 | runs of one query shape in a request that mark it N+1 |
| `MaxQueries` | 1000 | statements kept per request; more are counted, not kept |
| `Path` | `/__profiler` | the dashboard; its JSON is at `Path + ".json"` |
| `SkipPaths` | `["/healthz"]` | paths not profiled (the dashboard never is) |
| `Logger` | `slog.Default()` | where the per-request line goes; `SetLogger` changes it later |
| `RequestIDKey` | `request_id` | the `gin.Context` key a request ID is read from |
| `OmitArgs` | false | leave query arguments out |
| `Quiet` | false | no per-request log line |

## N+1 detection

Two statements are the same query when their **shape** is: `Shape(sql)`
collapses whitespace, drops comments (keeping a leading sqlc `-- name:` line),
and turns string and number literals into `?`. Placeholders (`$1`, `?`,
`:name`, `@p1`) stay as they are, so with bound parameters one shape is one
query however its arguments vary, and with inlined literals
`WHERE id = 1` and `WHERE id = 2` are the same shape too. A shape that runs
`NPlusOneThreshold` times or more in one request is reported.

## API

- `New(Config) *Profiler`
- `(*Profiler) ObserveQuery(ctx, sql, args, d, err)`
- `(*Profiler) Middleware() gin.HandlerFunc`
- `(*Profiler) RegisterRoutes(gin.IRoutes)`, or mount `DashboardHandler()` and
  `JSONHandler()` yourself
- `(*Profiler) Recent() []RequestProfile`, `Snapshot() Snapshot`, `Reset()`,
  `SetLogger(*slog.Logger)`, `Profiled(path) bool`, `Config() Config`
- `FromContext(ctx) (RequestProfile, bool)`: the profile so far of the
  request `ctx` belongs to
- `RequestProfile`: `SQLTime()`, `QueryCount()`, `NPlusOne(threshold)`,
  `ServerTiming(total)`
- `Shape(sql) string`
- `Enabled(env, credentials, flag) bool`, `EnabledFromEnv(env, credentials) bool`,
  `FlagVar`

Full documentation: [pkg.go.dev/github.com/bogie-go/profiler](https://pkg.go.dev/github.com/bogie-go/profiler).

## Development

```sh
bin/ci   # gofmt, go vet, golangci-lint, go test -race; signs off when green
```

There is no hosted CI; `bin/ci` is the check of record, as in
[bogie-go/bogie](https://github.com/bogie-go/bogie).

## License

[MIT](LICENSE)
