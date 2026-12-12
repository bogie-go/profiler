package profiler

import (
	"encoding/json"
	"html/template"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// RegisterRoutes mounts the dashboard on r: GET Config.Path (HTML) and GET
// Config.Path+".json". It does nothing on a nil Profiler.
func (p *Profiler) RegisterRoutes(r gin.IRoutes) {
	if p == nil {
		return
	}
	r.GET(p.cfg.Path, p.DashboardHandler())
	r.GET(p.cfg.Path+".json", p.JSONHandler())
}

// DashboardHandler serves the dashboard page: the last requests, newest
// first, each with its SQL as a waterfall and every N+1 shape marked. The
// page is self-contained (nothing is fetched from anywhere) and everything
// from a request is escaped by html/template.
func (p *Profiler) DashboardHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		if p == nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		p.writeHeaders(c)
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'")
		c.Status(http.StatusOK)
		if err := dashboardPage.Execute(c.Writer, p.dashboardData()); err != nil {
			_ = c.Error(err)
		}
	}
}

// JSONHandler serves the same data as the dashboard as JSON, for scripts
// and tests.
func (p *Profiler) JSONHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		if p == nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		p.writeHeaders(c)
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.Status(http.StatusOK)
		enc := json.NewEncoder(c.Writer)
		enc.SetIndent("", "  ")
		if err := enc.Encode(p.Snapshot()); err != nil {
			_ = c.Error(err)
		}
	}
}

func (p *Profiler) writeHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Robots-Tag", "noindex")
}

// Snapshot is what JSONHandler serves: the settings and the recorded
// requests, newest first, durations in milliseconds.
type Snapshot struct {
	Capacity  int           `json:"capacity"`
	Threshold int           `json:"n_plus_one_threshold"`
	Requests  []JSONRequest `json:"requests"`
}

// JSONRequest is one RequestProfile in Snapshot.
type JSONRequest struct {
	ID         string          `json:"id,omitempty"`
	Method     string          `json:"method"`
	Path       string          `json:"path"`
	Status     int             `json:"status"`
	At         time.Time       `json:"at"`
	TotalMS    float64         `json:"total_ms"`
	SQLMS      float64         `json:"sql_ms"`
	QueryCount int             `json:"query_count"`
	Dropped    int             `json:"dropped,omitempty"`
	NPlusOne   []RepeatedQuery `json:"n_plus_one"`
	Queries    []JSONQuery     `json:"queries"`
}

// JSONQuery is one Query in a JSONRequest.
type JSONQuery struct {
	SQL        string  `json:"sql"`
	Shape      string  `json:"shape"`
	Args       string  `json:"args,omitempty"`
	OffsetMS   float64 `json:"offset_ms"`
	DurationMS float64 `json:"duration_ms"`
	Err        string  `json:"error,omitempty"`
	Repeated   bool    `json:"n_plus_one"`
}

// Snapshot is the recorded requests in the shape JSONHandler serves.
func (p *Profiler) Snapshot() Snapshot {
	s := Snapshot{Requests: []JSONRequest{}}
	if p == nil {
		return s
	}
	s.Capacity, s.Threshold = p.cfg.Capacity, p.cfg.NPlusOneThreshold
	for _, rp := range p.Recent() {
		repeated := rp.NPlusOne(p.cfg.NPlusOneThreshold)
		flagged := flaggedShapes(repeated)
		jr := JSONRequest{
			ID: rp.ID, Method: rp.Method, Path: rp.Path, Status: rp.Status, At: rp.At,
			TotalMS: msFloat(rp.Total), SQLMS: msFloat(rp.SQLTime()),
			QueryCount: rp.QueryCount(), Dropped: rp.Dropped,
			NPlusOne: append([]RepeatedQuery{}, repeated...), Queries: []JSONQuery{},
		}
		for _, q := range rp.Queries {
			jr.Queries = append(jr.Queries, JSONQuery{
				SQL: q.SQL, Shape: q.Shape, Args: q.Args, Err: q.Err,
				OffsetMS: msFloat(q.Offset), DurationMS: msFloat(q.Duration),
				Repeated: flagged[q.Shape],
			})
		}
		s.Requests = append(s.Requests, jr)
	}
	return s
}

// MarshalJSON keeps the field names lower-case for RepeatedQuery.
func (r RepeatedQuery) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Shape string `json:"shape"`
		Count int    `json:"count"`
	}{r.Shape, r.Count})
}

func flaggedShapes(repeated []RepeatedQuery) map[string]bool {
	flagged := make(map[string]bool, len(repeated))
	for _, r := range repeated {
		flagged[r.Shape] = true
	}
	return flagged
}

type dashboardData struct {
	Requests  []dashboardRequest
	Capacity  int
	Threshold int
	JSONPath  string
}

type dashboardRequest struct {
	RequestProfile
	When     string
	TotalMS  string
	SQLMS    string
	Repeated []RepeatedQuery
	Rows     []dashboardQuery
}

type dashboardQuery struct {
	Query
	OffsetMS string
	MS       string
	Left     float64
	Width    float64
	Repeated bool
}

func (p *Profiler) dashboardData() dashboardData {
	recent := p.Recent()
	d := dashboardData{
		Requests:  make([]dashboardRequest, 0, len(recent)),
		Capacity:  p.cfg.Capacity,
		Threshold: p.cfg.NPlusOneThreshold,
		JSONPath:  p.cfg.Path + ".json",
	}
	for _, rp := range recent {
		repeated := rp.NPlusOne(p.cfg.NPlusOneThreshold)
		flagged := flaggedShapes(repeated)
		total := max(rp.Total, time.Microsecond)
		dr := dashboardRequest{
			RequestProfile: rp,
			When:           rp.At.Format("15:04:05.000"),
			TotalMS:        ms(rp.Total),
			SQLMS:          ms(rp.SQLTime()),
			Repeated:       repeated,
		}
		for _, q := range rp.Queries {
			left := min(100*float64(q.Offset)/float64(total), 100)
			width := max(min(100*float64(q.Duration)/float64(total), 100-left), 0.5)
			dr.Rows = append(dr.Rows, dashboardQuery{
				Query: q, OffsetMS: ms(q.Offset), MS: ms(q.Duration),
				Left: left, Width: width, Repeated: flagged[q.Shape],
			})
		}
		d.Requests = append(d.Requests, dr)
	}
	return d
}

var dashboardPage = template.Must(template.New("profiler").
	Funcs(template.FuncMap{"statusClass": func(status int) int { return status / 100 }}).
	Parse(dashboardHTML))

const dashboardHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>SQL profiler</title>
<style>
  :root { color-scheme: light dark; --bg: #fafaf9; --fg: #1c1917; --muted: #78716c; --line: #e7e5e4; --bar: #2563eb; --warn: #dc2626; --card: #fff; }
  @media (prefers-color-scheme: dark) { :root { --bg: #0c0a09; --fg: #e7e5e4; --muted: #a8a29e; --line: #292524; --bar: #60a5fa; --warn: #f87171; --card: #1c1917; } }
  body { margin: 0; padding: 1.5rem; background: var(--bg); color: var(--fg); font: 14px/1.45 system-ui, sans-serif; }
  h1 { font-size: 1.25rem; margin: 0 0 .25rem; }
  p.lede { color: var(--muted); margin: 0 0 1rem; }
  input { font: inherit; padding: .35rem .5rem; width: 18rem; max-width: 100%; margin-bottom: 1rem; border: 1px solid var(--line); border-radius: 6px; background: var(--card); color: var(--fg); }
  details { background: var(--card); border: 1px solid var(--line); border-radius: 8px; margin-bottom: .5rem; }
  details.nplus1 { border-color: var(--warn); }
  summary { cursor: pointer; padding: .5rem .75rem; display: flex; gap: .75rem; align-items: baseline; flex-wrap: wrap; }
  .method { font-weight: 600; min-width: 3.5rem; }
  .path { font-family: ui-monospace, monospace; flex: 1; }
  .num, .when { color: var(--muted); font-variant-numeric: tabular-nums; }
  .s2 { color: #16a34a; } .s3 { color: #0891b2; } .s4 { color: #d97706; } .s5 { color: var(--warn); }
  .badge { color: #fff; background: var(--warn); border-radius: 4px; padding: 0 .4rem; font-size: 12px; font-weight: 600; }
  .body { padding: 0 .75rem .75rem; }
  .warn { color: var(--warn); margin: .25rem 0 .5rem; }
  table { width: 100%; border-collapse: collapse; }
  td { border-top: 1px solid var(--line); padding: .35rem .25rem; vertical-align: top; }
  td.ms { white-space: nowrap; text-align: right; width: 5rem; font-variant-numeric: tabular-nums; }
  td.track { width: 30%; }
  .lane { position: relative; height: .7rem; background: var(--line); border-radius: 3px; margin-top: .3rem; }
  .bar { position: absolute; top: 0; bottom: 0; background: var(--bar); border-radius: 3px; }
  tr.repeat .bar { background: var(--warn); }
  tr.repeat code.shape { color: var(--warn); }
  code { font-family: ui-monospace, monospace; font-size: 12.5px; white-space: pre-wrap; word-break: break-word; }
  .args, .err { display: block; color: var(--muted); }
  .err { color: var(--warn); }
  .empty { color: var(--muted); padding: 2rem 0; }
</style>
</head>
<body>
<h1>SQL profiler</h1>
<p class="lede">The last {{.Capacity}} requests, newest first. A query shape that runs {{.Threshold}} or more times in one request is marked N+1. Reload for new requests; the same data is at <a href="{{.JSONPath}}">{{.JSONPath}}</a>.</p>
<input id="filter" type="search" placeholder="Filter by path" autocomplete="off">
{{range .Requests}}
<details class="request{{if .Repeated}} nplus1{{end}}" data-path="{{.Path}}">
  <summary>
    <span class="method">{{.Method}}</span>
    <span class="path">{{.Path}}</span>
    <span class="s{{statusClass .Status}}">{{.Status}}</span>
    <span class="num">{{.TotalMS}} ms</span>
    <span class="num">{{.QueryCount}} SQL · {{.SQLMS}} ms</span>
    {{if .Repeated}}<span class="badge">N+1</span>{{end}}
    <span class="when">{{.When}}</span>
  </summary>
  <div class="body">
    {{range .Repeated}}<p class="warn">N+1: {{.Count}}× <code>{{.Shape}}</code></p>{{end}}
    {{if .Rows}}
    <table>
      {{range .Rows}}
      <tr class="{{if .Repeated}}repeat{{end}}">
        <td class="ms">+{{.OffsetMS}}</td>
        <td class="ms">{{.MS}} ms</td>
        <td class="track"><div class="lane"><div class="bar" style="left: {{printf "%.2f" .Left}}%; width: {{printf "%.2f" .Width}}%"></div></div></td>
        <td><code class="shape">{{.Shape}}</code>{{if .Args}}<code class="args">{{.Args}}</code>{{end}}{{if .Err}}<code class="err">{{.Err}}</code>{{end}}</td>
      </tr>
      {{end}}
    </table>
    {{if .Dropped}}<p class="num">…and {{.Dropped}} more not kept.</p>{{end}}
    {{else}}<p class="num">No SQL.</p>{{end}}
  </div>
</details>
{{else}}
<p class="empty">Nothing recorded yet. Make a request to the app, then reload this page.</p>
{{end}}
<script>
  (function () {
    var input = document.getElementById("filter");
    input.addEventListener("input", function () {
      var q = input.value.toLowerCase();
      document.querySelectorAll("details.request").forEach(function (d) {
        d.style.display = d.dataset.path.toLowerCase().indexOf(q) === -1 ? "none" : "";
      });
    });
  })();
</script>
</body>
</html>
`
