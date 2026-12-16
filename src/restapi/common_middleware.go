package restapi

import (
	"context"
	"net/http"
	"regexp"

	"github.com/Parallels/prl-devops-service/basecontext"
	"github.com/Parallels/prl-devops-service/common"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/telemetry"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

func RequestIdMiddlewareAdapter() Adapter {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := uuid.New().String()
			r.Header.Add("X-Request-Id", id)
			ctx := context.WithValue(r.Context(), constants.REQUEST_ID_KEY, id)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func JsonContentMiddlewareAdapter() Adapter {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Content-Type", "application/json")
			next.ServeHTTP(w, r)
		})
	}
}

func LoggerMiddlewareAdapter(logHealthCheck bool) Adapter {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			shouldLog := true
			rMatch := regexp.MustCompile("health")
			if rMatch.MatchString(r.URL.Path) && !logHealthCheck {
				shouldLog = false
			}

			if shouldLog {
				id := GetRequestId(r)
				common.Logger.Info("[%s] [%v] %v from %v", id, r.Method, r.URL.Path, r.Host)
				rMatchLogin := regexp.MustCompile("auth/token")
				rMatchSubscribe := regexp.MustCompile(`/ws/subscribe$`)

				if !isRequestFromOrchestratorRefresh(r) && !isIgnoreLogHeaderPresent(r) && !rMatchLogin.MatchString(r.URL.Path) && !rMatchSubscribe.MatchString(r.URL.Path) {
					ctx := basecontext.NewRootBaseContext()
					sourceId := r.Header.Get("X-SOURCE-ID")
					properties := make(map[string]interface{})
					if sourceId != "" {
						properties["sourceId"] = sourceId
					}
					properties["method"] = r.Method
					properties["path"] = telemetryRoutePath(r)
					telemetry.TrackEvent(telemetry.NewTelemetryItem(ctx, telemetry.EventApiLog, properties, nil))
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

// telemetryRoutePath returns the route template that matched the request
// (e.g. /api/v1/orchestrator/machines/{id}/status) so telemetry can be
// aggregated per endpoint instead of per resource id. It falls back to the
// raw path when no route template is available.
func telemetryRoutePath(r *http.Request) string {
	if route := mux.CurrentRoute(r); route != nil {
		if tpl, err := route.GetPathTemplate(); err == nil && tpl != "" {
			return tpl
		}
	}
	return r.URL.Path
}

func isRequestFromOrchestratorRefresh(r *http.Request) bool {
	xSourceHeader := r.Header.Get("X-SOURCE")
	return xSourceHeader == "ORCHESTRATOR_REQUEST"
}

func isIgnoreLogHeaderPresent(r *http.Request) bool {
	xSourceHeader := r.Header.Get("X-LOGGING")
	return xSourceHeader == "IGNORE"
}
