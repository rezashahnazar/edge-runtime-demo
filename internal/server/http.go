package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/google/uuid"

	"edge-runtime-demo/internal/router"
	"edge-runtime-demo/internal/runtime"
)

type Handler struct {
	router  *router.Router
	runtime *runtime.PoolManager
	logger  *log.Logger
}

func NewHandler(router *router.Router, runtimeManager *runtime.PoolManager, logger *log.Logger) *Handler {
	return &Handler{
		router:  router,
		runtime: runtimeManager,
		logger:  logger,
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/__runtime/health" {
		h.handleHealth(w)
		return
	}

	requestID := uuid.NewString()
	start := time.Now()

	worker, ok := h.router.Match(r.URL.Path)
	if !ok {
		h.logRequest(requestID, r, "", "", 404, "not_found", time.Since(start))
		http.NotFound(w, r)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		h.logRequest(requestID, r, worker.Name, "", 400, "bad_request_body", time.Since(start))
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	payload := runtime.FetchRequestPayload{
		Method:     r.Method,
		URL:        fullURL(r),
		Headers:    cloneHeaders(r.Header),
		BodyBase64: runtime.EncodeBody(body),
		Env:        worker.Env,
	}

	response, processID, err := h.runtime.Dispatch(r.Context(), worker, payload)
	if err != nil {
		status := http.StatusBadGateway
		outcome := "worker_error"
		if runtime.IsTimeoutError(err) {
			status = http.StatusGatewayTimeout
			outcome = "worker_timeout"
		}
		h.logRequest(requestID, r, worker.Name, processID, status, outcome, time.Since(start))
		http.Error(w, fmt.Sprintf("worker execution failed (request_id=%s)", requestID), status)
		return
	}

	for key, values := range response.Headers {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}

	decodedBody, err := runtime.DecodeBody(response.BodyBase64)
	if err != nil {
		h.logRequest(requestID, r, worker.Name, processID, 502, "invalid_worker_body", time.Since(start))
		http.Error(w, fmt.Sprintf("worker returned invalid body (request_id=%s)", requestID), http.StatusBadGateway)
		return
	}

	w.WriteHeader(response.Status)
	if _, err := w.Write(decodedBody); err != nil {
		h.logRequest(requestID, r, worker.Name, processID, response.Status, "response_write_failed", time.Since(start))
		return
	}

	h.logRequest(requestID, r, worker.Name, processID, response.Status, "ok", time.Since(start))
}

func (h *Handler) handleHealth(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (h *Handler) logRequest(requestID string, r *http.Request, workerName string, processID string, status int, outcome string, latency time.Duration) {
	if h.logger == nil {
		return
	}
	h.logger.Printf(
		"component=http request_id=%s method=%s path=%s worker=%s process_id=%s status=%d outcome=%s latency_ms=%d",
		requestID,
		r.Method,
		r.URL.Path,
		workerName,
		processID,
		status,
		outcome,
		latency.Milliseconds(),
	)
}

func fullURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s%s", scheme, r.Host, r.URL.RequestURI())
}

func cloneHeaders(header http.Header) map[string][]string {
	out := make(map[string][]string, len(header))
	for key, values := range header {
		copied := make([]string, len(values))
		copy(copied, values)
		out[key] = copied
	}
	return out
}
