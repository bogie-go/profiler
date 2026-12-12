package profiler_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bogie-go/profiler"
)

func Example() {
	gin.SetMode(gin.TestMode)

	// Build it only where it is on; nil everywhere else.
	var prof *profiler.Profiler
	if profiler.Enabled("development", "", "") {
		prof = profiler.New(profiler.Config{Quiet: true})
	}

	// Whatever runs the SQL reports each finished statement. In a Bogie
	// app that is adapter.WithQueryObserver(prof.ObserveQuery); with pgx it
	// is a pgx.QueryTracer's TraceQueryEnd.
	runQuery := func(ctx context.Context, sql string, args ...any) {
		prof.ObserveQuery(ctx, sql, args, time.Millisecond, nil)
	}

	r := gin.New()
	r.Use(prof.Middleware())
	prof.RegisterRoutes(r)
	r.GET("/posts", func(c *gin.Context) {
		for id := range 3 {
			runQuery(c.Request.Context(), "SELECT * FROM users WHERE id = $1", id)
		}
		c.JSON(http.StatusOK, gin.H{"posts": []string{}})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/posts", nil))

	rp := prof.Recent()[0]
	fmt.Println(rp.Method, rp.Path, rp.Status, rp.QueryCount(), "queries")
	fmt.Println(rp.NPlusOne(3)[0].Count, "x", rp.NPlusOne(3)[0].Shape)
	fmt.Println(w.Header().Get("Server-Timing") != "")
	// Output:
	// GET /posts 200 3 queries
	// 3 x SELECT * FROM users WHERE id = $1
	// true
}
