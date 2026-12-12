package analyticsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

// Provider is implemented inside the Tradebot process. It is intentionally a
// narrow, read-only query interface rather than an HTTP proxy.
type Provider interface {
	Query(context.Context, string, json.RawMessage) (any, error)
}

// ClientError represents safe invalid input. Other failures are deliberately
// not sent to an MCP host, as they may include upstream service details.
type ClientError struct{ Message string }

func (e *ClientError) Error() string { return e.Message }

// NewHandler returns a loopback-only, bearer-protected handler for the
// analytics allow-list. It mounts no legacy Tradebot or database routes.
func NewHandler(token string, provider Provider) (http.Handler, error) {
	return newHandler(func() (string, error) { return token, nil }, provider)
}

// NewHandlerFromTokenFile reloads the bearer token for every request. Atomic
// token-file replacement rotates or revokes credentials without restarting the
// Tradebot private analytics listener.
func NewHandlerFromTokenFile(tokenFile string, provider Provider) (http.Handler, error) {
	return newHandler(func() (string, error) { return LoadTokenFile(tokenFile) }, provider)
}

func newHandler(tokenSource func() (string, error), provider Provider) (http.Handler, error) {
	if tokenSource == nil {
		return nil, errors.New("analytics token source is required")
	}
	token, err := tokenSource()
	if err != nil {
		return nil, fmt.Errorf("load analytics bearer token: %w", err)
	}
	if len(strings.TrimSpace(token)) < 32 {
		return nil, errors.New("analytics bearer token is missing or too short")
	}
	if provider == nil {
		return nil, errors.New("analytics provider is required")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		audit := func(status int, outcome string) {
			slog.Info("private analytics request", "route", r.URL.Path, "remote", r.RemoteAddr, "status", status, "outcome", outcome, "duration", time.Since(started))
		}
		if !remoteIsLoopback(r.RemoteAddr) {
			writeError(w, http.StatusForbidden, "forbidden")
			audit(http.StatusForbidden, "non_loopback")
			return
		}
		if r.Method != http.MethodPost || !allowedPath(r.URL.Path) {
			writeError(w, http.StatusNotFound, "not found")
			audit(http.StatusNotFound, "route_rejected")
			return
		}
		if !strings.EqualFold(strings.Split(r.Header.Get("Content-Type"), ";")[0], "application/json") {
			writeError(w, http.StatusBadRequest, "content type must be application/json")
			audit(http.StatusBadRequest, "content_type_rejected")
			return
		}
		const prefix = "Bearer "
		header := r.Header.Get("Authorization")
		token, err := tokenSource()
		if err != nil || !strings.HasPrefix(header, prefix) || !Authorize(token, strings.TrimPrefix(header, prefix)) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized")
			audit(http.StatusUnauthorized, "authentication_rejected")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			audit(http.StatusRequestEntityTooLarge, "body_rejected")
			return
		}
		if !json.Valid(body) {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			audit(http.StatusBadRequest, "json_rejected")
			return
		}
		result, err := provider.Query(r.Context(), r.URL.Path, body)
		if err != nil {
			var clientErr *ClientError
			if errors.As(err, &clientErr) {
				writeError(w, http.StatusBadRequest, clientErr.Message)
				audit(http.StatusBadRequest, "query_rejected")
				return
			}
			writeError(w, http.StatusInternalServerError, "analytics request failed")
			audit(http.StatusInternalServerError, "query_failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(result); err != nil {
			// The response has already started; keep this error server-local.
			_ = fmt.Errorf("encode analytics response: %w", err)
			audit(http.StatusInternalServerError, "response_failed")
			return
		}
		audit(http.StatusOK, "ok")
	}), nil
}

func remoteIsLoopback(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
