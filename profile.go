package profiler

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Query is one statement a request ran.
type Query struct {
	SQL      string        // as it was run
	Shape    string        // Shape(SQL): what N+1 detection compares
	Args     string        // the arguments, printed and clipped; empty with Config.OmitArgs
	Offset   time.Duration // from the start of the request to the start of the statement
	Duration time.Duration
	Err      string // the statement's error, if it failed
}

// RequestProfile is one request: what it asked for, how it ended and the SQL
// it ran.
type RequestProfile struct {
	ID      string // the request ID, when the app sets one (Config.RequestIDKey)
	Method  string
	Path    string
	Status  int
	At      time.Time
	Total   time.Duration
	Queries []Query
	Dropped int // statements past Config.MaxQueries, counted but not kept
}

// SQLTime is the time spent in the database, summed over the kept queries.
func (rp RequestProfile) SQLTime() time.Duration {
	var total time.Duration
	for _, q := range rp.Queries {
		total += q.Duration
	}
	return total
}

// QueryCount is how many statements the request ran, dropped ones included.
func (rp RequestProfile) QueryCount() int { return len(rp.Queries) + rp.Dropped }

// RepeatedQuery is a query shape and how many times it ran.
type RepeatedQuery struct {
	Shape string
	Count int
}

// NPlusOne lists every shape that ran threshold times or more, in the order
// each first ran. A threshold below 2 is treated as 2.
func (rp RequestProfile) NPlusOne(threshold int) []RepeatedQuery {
	threshold = max(threshold, 2)
	counts := map[string]int{}
	var order []string
	for _, q := range rp.Queries {
		if counts[q.Shape] == 0 {
			order = append(order, q.Shape)
		}
		counts[q.Shape]++
	}
	var out []RepeatedQuery
	for _, shape := range order {
		if counts[shape] >= threshold {
			out = append(out, RepeatedQuery{Shape: shape, Count: counts[shape]})
		}
	}
	return out
}

// ServerTiming is the Server-Timing header value for a request that has
// taken total so far.
func (rp RequestProfile) ServerTiming(total time.Duration) string {
	return fmt.Sprintf("total;dur=%s, sql;dur=%s;desc=\"%d queries\"", ms(total), ms(rp.SQLTime()), rp.QueryCount())
}

// live is a request's profile while it runs, on its context. Statements can
// finish on other goroutines than the handler's, so every access holds mu.
type live struct {
	mu  sync.Mutex
	p   RequestProfile
	max int
}

type profileKey struct{}

func liveFrom(ctx context.Context) *live {
	if ctx == nil {
		return nil
	}
	lp, _ := ctx.Value(profileKey{}).(*live)
	return lp
}

// FromContext is the profile so far of the request ctx belongs to, and
// whether that request is being profiled at all.
func FromContext(ctx context.Context) (RequestProfile, bool) {
	lp := liveFrom(ctx)
	if lp == nil {
		return RequestProfile{}, false
	}
	return lp.snapshot(), true
}

func (lp *live) snapshot() RequestProfile {
	lp.mu.Lock()
	defer lp.mu.Unlock()
	rp := lp.p
	rp.Queries = append([]Query(nil), lp.p.Queries...)
	return rp
}

// ObserveQuery records a finished statement against the request ctx belongs
// to. Its signature is a query observer's: pass p.ObserveQuery wherever the
// app reports each statement with its context, arguments, duration and
// error (in a Bogie app, adapter.WithQueryObserver). A statement run outside
// a profiled request, at boot or from a job, is ignored, as is everything on
// a nil Profiler. It is cheap and safe to call concurrently.
func (p *Profiler) ObserveQuery(ctx context.Context, sql string, args []any, d time.Duration, err error) {
	if p == nil {
		return
	}
	lp := liveFrom(ctx)
	if lp == nil {
		return
	}
	end := time.Now()
	lp.mu.Lock()
	defer lp.mu.Unlock()
	if len(lp.p.Queries) >= lp.max {
		lp.p.Dropped++
		return
	}
	q := Query{SQL: sql, Shape: Shape(sql), Duration: d, Offset: max(end.Sub(lp.p.At)-d, 0)}
	if !p.cfg.OmitArgs {
		q.Args = formatArgs(args)
	}
	if err != nil {
		q.Err = err.Error()
	}
	lp.p.Queries = append(lp.p.Queries, q)
}

// Shape is a statement normalized so the same query compares equal however
// it is written or whatever values it carries: whitespace is collapsed,
// comments other than a leading sqlc "-- name:" line are dropped, and
// string and number literals become "?". Placeholders ($1, ?, :name) and
// quoted identifiers stay as they are.
func Shape(sql string) string {
	var b strings.Builder
	b.Grow(len(sql))
	space := false
	emit := func(s string) {
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteString(s)
	}
	n := len(sql)
	for i := 0; i < n; {
		c := sql[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			space = true
			i++
		case c == '-' && i+1 < n && sql[i+1] == '-':
			end := strings.IndexByte(sql[i:], '\n')
			if end < 0 {
				end = n - i
			}
			comment := strings.TrimSpace(sql[i : i+end])
			if b.Len() == 0 && strings.HasPrefix(comment, "-- name:") {
				emit(strings.Join(strings.Fields(comment), " "))
			}
			space = true
			i += end
		case c == '/' && i+1 < n && sql[i+1] == '*':
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				i = n
			} else {
				i += end + 4
			}
			space = true
		case c == '\'':
			j := i + 1
			for j < n {
				if sql[j] == '\'' {
					if j+1 < n && sql[j+1] == '\'' {
						j += 2
						continue
					}
					break
				}
				j++
			}
			emit("?")
			i = min(j+1, n)
		case c == '"' || c == '`':
			j := strings.IndexByte(sql[i+1:], c)
			if j < 0 {
				j = n - i - 1
			}
			emit(sql[i:min(i+j+2, n)])
			i += j + 2
		case isDigit(c):
			// Identifiers and placeholders are read whole below, so a digit
			// that starts a token is a number literal.
			j := i
			for j < n && (isDigit(sql[j]) || sql[j] == '.' || sql[j] == 'e' || sql[j] == 'E' ||
				((sql[j] == '+' || sql[j] == '-') && (sql[j-1] == 'e' || sql[j-1] == 'E'))) {
				j++
			}
			emit("?")
			i = j
		case identByte(c):
			j := i + 1
			for j < n && identByte(sql[j]) {
				j++
			}
			emit(sql[i:j])
			i = j
		default:
			emit(sql[i : i+1])
			i++
		}
	}
	return b.String()
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// identByte is a byte that can be part of an identifier or a placeholder
// ($1, :name): a number right after one is part of it, not a literal.
func identByte(c byte) bool {
	return c == '_' || c == '$' || c == ':' || c == '@' || isDigit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// ms is a duration in milliseconds with one decimal.
func ms(d time.Duration) string {
	return fmt.Sprintf("%.1f", float64(d.Microseconds())/1000)
}

func msFloat(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func formatArgs(args []any) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = clip(fmt.Sprintf("%v", a), 60)
	}
	return clip("["+strings.Join(parts, ", ")+"]", 300)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
