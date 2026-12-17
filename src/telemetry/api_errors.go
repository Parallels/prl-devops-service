package telemetry

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/gorilla/mux"
)

// Error classes: who is most likely responsible.
const (
	ErrorClassNone   = "none"
	ErrorClassClient = "client" // bad input, missing resource, conflicts
	ErrorClassAuth   = "auth"   // 401 / 403
	ErrorClassServer = "server" // 5xx: our instability
)

// Error kinds: a closed vocabulary describing the probable root cause. Only
// these labels are ever sent, never the error text they were derived from.
const (
	ErrorKindNone           = "none"
	ErrorKindPanic          = "panic"
	ErrorKindTimeout        = "timeout"
	ErrorKindDatabase       = "database"
	ErrorKindParallels      = "parallels_desktop"
	ErrorKindHostUnreach    = "host_unreachable"
	ErrorKindCatalog        = "catalog_provider"
	ErrorKindDisk           = "disk_or_filesystem"
	ErrorKindValidation     = "validation"
	ErrorKindNotFound       = "not_found"
	ErrorKindConflict       = "conflict"
	ErrorKindAuth           = "auth"
	ErrorKindRateLimited    = "rate_limited"
	ErrorKindOther          = "other"
	ErrorKindUnclassified4x = "client_other"
)

// ClassifyApiError maps a status code and the (local only) error message to a
// class and kind from the closed vocabularies above. The message is inspected
// on this machine and discarded.
func ClassifyApiError(status int, message string) (class, kind string) {
	if status < 400 {
		return ErrorClassNone, ErrorKindNone
	}

	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrorClassAuth, ErrorKindAuth
	case status >= 500:
		class = ErrorClassServer
	default:
		class = ErrorClassClient
	}

	msg := strings.ToLower(message)
	contains := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(msg, w) {
				return true
			}
		}
		return false
	}

	switch {
	case contains("panic", "runtime error", "nil pointer"):
		return class, ErrorKindPanic
	case contains("timeout", "timed out", "deadline exceeded"):
		return class, ErrorKindTimeout
	case contains("connection refused", "no such host", "unreachable", "connection reset", "host is down", "no route to host"):
		return class, ErrorKindHostUnreach
	case contains("database", "sqlite", "sql:", "postgres", "gorm", "constraint failed", "deadlock"):
		return class, ErrorKindDatabase
	case contains("prlctl", "prlsrvctl", "parallels desktop", "prl_"):
		return class, ErrorKindParallels
	case contains("catalog", "s3", "artifactory", "azure", "bucket", "manifest"):
		return class, ErrorKindCatalog
	case contains("no space left", "permission denied", "read-only file system", "disk"):
		return class, ErrorKindDisk
	}

	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return class, ErrorKindValidation
	case http.StatusNotFound:
		return class, ErrorKindNotFound
	case http.StatusConflict:
		return class, ErrorKindConflict
	case http.StatusTooManyRequests:
		return class, ErrorKindRateLimited
	}
	if class == ErrorClassClient {
		return class, ErrorKindUnclassified4x
	}
	return class, ErrorKindOther
}

// ResponseRecorder wraps a ResponseWriter to capture the status code and the
// error classification set by the error helpers. It forwards Flush and Hijack
// so streaming and websocket upgrades keep working.
type ResponseRecorder struct {
	http.ResponseWriter
	status int
	class  string
	kind   string
	tagged bool
}

func NewResponseRecorder(w http.ResponseWriter) *ResponseRecorder {
	return &ResponseRecorder{ResponseWriter: w, status: http.StatusOK}
}

func (r *ResponseRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *ResponseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *ResponseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *ResponseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := r.ResponseWriter.(http.Hijacker); ok {
		r.status = http.StatusSwitchingProtocols
		return h.Hijack()
	}
	return nil, nil, fmt.Errorf("underlying ResponseWriter does not support hijacking")
}

func (r *ResponseRecorder) setError(class, kind string) {
	r.class, r.kind, r.tagged = class, kind, true
}

// Result returns the status and the error labels for the finished request.
func (r *ResponseRecorder) Result() (status int, class, kind string) {
	if r.tagged {
		return r.status, r.class, r.kind
	}
	class, kind = ClassifyApiError(r.status, "")
	return r.status, class, kind
}

type errorTagger interface {
	setError(class, kind string)
}

// TagApiError records the classification of an error response on the request's
// recorder, if there is one. It walks wrapped writers and is a no-op otherwise.
func TagApiError(w http.ResponseWriter, status int, message string) {
	class, kind := ClassifyApiError(status, message)
	for i := 0; i < 8 && w != nil; i++ {
		if t, ok := w.(errorTagger); ok {
			t.setError(class, kind)
			return
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = u.Unwrap()
	}
}

// TrackPanic reports a recovered panic immediately. Only the route template,
// method and the Go type of the panic value are sent: never its text or stack.
func TrackPanic(ctx basecontext.ApiContext, method, route string, recovered interface{}) {
	svc := Get()
	if !svc.EnableTelemetry {
		return
	}
	properties := map[string]interface{}{
		"method":     method,
		"route":      route,
		"panic_type": fmt.Sprintf("%T", recovered),
	}
	svc.TrackEvent(NewTelemetryItem(ctx, EventApiPanic, properties, nil))
}

// RouteTemplate returns the route template that matched the request (for
// example /api/v1/orchestrator/machines/{id}/status), so telemetry groups per
// endpoint and never contains ids. It returns UnmatchedRoute rather than the
// raw path when no template is known, because raw paths can contain ids.
func RouteTemplate(r *http.Request) string {
	if route := mux.CurrentRoute(r); route != nil {
		if tpl, err := route.GetPathTemplate(); err == nil && tpl != "" {
			return tpl
		}
	}
	return UnmatchedRoute
}
