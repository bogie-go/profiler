package profiler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestDashboardHTML(t *testing.T) {
	p, r, _ := newTestApp(t, Config{})
	r.GET("/posts", func(c *gin.Context) {
		query(c, p, "SELECT * FROM posts")
		for i := range 3 {
			query(c, p, "SELECT * FROM users WHERE id = $1", i)
		}
		c.JSON(http.StatusOK, gin.H{})
	})
	get(r, "/posts")
	get(r, "/empty")

	w := get(r, "/__profiler")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("status %d, type %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("headers = %v", w.Header())
	}
	body := w.Body.String()
	for _, want := range []string{
		"<title>SQL profiler</title>", "The last 100 requests", "3 or more times",
		`<span class="path">/posts</span>`, `<span class="badge">N+1</span>`,
		"N+1: 3× <code>SELECT * FROM users WHERE id = $1</code>", `<tr class="repeat">`,
		`<code class="args">[0]</code>`, "4 SQL", `<span class="s2">200</span>`, `<span class="s4">404</span>`,
		`href="/__profiler.json"`, "left: ", "width: ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard is missing %q", want)
		}
	}
	if strings.Contains(body, "ZgotmplZ") {
		t.Error("html/template rejected a value in the page")
	}
	// Newest first.
	if strings.Index(body, `"path">/empty<`) > strings.Index(body, `"path">/posts<`) {
		t.Error("dashboard is not newest first")
	}
}

func TestDashboardEscapes(t *testing.T) {
	p, r, _ := newTestApp(t, Config{})
	r.NoRoute(func(c *gin.Context) {
		query(c, p, "SELECT '<script>alert(1)</script>' AS x", "<img src=x onerror=alert(1)>")
		c.Status(http.StatusNotFound)
	})
	get(r, "/%3Cscript%3Ealert(1)%3C/script%3E")
	body := get(r, "/__profiler").Body.String()
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "<img src=x") {
		t.Fatalf("dashboard did not escape request data:\n%s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") || !strings.Contains(body, "&lt;img src=x") {
		t.Fatal("escaped request data is missing")
	}
}

func TestDashboardEmpty(t *testing.T) {
	_, r, _ := newTestApp(t, Config{Capacity: 7, NPlusOneThreshold: 5})
	body := get(r, "/__profiler").Body.String()
	for _, want := range []string{"Nothing recorded yet", "The last 7 requests", "5 or more times"} {
		if !strings.Contains(body, want) {
			t.Errorf("empty dashboard is missing %q", want)
		}
	}
}

func TestDashboardJSON(t *testing.T) {
	p, r, _ := newTestApp(t, Config{})
	r.GET("/posts", func(c *gin.Context) {
		for i := range 3 {
			query(c, p, "SELECT * FROM users WHERE id = $1", i)
		}
		query(c, p, "SELECT 1")
		c.Status(http.StatusOK)
	})
	get(r, "/posts")
	w := get(r, "/__profiler.json")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("status %d, type %q", w.Code, w.Header().Get("Content-Type"))
	}
	var got struct {
		Capacity  int `json:"capacity"`
		Threshold int `json:"n_plus_one_threshold"`
		Requests  []struct {
			ID         string `json:"id"`
			Path       string `json:"path"`
			Status     int    `json:"status"`
			QueryCount int    `json:"query_count"`
			NPlusOne   []struct {
				Shape string `json:"shape"`
				Count int    `json:"count"`
			} `json:"n_plus_one"`
			Queries []struct {
				SQL        string  `json:"sql"`
				DurationMS float64 `json:"duration_ms"`
				Repeated   bool    `json:"n_plus_one"`
			} `json:"queries"`
		} `json:"requests"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Capacity != 100 || got.Threshold != 3 || len(got.Requests) != 1 {
		t.Fatalf("json = %+v", got)
	}
	req := got.Requests[0]
	if req.Path != "/posts" || req.Status != 200 || req.QueryCount != 4 || req.ID != "req-1" {
		t.Fatalf("request = %+v", req)
	}
	if len(req.NPlusOne) != 1 || req.NPlusOne[0].Count != 3 || req.NPlusOne[0].Shape != "SELECT * FROM users WHERE id = $1" {
		t.Fatalf("n_plus_one = %+v", req.NPlusOne)
	}
	if len(req.Queries) != 4 || !req.Queries[0].Repeated || req.Queries[3].Repeated || req.Queries[0].DurationMS != 2 {
		t.Fatalf("queries = %+v", req.Queries)
	}

	_, empty, _ := newTestApp(t, Config{})
	if body := get(empty, "/__profiler.json").Body.String(); !strings.Contains(body, `"requests": []`) {
		t.Fatalf("empty json = %s", body)
	}
}
