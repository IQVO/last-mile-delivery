// Package http is the REST adapter (apis/openapi.yaml): chi routes, RFC 9457
// problem responses, the Idempotency-Key middleware and the liveness and
// readiness probes. It imports use cases and views, never an aggregate's
// internals beyond the typed ids and errors it maps.
package http

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	"github.com/claudioed/last-mile-delivery/internal/adapters/inbound/requestlog"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
)

// Server holds the use cases the handlers call.
type Server struct {
	ScheduleWave        *usecases.ScheduleWave
	CloseInduction      *usecases.CloseInduction
	DispatchWave        *usecases.DispatchWave
	CancelWave          *usecases.CancelWave
	DeclareWaveCost     *usecases.DeclareWaveCost
	DeclareWaveEmission *usecases.DeclareWaveEmission
	ListWaves           *usecases.ListWaves
	GetWaveStops        *usecases.GetWaveStops
	PlanRoute           *usecases.PlanRoute
	StartRoute          *usecases.StartRoute
	RecordAttempt       *usecases.RecordAttempt
	CloseRoute          *usecases.CloseRoute
	GetRoute            *usecases.GetRoute
	ContractPartner     *usecases.ContractPartner
	DeactivatePartner   *usecases.DeactivatePartner

	// Idempotency wraps every POST; nil disables it (tests).
	Idempotency func(http.Handler) http.Handler
	// Readiness gates /readyz; nil is always ready.
	Readiness *Readiness
	// Metrics, when set, is served at /metrics.
	Metrics http.Handler
}

// DefaultServiceName names the server spans and the HTTP metrics when the
// composition root passes no service name.
const DefaultServiceName = "last-mile-delivery"

// NewRouter wires the routes of apis/openapi.yaml plus /healthz, /readyz and,
// when configured, /metrics. A nil logger defaults to slog.Default(); an empty
// serviceName to DefaultServiceName.
//
// Middleware order is the fleet observability standard: RequestID, then otelchi
// (the server span, named after the chi route pattern, so one span name per
// route and not per wave id), then the request-duration histogram, then
// RequestLogger (it runs inside the span, so its record carries trace_id and
// span_id), then Recoverer. telemetry.Setup must have run before this call:
// otelchimetric binds the global MeterProvider when it is constructed.
func NewRouter(s *Server, logger *slog.Logger, serviceName string) http.Handler {
	if serviceName == "" {
		serviceName = DefaultServiceName
	}
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Probe endpoints (/healthz) fire every few seconds per pod; excluding them
	// from otelchi spans and the otelchimetric RED histogram keeps dashboards and
	// traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(middleware.Recoverer)
	r.Use(rejectNUL)

	r.Get("/healthz", handleHealthz)
	r.Get("/readyz", s.handleReadyz)
	if s.Metrics != nil {
		r.Method(http.MethodGet, "/metrics", s.Metrics)
	}

	r.Get("/waves", s.handleListWaves)
	r.Get("/waves/{waveId}/stops", s.handleGetWaveStops)
	r.Get("/routes/{routeId}", s.handleGetRoute)

	r.Group(func(r chi.Router) {
		if s.Idempotency != nil {
			r.Use(s.Idempotency)
		}
		r.Post("/waves", s.handleScheduleWave)
		r.Post("/waves/{waveId}/induction-closures", s.handleCloseInduction)
		r.Post("/waves/{waveId}/dispatches", s.handleDispatchWave)
		r.Post("/waves/{waveId}/cancellations", s.handleCancelWave)
		r.Post("/waves/{waveId}/cost-declarations", s.handleDeclareWaveCost)
		r.Post("/waves/{waveId}/emission-declarations", s.handleDeclareWaveEmission)
		r.Post("/routes", s.handlePlanRoute)
		r.Post("/routes/{routeId}/starts", s.handleStartRoute)
		r.Post("/routes/{routeId}/attempts", s.handleRecordAttempt)
		r.Post("/routes/{routeId}/closures", s.handleCloseRoute)
		r.Post("/partners", s.handleContractPartner)
		r.Post("/partners/{dspId}/deactivations", s.handleDeactivatePartner)
	})
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, r, notFoundResource, "no resource matches the requested path")
	})
	r.MethodNotAllowed(methodNotAllowedFor(r, "the method is not allowed on this resource"))
	return r
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, statusBody{Status: "ok"})
}
