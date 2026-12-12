// Package analyticsapi contains the small, private client used by tradebot-mcp.
// It deliberately cannot address Tradebot's legacy HTTP or database endpoints.
package analyticsapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"runtime"
	"strings"
	"time"
)

const (
	HealthPath           = "/analytics/v1/health"
	PortfolioHealthPath  = "/analytics/v1/portfolio/health"
	HoldingsPath         = "/analytics/v1/portfolio/holdings"
	TimeSeriesPath       = "/analytics/v1/portfolio/timeseries"
	PerformancePath      = "/analytics/v1/performance"
	JobsPath             = "/analytics/v1/jobs"
	JobHealthPath        = "/analytics/v1/jobs/health"
	ExecutionHealthPath  = "/analytics/v1/execution/health"
	ExposureRiskPath     = "/analytics/v1/exposure/risk"
	ReconciliationPath   = "/analytics/v1/reconciliation"
	EventsPath           = "/analytics/v1/events"
	ServiceHealthPath    = "/analytics/v1/service/health"
	StrategyActivityPath = "/analytics/v1/strategy/activity"
	CandlesPath          = "/analytics/v1/market/candles"
)

// Client is restricted to the separately authenticated loopback analytics API.
type Client struct {
	baseURL     *url.URL
	tokenSource func() (string, error)
	http        *http.Client
}

// NewClient creates an analytics client. The endpoint must be a bare loopback
// HTTP URL; this prevents the MCP from being repurposed as a network proxy.
func NewClient(endpoint, token string) (*Client, error) {
	return newClient(endpoint, func() (string, error) { return token, nil })
}

// NewClientFromTokenFile reloads an owner-only bearer token before every API
// call. Replacing the file atomically rotates the token without restarting the
// MCP process; the previous token is rejected on the next request.
func NewClientFromTokenFile(endpoint, tokenFile string) (*Client, error) {
	return newClient(endpoint, func() (string, error) { return LoadTokenFile(tokenFile) })
}

func newClient(endpoint string, tokenSource func() (string, error)) (*Client, error) {
	if tokenSource == nil {
		return nil, errors.New("analytics token source is required")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid analytics endpoint: %w", err)
	}
	if u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !isLoopbackHost(u.Hostname()) {
		return nil, errors.New("analytics endpoint must be an HTTP loopback URL without credentials, query, or fragment")
	}
	if u.Port() == "" {
		return nil, errors.New("analytics endpoint must include a port")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("analytics endpoint must not include a path")
	}
	token, err := tokenSource()
	if err != nil {
		return nil, fmt.Errorf("load analytics token: %w", err)
	}
	token = strings.TrimSpace(token)
	if len(token) < 32 {
		return nil, errors.New("analytics token is missing or too short")
	}
	return &Client{
		baseURL:     u,
		tokenSource: tokenSource,
		http:        &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// LoadTokenFile reads an owner-only token file. The caller never receives an
// API token through a tool argument or MCP response.
func LoadTokenFile(name string) (string, error) {
	if name == "" {
		return "", errors.New("analytics token file is required")
	}
	info, err := os.Stat(name)
	if err != nil {
		return "", fmt.Errorf("stat analytics token file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("analytics token path is not a regular file")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("analytics token file must not be group/world accessible")
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return "", fmt.Errorf("read analytics token file: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// Authorize compares a presented bearer token in constant time. It is exposed
// for the server-side analytics listener to use with the same token format.
func Authorize(expected, presented string) bool {
	a, b := []byte(strings.TrimSpace(expected)), []byte(strings.TrimSpace(presented))
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}

// Call invokes one allow-listed private analytics route and returns its JSON.
func (c *Client) Call(ctx context.Context, apiPath string, input any) (any, error) {
	if !allowedPath(apiPath) {
		return nil, errors.New("analytics route is not allowed")
	}
	b, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("encode analytics request: %w", err)
	}
	u := *c.baseURL
	u.Path = path.Clean(apiPath)
	token, err := c.tokenSource()
	if err != nil {
		return nil, fmt.Errorf("load analytics token: %w", err)
	}
	token = strings.TrimSpace(token)
	if len(token) < 32 {
		return nil, errors.New("analytics token is missing or too short")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("create analytics request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call analytics service: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("analytics service returned HTTP %d", resp.StatusCode)
	}
	if !strings.EqualFold(strings.Split(resp.Header.Get("Content-Type"), ";")[0], "application/json") {
		return nil, errors.New("analytics service returned an invalid content type")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, fmt.Errorf("read analytics response: %w", err)
	}
	var result any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, errors.New("analytics service returned invalid JSON")
	}
	return result, nil
}

func allowedPath(p string) bool {
	switch p {
	case HealthPath, PortfolioHealthPath, HoldingsPath, TimeSeriesPath, PerformancePath,
		JobsPath, JobHealthPath, ExecutionHealthPath, ExposureRiskPath, ReconciliationPath,
		EventsPath, ServiceHealthPath, StrategyActivityPath, CandlesPath:
		return true
	default:
		return false
	}
}
