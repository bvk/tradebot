package analyticsapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testProvider struct{}

func (testProvider) Query(_ context.Context, p string, _ json.RawMessage) (any, error) {
	return map[string]string{"path": p}, nil
}

func TestHandlerReloadsTokenFile(t *testing.T) {
	const (
		oldToken = "11111111111111111111111111111111"
		newToken = "22222222222222222222222222222222"
	)
	name := filepath.Join(t.TempDir(), "analytics.token")
	if err := os.WriteFile(name, []byte(oldToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := NewHandlerFromTokenFile(name, testProvider{})
	if err != nil {
		t.Fatal(err)
	}
	request := func(token string) int {
		r := httptest.NewRequest(http.MethodPost, HealthPath, strings.NewReader("{}"))
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := request(oldToken); got != http.StatusOK {
		t.Fatalf("old token status = %d, want %d", got, http.StatusOK)
	}
	if err := os.WriteFile(name, []byte(newToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := request(oldToken); got != http.StatusUnauthorized {
		t.Fatalf("old token after rotation status = %d, want %d", got, http.StatusUnauthorized)
	}
	if got := request(newToken); got != http.StatusOK {
		t.Fatalf("new token status = %d, want %d", got, http.StatusOK)
	}
}

func TestHandlerRejectsUnauthorizedAndUnknownRoutes(t *testing.T) {
	h, err := NewHandler("12345678901234567890123456789012", testProvider{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, auth string
		status           int
	}{
		{"missing-token", HealthPath, "", http.StatusUnauthorized},
		{"bad-token", HealthPath, "Bearer no", http.StatusUnauthorized},
		{"unknown-route", "/db/anything", "Bearer 12345678901234567890123456789012", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("{}"))
			r.RemoteAddr = "127.0.0.1:12345"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", tc.auth)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
		})
	}
}

func TestHandlerAllowsOnlyAuthenticatedAnalyticsRequests(t *testing.T) {
	const token = "12345678901234567890123456789012"
	h, err := NewHandler(token, testProvider{})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, HoldingsPath, strings.NewReader("{}"))
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("content-type = %q", got)
	}
}
