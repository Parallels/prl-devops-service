package restapi

import (
	"context"
	"net/http"
	"regexp"
	"time"

	"github.com/Parallels/prl-devops-service/common"
	"github.com/Parallels/prl-devops-service/constants"
	"github.com/Parallels/prl-devops-service/telemetry"

	"github.com/google/uuid"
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
					// Aggregated anonymously: route template, status, error
					// class/kind and latency only. See telemetry/api_stats.go.
					recorder := telemetry.NewResponseRecorder(w)
					start := time.Now()
					defer func() {
						status, class, kind := recorder.Result()
						telemetry.RecordApiCall(r.Method, telemetry.RouteTemplate(r), status, class, kind, time.Since(start))
					}()
					w = recorder
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

func isRequestFromOrchestratorRefresh(r *http.Request) bool {
	xSourceHeader := r.Header.Get("X-SOURCE")
	return xSourceHeader == "ORCHESTRATOR_REQUEST"
}

func isIgnoreLogHeaderPresent(r *http.Request) bool {
	xSourceHeader := r.Header.Get("X-LOGGING")
	return xSourceHeader == "IGNORE"
}
