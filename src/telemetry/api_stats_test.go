package telemetry

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
)

func TestRouteTemplate(t *testing.T) {
	router := mux.NewRouter()
	var got string
	router.HandleFunc("/api/v1/orchestrator/machines/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		got = RouteTemplate(r)
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/orchestrator/machines/abc-123/status", nil))
	assert.Equal(t, "/api/v1/orchestrator/machines/{id}/status", got)

	// no template: never fall back to the raw path, it can contain ids
	assert.Equal(t, UnmatchedRoute, RouteTemplate(httptest.NewRequest("GET", "/machines/abc-123", nil)))
}

func TestClassifyApiError(t *testing.T) {
	tests := []struct {
		status      int
		msg         string
		class, kind string
	}{
		{200, "", ErrorClassNone, ErrorKindNone},
		{401, "bad token", ErrorClassAuth, ErrorKindAuth},
		{403, "", ErrorClassAuth, ErrorKindAuth},
		{404, "vm abc not found", ErrorClassClient, ErrorKindNotFound},
		{400, "invalid body", ErrorClassClient, ErrorKindValidation},
		{409, "exists", ErrorClassClient, ErrorKindConflict},
		{500, "prlctl exited with 1", ErrorClassServer, ErrorKindParallels},
		{500, "context deadline exceeded", ErrorClassServer, ErrorKindTimeout},
		{502, "dial tcp: connection refused", ErrorClassServer, ErrorKindHostUnreach},
		{500, "sqlite: database is locked", ErrorClassServer, ErrorKindDatabase},
		{500, "s3 upload failed", ErrorClassServer, ErrorKindCatalog},
		{500, "something odd", ErrorClassServer, ErrorKindOther},
	}
	for _, tc := range tests {
		class, kind := ClassifyApiError(tc.status, tc.msg)
		assert.Equal(t, tc.class, class, tc.msg)
		assert.Equal(t, tc.kind, kind, tc.msg)
	}
}

func TestResponseRecorder_TagAndResult(t *testing.T) {
	rec := NewResponseRecorder(httptest.NewRecorder())
	TagApiError(rec, 500, "prlctl failed")
	rec.WriteHeader(500)
	status, class, kind := rec.Result()
	assert.Equal(t, 500, status)
	assert.Equal(t, ErrorClassServer, class)
	assert.Equal(t, ErrorKindParallels, kind)

	// untagged: classified from status alone, default 200
	rec = NewResponseRecorder(httptest.NewRecorder())
	status, class, _ = rec.Result()
	assert.Equal(t, 200, status)
	assert.Equal(t, ErrorClassNone, class)
}

func TestApiStatsAggregator(t *testing.T) {
	a := newApiStatsAggregator()
	key := apiStatKey{Method: "GET", Route: "/x/{id}", Status: 200, Class: ErrorClassNone, Kind: ErrorKindNone}
	for i := 0; i < 100; i++ {
		a.record(key, 10*time.Millisecond)
	}
	a.record(key, 2*time.Second)

	snaps := a.drain()
	assert.Len(t, snaps, 1)
	s := snaps[0]
	assert.Equal(t, 101, s.count)
	assert.Equal(t, 25.0, s.p50Ms)
	assert.Equal(t, 25.0, s.p95Ms)
	assert.InDelta(t, 2000, s.maxMs, 1)
	assert.Empty(t, a.drain(), "drain resets the aggregate")
}

func TestApiStatsAggregator_BoundsKeys(t *testing.T) {
	a := newApiStatsAggregator()
	for i := 0; i < maxApiStatKeys+50; i++ {
		a.record(apiStatKey{Method: "GET", Route: "/r", Status: 200 + i}, time.Millisecond)
	}
	assert.LessOrEqual(t, len(a.stats), maxApiStatKeys+8)
}
