package profiler

import (
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// Defaults for the zero values of [Config].
const (
	// DefaultCapacity is how many requests the dashboard keeps.
	DefaultCapacity = 100
	// DefaultNPlusOneThreshold is how many times one query shape may run in
	// a request before it is reported as N+1.
	DefaultNPlusOneThreshold = 3
	// DefaultMaxQueries is how many statements one request records; later
	// ones are counted in RequestProfile.Dropped but not kept.
	DefaultMaxQueries = 1000
	// DefaultPath is where RegisterRoutes mounts the dashboard.
	DefaultPath = "/__profiler"
	// DefaultRequestIDKey is the gin.Context key a request ID is read from.
	DefaultRequestIDKey = "request_id"
)

// DefaultSkipPaths are the paths not profiled when Config.SkipPaths is nil:
// the load balancer's health check. The dashboard is never profiled.
var DefaultSkipPaths = []string{"/healthz"}

// Config is how a Profiler behaves. Its zero value is the defaults.
type Config struct {
	// Capacity is how many finished requests are kept, newest first.
	// Zero means DefaultCapacity.
	Capacity int
	// NPlusOneThreshold is how many runs of one query shape in a request
	// mark it N+1. Zero means DefaultNPlusOneThreshold.
	NPlusOneThreshold int
	// MaxQueries caps the statements kept per request. Zero means
	// DefaultMaxQueries.
	MaxQueries int
	// Path is the dashboard's path; its JSON is at Path+".json". Empty
	// means DefaultPath. Neither is ever profiled.
	Path string
	// SkipPaths are request paths that are not profiled. Nil means
	// DefaultSkipPaths; an empty, non-nil slice skips nothing but the
	// dashboard.
	SkipPaths []string
	// Logger gets one line per request. Nil means slog.Default(). It can be
	// replaced later with SetLogger.
	Logger *slog.Logger
	// RequestIDKey is the gin.Context key holding the request ID, shown on
	// the dashboard. Empty means DefaultRequestIDKey.
	RequestIDKey string
	// OmitArgs leaves query arguments out of profiles, for a shared
	// environment where they may hold personal data.
	OmitArgs bool
	// Quiet turns off the per-request log line.
	Quiet bool
}

func (c Config) withDefaults() Config {
	if c.Capacity <= 0 {
		c.Capacity = DefaultCapacity
	}
	if c.NPlusOneThreshold <= 0 {
		c.NPlusOneThreshold = DefaultNPlusOneThreshold
	}
	if c.MaxQueries <= 0 {
		c.MaxQueries = DefaultMaxQueries
	}
	if c.Path == "" {
		c.Path = DefaultPath
	}
	c.Path = "/" + strings.Trim(c.Path, "/")
	if c.SkipPaths == nil {
		c.SkipPaths = DefaultSkipPaths
	}
	c.SkipPaths = slices.Clone(c.SkipPaths)
	if c.RequestIDKey == "" {
		c.RequestIDKey = DefaultRequestIDKey
	}
	return c
}

// Profiler records requests and the SQL they run. Build it with New. It is
// safe for concurrent use. A nil *Profiler is valid and does nothing: its
// middleware passes requests through and ObserveQuery ignores statements.
type Profiler struct {
	cfg    Config
	logger atomic.Pointer[slog.Logger]

	mu   sync.Mutex
	ring []RequestProfile
	next int
}

// New returns an empty Profiler configured by cfg.
func New(cfg Config) *Profiler {
	p := &Profiler{cfg: cfg.withDefaults()}
	p.SetLogger(cfg.Logger)
	return p
}

// Config is the configuration in effect, defaults filled in.
func (p *Profiler) Config() Config {
	c := p.cfg
	c.SkipPaths = slices.Clone(c.SkipPaths)
	c.Logger = p.log()
	return c
}

// SetLogger replaces the logger the per-request line goes to; nil means
// slog.Default(). It exists for apps that build the Profiler before their
// logger, because the query observer must be in place when the database
// pool opens.
func (p *Profiler) SetLogger(l *slog.Logger) {
	if p == nil {
		return
	}
	p.logger.Store(l)
}

func (p *Profiler) log() *slog.Logger {
	if l := p.logger.Load(); l != nil {
		return l
	}
	return slog.Default()
}

// Profiled reports whether a request path is recorded: not the dashboard,
// its JSON or anything under it, and not one of Config.SkipPaths.
func (p *Profiler) Profiled(path string) bool {
	if p == nil {
		return false
	}
	base := p.cfg.Path
	if path == base || path == base+".json" || strings.HasPrefix(path, base+"/") {
		return false
	}
	return !slices.Contains(p.cfg.SkipPaths, path)
}

// add records a finished request, overwriting the oldest once full.
func (p *Profiler) add(rp RequestProfile) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.ring) < p.cfg.Capacity {
		p.ring = append(p.ring, rp)
		return
	}
	p.ring[p.next] = rp
	p.next = (p.next + 1) % p.cfg.Capacity
}

// Recent is the recorded requests, newest first.
func (p *Profiler) Recent() []RequestProfile {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(p.ring)
	out := make([]RequestProfile, 0, n)
	for i := range n {
		// Until the ring is full the newest is the last appended; after,
		// it is the slot just before next.
		j := n - 1 - i
		if n == p.cfg.Capacity {
			j = (p.next - 1 - i + 2*n) % n
		}
		out = append(out, p.ring[j])
	}
	return out
}

// Reset forgets every recorded request.
func (p *Profiler) Reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ring, p.next = nil, 0
}
