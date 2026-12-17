package telemetry

import (
	"sort"
	"sync"
	"time"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/helpers"
)

// API call statistics are aggregated in memory and flushed on a fixed
// interval, one event per (method, route, status, error class, error kind).
//
// Privacy: only fixed vocabularies and numbers leave the machine. The key is
// built from the route *template* (never the raw URL), the status code and two
// labels from a closed set (see ClassifyApiError). Error messages, ids, hosts,
// users and paths are never stored here.

const (
	// ApiStatsFlushInterval is how often aggregated API stats are sent.
	ApiStatsFlushInterval = 5 * time.Minute

	// maxApiStatKeys bounds memory if the key space ever explodes; extra keys
	// are folded into a single overflow bucket.
	maxApiStatKeys = 2000

	// UnmatchedRoute is reported when no route template is known.
	UnmatchedRoute = "unmatched"
	overflowRoute  = "overflow"
)

// Upper bounds, in milliseconds, of the latency histogram buckets. A final
// implicit bucket holds everything above the last bound.
var apiLatencyBoundsMs = []float64{25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000}

type apiStatKey struct {
	Method string
	Route  string
	Status int
	Class  string
	Kind   string
}

// latencyStat is a count, sum, max and fixed-bucket histogram of durations.
type latencyStat struct {
	count   int
	sumMs   float64
	maxMs   float64
	buckets []int
}

func (s *latencyStat) add(ms float64) {
	s.count++
	s.sumMs += ms
	if ms > s.maxMs {
		s.maxMs = ms
	}
	s.buckets[sort.SearchFloat64s(apiLatencyBoundsMs, ms)]++
}

// percentile returns an upper-bound estimate (the bucket's upper edge) of the
// given quantile, capped at the observed maximum.
func (s *latencyStat) percentile(q float64) float64 {
	if s.count == 0 {
		return 0
	}
	rank := int(q*float64(s.count) + 0.9999)
	if rank < 1 {
		rank = 1
	}
	seen := 0
	for i, n := range s.buckets {
		seen += n
		if seen >= rank {
			if i >= len(apiLatencyBoundsMs) || apiLatencyBoundsMs[i] > s.maxMs {
				return s.maxMs
			}
			return apiLatencyBoundsMs[i]
		}
	}
	return s.maxMs
}

// statsAggregator aggregates durations per key. Safe for concurrent use.
type statsAggregator[K comparable] struct {
	mu       sync.Mutex
	stats    map[K]*latencyStat
	started  time.Time
	maxKeys  int
	overflow func(K) K
}

func newStatsAggregator[K comparable](maxKeys int, overflow func(K) K) *statsAggregator[K] {
	return &statsAggregator[K]{
		stats:    make(map[K]*latencyStat),
		started:  time.Now(),
		maxKeys:  maxKeys,
		overflow: overflow,
	}
}

func (a *statsAggregator[K]) record(key K, duration time.Duration) {
	ms := float64(duration) / float64(time.Millisecond)

	a.mu.Lock()
	defer a.mu.Unlock()

	s, ok := a.stats[key]
	if !ok {
		if len(a.stats) >= a.maxKeys {
			key = a.overflow(key)
			s, ok = a.stats[key]
		}
		if !ok {
			s = &latencyStat{buckets: make([]int, len(apiLatencyBoundsMs)+1)}
			a.stats[key] = s
		}
	}
	s.add(ms)
}

type statSnapshot[K comparable] struct {
	key           K
	count         int
	avgMs         float64
	p50Ms         float64
	p95Ms         float64
	maxMs         float64
	windowSeconds int
}

// drain returns the current aggregate and resets it.
func (a *statsAggregator[K]) drain() []statSnapshot[K] {
	a.mu.Lock()
	stats := a.stats
	started := a.started
	a.stats = make(map[K]*latencyStat)
	a.started = time.Now()
	a.mu.Unlock()

	window := int(time.Since(started).Seconds())
	out := make([]statSnapshot[K], 0, len(stats))
	for key, s := range stats {
		out = append(out, statSnapshot[K]{
			key:           key,
			count:         s.count,
			avgMs:         round1(s.sumMs / float64(s.count)),
			p50Ms:         s.percentile(0.50),
			p95Ms:         s.percentile(0.95),
			maxMs:         round1(s.maxMs),
			windowSeconds: window,
		})
	}
	return out
}

func round1(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}

var apiStats = newApiStatsAggregator()

func newApiStatsAggregator() *statsAggregator[apiStatKey] {
	return newStatsAggregator(maxApiStatKeys, func(k apiStatKey) apiStatKey {
		return apiStatKey{Route: overflowRoute, Class: k.Class, Kind: k.Kind}
	})
}

// RecordApiCall adds one finished request to the aggregate. It is cheap and
// safe for concurrent use. It is a no-op when telemetry is disabled.
func RecordApiCall(method, route string, status int, class, kind string, duration time.Duration) {
	if !Get().EnableTelemetry {
		return
	}
	apiStats.record(apiStatKey{Method: method, Route: route, Status: status, Class: class, Kind: kind}, duration)
}

// FlushApiStats sends the aggregate collected since the last flush.
func FlushApiStats(ctx basecontext.ApiContext) {
	svc := Get()
	if !svc.EnableTelemetry {
		return
	}

	for _, snap := range apiStats.drain() {
		properties := map[string]interface{}{
			"method":         snap.key.Method,
			"route":          snap.key.Route,
			"status_code":    snap.key.Status,
			"error_class":    snap.key.Class,
			"error_kind":     snap.key.Kind,
			"count":          snap.count,
			"avg_ms":         snap.avgMs,
			"p50_ms":         snap.p50Ms,
			"p95_ms":         snap.p95Ms,
			"max_ms":         snap.maxMs,
			"window_seconds": snap.windowSeconds,
		}
		svc.TrackEvent(NewTelemetryItem(ctx, EventApiStats, properties, nil))
	}
}

var (
	reporterMu   sync.Mutex
	reporterStop chan struct{}
	reporterDone chan struct{}
)

// StartApiStatsReporter flushes the aggregate every ApiStatsFlushInterval until
// StopApiStatsReporter is called. Calling it twice is a no-op.
func StartApiStatsReporter(ctx basecontext.ApiContext) {
	reporterMu.Lock()
	defer reporterMu.Unlock()
	if reporterStop != nil || !Get().EnableTelemetry {
		return
	}

	stop := make(chan struct{})
	done := make(chan struct{})
	reporterStop, reporterDone = stop, done
	helpers.SetCommandObserver(ObserveCommand)

	go func() {
		defer close(done)
		ticker := time.NewTicker(ApiStatsFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				FlushApiStats(ctx)
				FlushCommandStats(ctx)
			case <-stop:
				return
			}
		}
	}()
}

// StopApiStatsReporter stops the reporter and sends what is left.
func StopApiStatsReporter(ctx basecontext.ApiContext) {
	reporterMu.Lock()
	stop, done := reporterStop, reporterDone
	reporterStop, reporterDone = nil, nil
	reporterMu.Unlock()
	helpers.SetCommandObserver(nil)

	if stop != nil {
		close(stop)
		<-done
	}
	FlushApiStats(ctx)
	FlushCommandStats(ctx)
	Get().Flush()
}
