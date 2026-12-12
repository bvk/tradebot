package subcmds

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bvk/tradebot/server"
)

// analyticsReporter writes every failure to structured logs, relays eligible
// failures through configured Tradebot messaging, and can post a safe alert to
// a configured HTTPS webhook. Repeated equal errors are rate limited.
type analyticsReporter struct {
	trader    *server.Server
	webhook   *url.URL
	tokenFile string
	client    *http.Client

	mu   sync.Mutex
	last map[string]time.Time
}

func newAnalyticsReporter(trader *server.Server, webhook, tokenFile string) (*analyticsReporter, error) {
	r := &analyticsReporter{trader: trader, tokenFile: tokenFile, client: &http.Client{Timeout: 10 * time.Second}, last: make(map[string]time.Time)}
	if webhook == "" {
		return r, nil
	}
	u, err := url.Parse(webhook)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("analytics alert webhook must be an HTTPS URL without credentials or fragment")
	}
	r.webhook = u
	return r, nil
}

func (r *analyticsReporter) Report(ctx context.Context, err error) {
	if err == nil {
		return
	}
	key := err.Error()
	r.mu.Lock()
	if at, ok := r.last[key]; ok && time.Since(at) < 15*time.Minute {
		r.mu.Unlock()
		return
	}
	r.last[key] = time.Now()
	r.mu.Unlock()

	slog.Error("analytics alert", "error", err)
	if r.trader != nil {
		r.trader.SendMessage(ctx, time.Now(), "Tradebot analytics alert: %v", err)
	}
	if r.webhook == nil {
		return
	}
	payload, marshalErr := json.Marshal(map[string]string{
		"service": "tradebot-analytics", "severity": "error", "message": err.Error(), "timestamp": time.Now().UTC().Format(time.RFC3339),
	})
	if marshalErr != nil {
		return
	}
	req, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, r.webhook.String(), bytes.NewReader(payload))
	if requestErr != nil {
		slog.Error("could not create analytics alert webhook request", "error", requestErr)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if r.tokenFile != "" {
		b, readErr := os.ReadFile(r.tokenFile)
		if readErr != nil {
			slog.Error("could not read analytics alert webhook token", "error", readErr)
			return
		}
		if token := strings.TrimSpace(string(b)); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	resp, requestErr := r.client.Do(req)
	if requestErr != nil {
		slog.Error("analytics alert webhook failed", "error", requestErr)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		slog.Error("analytics alert webhook returned failure", "status", resp.StatusCode)
	}
}
