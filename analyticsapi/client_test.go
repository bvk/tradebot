package analyticsapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientUsesOnlyAnalyticsAllowListAndBearerToken(t *testing.T) {
	const token = "12345678901234567890123456789012"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+token {
			t.Errorf("authorization = %q", got)
		}
		if r.URL.Path != HealthPath {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer s.Close()
	c, err := NewClient(s.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(context.Background(), HealthPath, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(context.Background(), "/db/", map[string]any{}); err == nil {
		t.Fatal("arbitrary legacy route was accepted")
	}
}

func TestClientRejectsNonLoopbackEndpoint(t *testing.T) {
	if _, err := NewClient("http://example.com:10001", "12345678901234567890123456789012"); err == nil {
		t.Fatal("non-loopback endpoint was accepted")
	}
}
