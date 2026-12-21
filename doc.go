// Package profiler is a small development SQL profiler for Gin applications.
//
// For every request it records the time the request took and each SQL
// statement it ran, and reports them three ways:
//
//   - a Server-Timing header (total and sql), which browser devtools show
//     in the Network panel's Timing tab;
//   - one line per request in the log, a warning when one query shape ran
//     over and over in a request (the N+1 shape);
//   - a self-contained page at /__profiler with the last requests and a
//     waterfall of their SQL, and the same data as JSON at /__profiler.json.
//
// It knows nothing about the database driver. Whatever runs the SQL reports
// each finished statement to [Profiler.ObserveQuery] with the context it ran
// under; with pgx that is a pgx.QueryTracer's TraceQueryEnd, and in a Bogie
// app (`bogie r add profiler`) it is the Store's query observer. The
// middleware puts the request's profile on c.Request.Context(), so a handler
// that passes that context to its queries needs nothing else.
//
// It is a development tool. [Enabled] is the rule Bogie apps use: on in
// development unless BOGIE_PROFILER=false, on in staging only with
// BOGIE_PROFILER=true, never in production or test. When it is off, build no
// Profiler at all: no observer, no middleware, no route.
//
//	var prof *profiler.Profiler
//	if profiler.EnabledFromEnv(os.Getenv("APP_ENV"), os.Getenv("APP_CREDENTIALS")) {
//		prof = profiler.New(profiler.Config{Logger: log})
//	}
//	// give prof.ObserveQuery to whatever runs your SQL, then:
//	if prof != nil {
//		r.Use(prof.Middleware())
//		prof.RegisterRoutes(r)
//	}
package profiler
