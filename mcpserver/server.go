// Package mcpserver exposes Tradebot's private analytics API as read-only MCP tools.
package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/bvk/tradebot/analyticsapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Query is shared by the read-only analytics tools. Empty filters mean all
// available data. The private analytics service applies its own range and
// result-size limits.
type Query struct {
	Start       string `json:"start,omitempty" jsonschema:"RFC3339 inclusive range start"`
	End         string `json:"end,omitempty" jsonschema:"RFC3339 exclusive range end"`
	Account     string `json:"account,omitempty" jsonschema:"account alias filter"`
	Exchange    string `json:"exchange,omitempty" jsonschema:"exchange filter"`
	Job         string `json:"job,omitempty" jsonschema:"job identifier filter"`
	Product     string `json:"product,omitempty" jsonschema:"product filter"`
	State       string `json:"state,omitempty" jsonschema:"state filter"`
	Type        string `json:"type,omitempty" jsonschema:"type filter"`
	Interval    string `json:"interval,omitempty" jsonschema:"time bucket interval"`
	Limit       int    `json:"limit,omitempty" jsonschema:"maximum results, bounded by the service"`
	IncludeZero bool   `json:"include_zero,omitempty" jsonschema:"include zero-balance positions"`
}

// Output is the structured, visualization-ready data supplied by the private
// service. Numbers remain decimal strings as produced by Tradebot.
type Output struct {
	Data any `json:"data"`
}

type routeTool struct {
	name, description, path string
}

// New returns a server with no mutation or arbitrary-network capabilities.
func New(client *analyticsapi.Client, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "tradebot-mcp", Version: version}, nil)
	for _, tool := range []routeTool{
		{"analytics_status", "Shows available data ranges, collection freshness, service health, and known coverage gaps.", analyticsapi.HealthPath},
		{"portfolio_health", "Returns current portfolio value, allocation, concentration, freshness, and valuation warnings.", analyticsapi.PortfolioHealthPath},
		{"portfolio_holdings", "Returns current normalized positions and allocations for visualization.", analyticsapi.HoldingsPath},
		{"portfolio_timeseries", "Returns bounded UTC portfolio valuation points and coverage metadata.", analyticsapi.TimeSeriesPath},
		{"portfolio_performance", "Returns read-only realized performance, fees, returns, and per-job attribution.", analyticsapi.PerformancePath},
		{"trading_jobs", "Returns read-only Tradebot job state and summaries.", analyticsapi.JobsPath},
		{"job_health", "Returns job liveness, heartbeat, errors, pause reasons, and stale-job warnings.", analyticsapi.JobHealthPath},
		{"execution_health", "Returns order lifecycle, open/partial/failed/cancelled counts, latency, and errors.", analyticsapi.ExecutionHealthPath},
		{"exposure_risk", "Returns exposure, available/held funds, open-order reserves, concentration, and price coverage.", analyticsapi.ExposureRiskPath},
		{"execution_quality", "Returns fill, partial-fill, cancellation, and limit-price-versus-fill-price metrics.", analyticsapi.ExecutionHealthPath},
		{"reconciliation_status", "Returns expected-versus-exchange balance and order differences without changing either side.", analyticsapi.ReconciliationPath},
		{"event_timeline", "Returns a bounded chronological feed of safe Tradebot operational events.", analyticsapi.EventsPath},
		{"strategy_activity", "Returns trigger, skip, watcher crossing, configured-range, and capital-utilization activity.", analyticsapi.StrategyActivityPath},
		{"service_health", "Returns Tradebot uptime, datastore, collector, exchange connectivity, and rate-limit telemetry.", analyticsapi.ServiceHealthPath},
		{"market_candles", "Returns bounded locally persisted OHLCV candles and data-quality metadata.", analyticsapi.CandlesPath},
	} {
		tool := tool
		mcp.AddTool(s, &mcp.Tool{Name: tool.name, Description: tool.description}, func(ctx context.Context, _ *mcp.CallToolRequest, input Query) (*mcp.CallToolResult, Output, error) {
			if err := input.validate(); err != nil {
				return nil, Output{}, err
			}
			data, err := client.Call(ctx, tool.path, input)
			if err != nil {
				return nil, Output{}, err
			}
			return nil, Output{Data: data}, nil
		})
	}
	return s
}

func (q Query) validate() error {
	var start, end time.Time
	var err error
	if q.Start != "" {
		start, err = time.Parse(time.RFC3339, q.Start)
		if err != nil {
			return fmt.Errorf("start must be RFC3339: %w", err)
		}
	}
	if q.End != "" {
		end, err = time.Parse(time.RFC3339, q.End)
		if err != nil {
			return fmt.Errorf("end must be RFC3339: %w", err)
		}
	}
	if !start.IsZero() && !end.IsZero() && !start.Before(end) {
		return fmt.Errorf("start must be before end")
	}
	if q.Limit < 0 || q.Limit > 5000 {
		return fmt.Errorf("limit must be between 0 and 5000")
	}
	return nil
}
