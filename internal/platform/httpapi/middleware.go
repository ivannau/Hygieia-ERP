package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
	"github.com/ivannau/hygieia-erp/internal/kernel/ids"
	"github.com/ivannau/hygieia-erp/internal/kernel/tenancy"
	"github.com/ivannau/hygieia-erp/internal/platform/auth"
)

func withRecovery(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if recovered := recover(); recovered != nil {
					logger.Error("panic recovered", "panic", recovered, "path", r.URL.Path)
					writeError(w, http.StatusInternalServerError, "internal.error", "internal error")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

func withRequestID(generator ids.Generator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestID := r.Header.Get("X-Request-ID")
			if requestID == "" {
				requestID = generator.New()
			}
			w.Header().Set("X-Request-ID", requestID)
			next.ServeHTTP(w, r)
		})
	}
}

func withLogging(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started := time.Now()
			recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(recorder, r)
			logger.Info("http request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", recorder.status,
				"duration_ms", time.Since(started).Milliseconds(),
				"request_id", recorder.Header().Get("X-Request-ID"),
			)
		})
	}
}

// withDevScope reads identity from development headers while no OIDC verifier
// is wired. It is disabled outside development mode, where a real verifier must
// populate the same context values.
func withDevScope(enabled bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !enabled {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := auth.With(r.Context(), auth.Principal{
				Subject: r.Header.Get("X-Dev-Subject"),
				Roles:   splitList(r.Header.Get("X-Dev-Roles")),
			})
			scope := contracts.TenantScope{
				CompanyID:  r.Header.Get("X-Dev-Company"),
				FacilityID: r.Header.Get("X-Dev-Facility"),
			}
			if scope.Valid() {
				ctx = tenancy.With(ctx, scope)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func principalOf(r *http.Request) (auth.Principal, bool) {
	principal, ok := auth.From(r.Context())
	if !ok || principal.Subject == "" {
		return auth.Principal{}, false
	}
	return principal, true
}

func splitList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader records the status code before delegating to the wrapped writer.
func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}
