package profiler

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// Middleware profiles every request but the dashboard and Config.SkipPaths:
// it puts the request's profile on c.Request.Context() for ObserveQuery to
// find, sets Server-Timing just before the headers go out, records the
// request and logs one line for it. On a nil Profiler it passes requests
// straight through.
//
// Use it early, before the handlers whose SQL it should see.
func (p *Profiler) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if p == nil || !p.Profiled(c.Request.URL.Path) {
			c.Next()
			return
		}
		lp := &live{max: p.cfg.MaxQueries, p: RequestProfile{
			Method: c.Request.Method,
			Path:   c.Request.URL.Path,
			At:     time.Now(),
		}}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), profileKey{}, lp))
		w := &timingWriter{ResponseWriter: c.Writer, profile: lp}
		c.Writer = w
		c.Next()
		// A handler that only set a status has not written yet: Gin sends
		// the headers after the chain returns, so there is still time.
		w.timing()

		id := c.GetString(p.cfg.RequestIDKey)
		if id == "" {
			id = c.Writer.Header().Get("X-Request-ID")
		}
		lp.mu.Lock()
		lp.p.ID = id
		lp.p.Status = c.Writer.Status()
		lp.p.Total = time.Since(lp.p.At)
		lp.mu.Unlock()
		done := lp.snapshot()
		p.add(done)
		p.logRequest(c.Request.Context(), done)
	}
}

// logRequest is the request's line: info, or a warning naming the worst
// repeated shape when the request ran one N+1 times.
func (p *Profiler) logRequest(ctx context.Context, rp RequestProfile) {
	if p.cfg.Quiet {
		return
	}
	log := p.log()
	msg := fmt.Sprintf("%s %s %d in %sms · %d SQL (%sms)", rp.Method, rp.Path, rp.Status, ms(rp.Total), rp.QueryCount(), ms(rp.SQLTime()))
	repeated := rp.NPlusOne(p.cfg.NPlusOneThreshold)
	if len(repeated) == 0 {
		log.InfoContext(ctx, msg, "profiler", p.cfg.Path)
		return
	}
	worst := repeated[0]
	for _, r := range repeated[1:] {
		if r.Count > worst.Count {
			worst = r
		}
	}
	log.WarnContext(ctx, msg+fmt.Sprintf(" · N+1: %dx %s", worst.Count, clip(worst.Shape, 120)),
		"profiler", p.cfg.Path, "n_plus_one", len(repeated))
}

// timingWriter sets Server-Timing just before the headers go out: after
// c.Next() is too late for a handler that wrote a body, because c.JSON has
// already sent them.
type timingWriter struct {
	gin.ResponseWriter
	profile *live
}

func (w *timingWriter) timing() {
	if w.Written() {
		return
	}
	rp := w.profile.snapshot()
	w.Header().Set("Server-Timing", rp.ServerTiming(time.Since(rp.At)))
}

// WriteHeader only records the status in Gin; the headers go out on the
// first write, so Server-Timing is set there, not here.

func (w *timingWriter) WriteHeaderNow() {
	w.timing()
	w.ResponseWriter.WriteHeaderNow()
}

func (w *timingWriter) Write(b []byte) (int, error) {
	w.timing()
	return w.ResponseWriter.Write(b)
}

func (w *timingWriter) WriteString(s string) (int, error) {
	w.timing()
	return w.ResponseWriter.WriteString(s)
}

func (w *timingWriter) Flush() {
	w.timing()
	w.ResponseWriter.Flush()
}

// Unwrap lets http.ResponseController reach the writer underneath.
func (w *timingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
