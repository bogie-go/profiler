package profiler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func init() { gin.SetMode(gin.TestMode) }

// newTestApp is a Gin engine with the profiler mounted the way an app does
// it, and a log buffer.
func newTestApp(t *testing.T, cfg Config) (*Profiler, *gin.Engine, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	}
	p := New(cfg)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("request_id", "req-1"); c.Next() })
	r.Use(p.Middleware())
	p.RegisterRoutes(r)
	r.GET("/healthz", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	return p, r, &buf
}

func get(r http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// query is what a database tracer does: report a finished statement on the
// request's context.
func query(c *gin.Context, p *Profiler, sql string, args ...any) {
	p.ObserveQuery(c.Request.Context(), sql, args, 2*time.Millisecond, nil)
}

func TestNewDefaults(t *testing.T) {
	cfg := New(Config{}).Config()
	if cfg.Capacity != 100 || cfg.NPlusOneThreshold != 3 || cfg.MaxQueries != 1000 ||
		cfg.Path != "/__profiler" || cfg.RequestIDKey != "request_id" || cfg.Logger == nil {
		t.Fatalf("defaults = %+v", cfg)
	}
	if len(cfg.SkipPaths) != 1 || cfg.SkipPaths[0] != "/healthz" {
		t.Fatalf("SkipPaths = %v", cfg.SkipPaths)
	}
	if got := New(Config{Path: "debug/sql/"}).Config().Path; got != "/debug/sql" {
		t.Fatalf("Path = %q", got)
	}
}

func TestRingKeepsNewestFirstAndWraps(t *testing.T) {
	p := New(Config{Capacity: 3})
	if got := p.Recent(); len(got) != 0 {
		t.Fatalf("empty Recent = %v", got)
	}
	for i := 1; i <= 7; i++ {
		p.add(RequestProfile{Path: fmt.Sprintf("/%d", i)})
		got := p.Recent()
		if want := min(i, 3); len(got) != want {
			t.Fatalf("after %d: %d kept, want %d", i, len(got), want)
		}
		for j, rp := range got {
			if w := fmt.Sprintf("/%d", i-j); rp.Path != w {
				t.Fatalf("after %d: Recent[%d] = %s, want %s", i, j, rp.Path, w)
			}
		}
	}
	p.Reset()
	if len(p.Recent()) != 0 {
		t.Fatal("Reset kept requests")
	}
}

func TestRingConcurrent(t *testing.T) {
	p := New(Config{Capacity: 10})
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				p.add(RequestProfile{Path: fmt.Sprintf("/%d/%d", g, i)})
				_ = p.Recent()
			}
		}()
	}
	wg.Wait()
	if n := len(p.Recent()); n != 10 {
		t.Fatalf("kept %d, want 10", n)
	}
}

func TestConcurrentRequestsAndQueries(t *testing.T) {
	p, r, _ := newTestApp(t, Config{Capacity: 1000, Quiet: true})
	r.GET("/fan", func(c *gin.Context) {
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() { defer wg.Done(); query(c, p, "SELECT 1") }()
		}
		wg.Wait()
		c.Status(http.StatusNoContent)
	})
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = get(r, "/fan")
			_ = get(r, "/__profiler.json")
			_ = get(r, "/__profiler")
		}()
	}
	wg.Wait()
	recent := p.Recent()
	if len(recent) != 20 {
		t.Fatalf("recorded %d requests, want 20", len(recent))
	}
	for _, rp := range recent {
		if len(rp.Queries) != 8 {
			t.Fatalf("request has %d queries, want 8", len(rp.Queries))
		}
	}
}

func TestServerTimingSetBeforeTheBodyIsWritten(t *testing.T) {
	p, r, _ := newTestApp(t, Config{})
	r.GET("/posts", func(c *gin.Context) {
		query(c, p, "SELECT * FROM posts")
		query(c, p, "SELECT * FROM users WHERE id = $1", 7)
		c.JSON(http.StatusOK, gin.H{"ok": true})
		// Too late for the header, which has gone out: it must not change.
		query(c, p, "SELECT 1")
	})
	w := get(r, "/posts")
	st := w.Result().Header.Get("Server-Timing")
	if !strings.HasPrefix(st, "total;dur=") || !strings.Contains(st, `sql;dur=4.0;desc="2 queries"`) {
		t.Fatalf("Server-Timing = %q", st)
	}
	if rp := p.Recent()[0]; len(rp.Queries) != 3 || rp.Status != 200 || rp.ID != "req-1" {
		t.Fatalf("recorded %+v", rp)
	}
}

func TestServerTimingWithoutABody(t *testing.T) {
	p, r, _ := newTestApp(t, Config{})
	r.DELETE("/posts/1", func(c *gin.Context) {
		query(c, p, "DELETE FROM posts WHERE id = $1", 1)
		c.Status(http.StatusNoContent)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/posts/1", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("status %d", w.Code)
	}
	if st := w.Result().Header.Get("Server-Timing"); !strings.Contains(st, `desc="1 queries"`) {
		t.Fatalf("Server-Timing = %q", st)
	}
}

func TestServerTimingOnStringAndNotFound(t *testing.T) {
	_, r, _ := newTestApp(t, Config{})
	r.GET("/hello", func(c *gin.Context) { c.String(http.StatusOK, "hi") })
	if st := get(r, "/hello").Result().Header.Get("Server-Timing"); !strings.Contains(st, `desc="0 queries"`) {
		t.Fatalf("Server-Timing = %q", st)
	}
	if st := get(r, "/nope").Result().Header.Get("Server-Timing"); st == "" {
		t.Fatal("no Server-Timing on a 404")
	}
}

func TestSkipPaths(t *testing.T) {
	p, r, buf := newTestApp(t, Config{})
	for _, path := range []string{"/healthz", "/__profiler", "/__profiler.json"} {
		w := get(r, path)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, w.Code)
		}
		if st := w.Header().Get("Server-Timing"); st != "" {
			t.Fatalf("%s has Server-Timing %q", path, st)
		}
	}
	if n := len(p.Recent()); n != 0 {
		t.Fatalf("recorded %d skipped requests", n)
	}
	if buf.Len() != 0 {
		t.Fatalf("logged skipped requests: %s", buf)
	}

	custom := New(Config{SkipPaths: []string{"/metrics"}, Path: "/debug/sql"})
	for path, want := range map[string]bool{
		"/metrics": false, "/healthz": true, "/debug/sql": false, "/debug/sql.json": false,
		"/debug/sql/x": false, "/debug/sqlx": true, "/posts": true,
	} {
		if got := custom.Profiled(path); got != want {
			t.Errorf("Profiled(%q) = %v, want %v", path, got, want)
		}
	}
	if !New(Config{SkipPaths: []string{}}).Profiled("/healthz") {
		t.Error("an empty SkipPaths should profile /healthz")
	}
}

func TestObserveQueryOutsideARequestIsIgnored(t *testing.T) {
	p := New(Config{})
	p.ObserveQuery(context.Background(), "SELECT 1", nil, time.Millisecond, nil)
	var nilCtx context.Context
	p.ObserveQuery(nilCtx, "SELECT 1", nil, time.Millisecond, nil)
	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("FromContext found a profile on a bare context")
	}
	if len(p.Recent()) != 0 {
		t.Fatal("a statement outside a request was recorded")
	}
}

func TestObserveQueryRecordsArgsErrorsAndOffsets(t *testing.T) {
	p, r, _ := newTestApp(t, Config{})
	r.GET("/x", func(c *gin.Context) {
		time.Sleep(3 * time.Millisecond)
		p.ObserveQuery(c.Request.Context(), "SELECT $1", []any{strings.Repeat("a", 100), 42}, time.Millisecond, errors.New("boom"))
		if rp, ok := FromContext(c.Request.Context()); !ok || len(rp.Queries) != 1 {
			t.Errorf("FromContext = %+v, %v", rp, ok)
		}
		c.Status(http.StatusOK)
	})
	get(r, "/x")
	q := p.Recent()[0].Queries[0]
	if q.Err != "boom" || !strings.HasPrefix(q.Args, "[aaaa") || !strings.Contains(q.Args, "…, 42]") {
		t.Fatalf("query = %+v", q)
	}
	if q.Offset < time.Millisecond {
		t.Fatalf("offset %v, want the time before the statement started", q.Offset)
	}

	p2, r2, _ := newTestApp(t, Config{OmitArgs: true})
	r2.GET("/x", func(c *gin.Context) { query(c, p2, "SELECT $1", "secret"); c.Status(http.StatusOK) })
	get(r2, "/x")
	if a := p2.Recent()[0].Queries[0].Args; a != "" {
		t.Fatalf("OmitArgs kept %q", a)
	}
}

func TestMaxQueries(t *testing.T) {
	p, r, _ := newTestApp(t, Config{MaxQueries: 2})
	r.GET("/x", func(c *gin.Context) {
		for range 5 {
			query(c, p, "SELECT 1")
		}
		c.Status(http.StatusOK)
	})
	w := get(r, "/x")
	rp := p.Recent()[0]
	if len(rp.Queries) != 2 || rp.Dropped != 3 || rp.QueryCount() != 5 {
		t.Fatalf("kept %d, dropped %d", len(rp.Queries), rp.Dropped)
	}
	if st := w.Header().Get("Server-Timing"); !strings.Contains(st, `desc="5 queries"`) {
		t.Fatalf("Server-Timing = %q", st)
	}
}

func TestShape(t *testing.T) {
	for in, want := range map[string]string{
		"SELECT  *\n\tFROM posts\n WHERE id = $1":                            "SELECT * FROM posts WHERE id = $1",
		"select * from users where id = 42":                                  "select * from users where id = ?",
		"SELECT * FROM t WHERE name = 'O''Brien' AND x > -1.5e3":             "SELECT * FROM t WHERE name = ? AND x > -?",
		"SELECT * FROM t1 WHERE c2 IN (1, 2, 3)":                             "SELECT * FROM t1 WHERE c2 IN (?, ?, ?)",
		"-- name: ListPosts :many\nSELECT id FROM posts LIMIT $1 OFFSET $2":  "-- name: ListPosts :many SELECT id FROM posts LIMIT $1 OFFSET $2",
		"SELECT 1 -- trailing\n/* block */ FROM x":                           "SELECT ? FROM x",
		`SELECT "Col 1", ´b´ FROM "t" WHERE a = :name AND b = @p1 AND c = ?`: `SELECT "Col 1", ´b´ FROM "t" WHERE a = :name AND b = @p1 AND c = ?`,
		"SELECT x::int FROM y":                                               "SELECT x::int FROM y",
		"SELECT 'unterminated":                                               "SELECT ?",
		"SELECT \"unterminated":                                              "SELECT \"unterminated",
		"/* unterminated":                                                    "",
		"":                                                                   "",
	} {
		if got := Shape(in); got != want {
			t.Errorf("Shape(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestNPlusOne(t *testing.T) {
	q := func(sql string) Query { return Query{SQL: sql, Shape: Shape(sql)} }
	rp := RequestProfile{Queries: []Query{
		q("SELECT * FROM posts"),
		q("SELECT * FROM users WHERE id = $1"),
		q("SELECT * FROM tags WHERE post_id = 1"),
		q("SELECT * FROM users WHERE id = $1"),
		q("SELECT * FROM tags WHERE post_id = 2"),
		q("SELECT * FROM users  WHERE id = $1"),
		q("SELECT * FROM tags WHERE post_id = 3"),
		q("SELECT * FROM tags WHERE post_id = 4"),
	}}
	got := rp.NPlusOne(3)
	if len(got) != 2 || got[0] != (RepeatedQuery{"SELECT * FROM users WHERE id = $1", 3}) ||
		got[1] != (RepeatedQuery{"SELECT * FROM tags WHERE post_id = ?", 4}) {
		t.Fatalf("NPlusOne(3) = %+v", got)
	}
	if got := rp.NPlusOne(4); len(got) != 1 || got[0].Count != 4 {
		t.Fatalf("NPlusOne(4) = %+v", got)
	}
	if got := rp.NPlusOne(0); len(got) != 2 {
		t.Fatalf("NPlusOne(0) = %+v, want the floor of 2", got)
	}
	if got := (RequestProfile{}).NPlusOne(3); got != nil {
		t.Fatalf("no queries: %+v", got)
	}
}

func TestLogLine(t *testing.T) {
	p, r, buf := newTestApp(t, Config{})
	r.GET("/posts", func(c *gin.Context) {
		query(c, p, "SELECT * FROM posts")
		for i := range 4 {
			query(c, p, "SELECT * FROM users WHERE id = $1", i)
		}
		c.Status(http.StatusOK)
	})
	r.GET("/one", func(c *gin.Context) { query(c, p, "SELECT 1"); c.Status(http.StatusOK) })
	get(r, "/posts")
	get(r, "/one")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("log = %q", buf)
	}
	for _, want := range []string{"level=WARN", "GET /posts 200 in", "5 SQL", "N+1: 4x SELECT * FROM users WHERE id = $1", "n_plus_one=1", "profiler=/__profiler"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("N+1 line is missing %q: %s", want, lines[0])
		}
	}
	if !strings.Contains(lines[1], "level=INFO") || !strings.Contains(lines[1], "GET /one 200") || strings.Contains(lines[1], "N+1") {
		t.Fatalf("plain line = %s", lines[1])
	}

	var later bytes.Buffer
	p.SetLogger(slog.New(slog.NewTextHandler(&later, nil)))
	get(r, "/one")
	if !strings.Contains(later.String(), "GET /one") {
		t.Fatal("SetLogger was not used")
	}

	q, rq, qbuf := newTestApp(t, Config{Quiet: true})
	rq.GET("/one", func(c *gin.Context) { query(c, q, "SELECT 1"); c.Status(http.StatusOK) })
	get(rq, "/one")
	if qbuf.Len() != 0 {
		t.Fatalf("Quiet logged %s", qbuf)
	}
}

func TestNilProfiler(t *testing.T) {
	var p *Profiler
	r := gin.New()
	r.Use(p.Middleware())
	p.RegisterRoutes(r)
	r.GET("/x", func(c *gin.Context) {
		p.ObserveQuery(c.Request.Context(), "SELECT 1", nil, time.Millisecond, nil)
		c.Status(http.StatusOK)
	})
	if w := get(r, "/x"); w.Code != http.StatusOK || w.Header().Get("Server-Timing") != "" {
		t.Fatalf("nil profiler: %d %q", w.Code, w.Header().Get("Server-Timing"))
	}
	if w := get(r, "/__profiler"); w.Code != http.StatusNotFound {
		t.Fatalf("nil profiler mounted the dashboard: %d", w.Code)
	}
	p.SetLogger(nil)
	p.Reset()
	if p.Recent() != nil || p.Profiled("/x") || len(p.Snapshot().Requests) != 0 {
		t.Fatal("nil profiler is not empty")
	}
	h := gin.New()
	h.GET("/d", p.DashboardHandler())
	h.GET("/j", p.JSONHandler())
	if get(h, "/d").Code != http.StatusNotFound || get(h, "/j").Code != http.StatusNotFound {
		t.Fatal("nil handlers should 404")
	}
}
