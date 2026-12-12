// Package analytics provides read-only, visualization-ready views over the
// data Tradebot already persists. It has no exchange credentials and does not
// create, modify, resume, pause, or cancel trade jobs.
package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/bvk/tradebot/analyticsapi"
	"github.com/bvk/tradebot/coinbase"
	"github.com/bvk/tradebot/gobs"
	"github.com/bvk/tradebot/job"
	"github.com/bvk/tradebot/kvutil"
	"github.com/bvk/tradebot/limiter"
	"github.com/bvk/tradebot/looper"
	"github.com/bvk/tradebot/timerange"
	"github.com/bvk/tradebot/waller"
	"github.com/bvk/tradebot/watcher"
	"github.com/bvkgo/kv"
	"github.com/shopspring/decimal"
)

// Provider queries the locally embedded Tradebot datastore. It intentionally
// only uses persisted data, never the secrets file or an exchange credential.
type Provider struct{ db kv.Database }

func NewProvider(db kv.Database) *Provider { return &Provider{db: db} }

const snapshotKeyspace = "/analytics/v1/portfolio"

// Snapshot is a compact, immutable portfolio valuation point. It intentionally
// persists only aggregate values and coverage counts, never credentials,
// account IDs, raw exchange payloads, or tax-lot information.
type Snapshot struct {
	Timestamp             time.Time
	PricedValue           decimal.Decimal
	PositionCount         int
	PricedPositionCount   int
	UnpricedPositionCount int
}

type query struct {
	Start       string `json:"start,omitempty"`
	End         string `json:"end,omitempty"`
	Account     string `json:"account,omitempty"`
	Exchange    string `json:"exchange,omitempty"`
	Job         string `json:"job,omitempty"`
	Product     string `json:"product,omitempty"`
	State       string `json:"state,omitempty"`
	Type        string `json:"type,omitempty"`
	Interval    string `json:"interval,omitempty"`
	Limit       int    `json:"limit,omitempty"`
	IncludeZero bool   `json:"include_zero,omitempty"`
}

func decodeQuery(raw json.RawMessage) (query, time.Time, time.Time, error) {
	var q query
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(&q); err != nil {
		return q, time.Time{}, time.Time{}, &analyticsapi.ClientError{Message: "invalid analytics query"}
	}
	if q.Limit < 0 || q.Limit > 5000 {
		return q, time.Time{}, time.Time{}, &analyticsapi.ClientError{Message: "limit must be between 0 and 5000"}
	}
	var begin, end time.Time
	var err error
	if q.Start != "" {
		begin, err = time.Parse(time.RFC3339, q.Start)
		if err != nil {
			return q, time.Time{}, time.Time{}, &analyticsapi.ClientError{Message: "start must be RFC3339"}
		}
	}
	if q.End != "" {
		end, err = time.Parse(time.RFC3339, q.End)
		if err != nil {
			return q, time.Time{}, time.Time{}, &analyticsapi.ClientError{Message: "end must be RFC3339"}
		}
	}
	if !begin.IsZero() && !end.IsZero() && !begin.Before(end) {
		return q, time.Time{}, time.Time{}, &analyticsapi.ClientError{Message: "start must be before end"}
	}
	return q, begin, end, nil
}

// Query implements analyticsapi.Provider.
func (p *Provider) Query(ctx context.Context, apiPath string, raw json.RawMessage) (any, error) {
	q, begin, end, err := decodeQuery(raw)
	if err != nil {
		return nil, err
	}
	switch apiPath {
	case analyticsapi.HealthPath, analyticsapi.ServiceHealthPath:
		return p.serviceHealth(ctx)
	case analyticsapi.HoldingsPath:
		return p.holdings(ctx, q)
	case analyticsapi.PortfolioHealthPath:
		return p.portfolioHealth(ctx, q)
	case analyticsapi.JobsPath:
		return p.jobs(ctx, q)
	case analyticsapi.JobHealthPath:
		return p.jobHealth(ctx, q)
	case analyticsapi.PerformancePath:
		return p.performance(ctx, q, begin, end)
	case analyticsapi.CandlesPath:
		return p.candles(ctx, q, begin, end)
	case analyticsapi.TimeSeriesPath:
		return p.timeSeries(ctx, q, begin, end)
	case analyticsapi.ExecutionHealthPath:
		return p.executionHealth(ctx, q, begin, end)
	case analyticsapi.ExposureRiskPath:
		return p.exposureRisk(ctx, q)
	case analyticsapi.ReconciliationPath:
		return p.reconciliation(ctx, q, begin, end)
	case analyticsapi.EventsPath:
		return p.events(ctx, q, begin, end)
	case analyticsapi.StrategyActivityPath:
		return p.strategyActivity(ctx, q, begin, end)
	default:
		return nil, fmt.Errorf("unsupported analytics route")
	}
}

func (p *Provider) health(ctx context.Context) (any, error) {
	h, err := p.holdings(ctx, query{})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":         "ok",
		"data_sources":   []string{"coinbase persisted accounts", "coinbase persisted products", "tradebot jobs"},
		"portfolio_data": h,
		"limitations": []string{
			"portfolio time-series snapshots are not yet persisted",
			"coinex and etrade balances require a dedicated persisted collector",
		},
	}, nil
}

// serviceHealth adds collection counts to the static datastore checks. A zero
// count means the external adapter has not supplied that telemetry yet, not
// that the underlying tradebot has failed.
func (p *Provider) serviceHealth(ctx context.Context) (any, error) {
	h, err := p.health(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int)
	for name, keyspace := range map[string]string{
		"heartbeats": heartbeatKeyspace, "orders": orderKeyspace, "events": eventKeyspace,
		"reconciliations": reconciliationKeyspace, "strategy_activity": activityKeyspace,
	} {
		count, err := p.count(ctx, keyspace)
		if err != nil {
			return nil, err
		}
		counts[name] = count
	}
	return map[string]any{"service": h, "operational_collection": counts}, nil
}

func (p *Provider) count(ctx context.Context, keyspace string) (int, error) {
	begin, end := kvutil.PathRange(keyspace)
	n := 0
	err := kv.WithReader(ctx, p.db, func(ctx context.Context, r kv.Reader) error {
		it, err := r.Ascend(ctx, begin, end)
		if err != nil {
			return err
		}
		defer kv.Close(it)
		for advance := false; ; advance = true {
			_, _, err := it.Fetch(ctx, advance)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

func (p *Provider) jobHealth(ctx context.Context, q query) (any, error) {
	items := make([]map[string]any, 0)
	begin, end := kvutil.PathRange(heartbeatKeyspace)
	err := kvutil.AscendDB[JobHeartbeat](ctx, p.db, begin, end, func(_ context.Context, _ kv.Reader, _ string, v *JobHeartbeat) error {
		if q.Job != "" && q.Job != v.JobID || q.State != "" && !strings.EqualFold(q.State, v.State) {
			return nil
		}
		freshness := time.Since(v.At).Seconds()
		if freshness < 0 {
			freshness = 0
		}
		items = append(items, map[string]any{
			"job_id": v.JobID, "timestamp": v.At.Format(time.RFC3339), "state": v.State,
			"freshness_seconds": int64(freshness), "stale": freshness > (10 * time.Minute).Seconds(),
			"last_successful_action": formatOptionalTime(v.LastSuccessfulAction),
			"last_error_category":    v.LastErrorCategory, "last_error_at": formatOptionalTime(v.LastErrorAt),
			"pause_reason": v.PauseReason,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan job heartbeats: %w", err)
	}
	sort.Slice(items, func(i, j int) bool { return items[i]["job_id"].(string) < items[j]["job_id"].(string) })
	return map[string]any{"heartbeats": items, "heartbeat_grace_seconds": 600, "collection": collectionStatus(len(items))}, nil
}

func (p *Provider) executionHealth(ctx context.Context, q query, begin, end time.Time) (any, error) {
	orders, err := p.orders(ctx, q, begin, end)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{"open": 0, "full": 0, "partial": 0, "cancelled": 0, "failed": 0}
	var fillPctTotal, fillPctCount, filledQuantity, weightedDeviation decimal.Decimal
	latencies := make([]time.Duration, 0)
	quality := make([]map[string]any, 0, len(orders))
	for _, v := range orders {
		state := strings.ToLower(v.State)
		classification := "open"
		switch {
		case strings.Contains(state, "fail") || v.ErrorCategory != "":
			classification = "failed"
		case strings.Contains(state, "cancel") || strings.Contains(strings.ToLower(v.TerminalReason), "cancel"):
			classification = "cancelled"
		case v.RequestedQuantity.IsPositive() && v.FilledQuantity.GreaterThanOrEqual(v.RequestedQuantity):
			classification = "full"
		case v.FilledQuantity.IsPositive():
			classification = "partial"
		}
		counts[classification]++
		fillPercent := decimal.Zero
		if v.RequestedQuantity.IsPositive() {
			fillPercent = v.FilledQuantity.Div(v.RequestedQuantity).Mul(decimal.NewFromInt(100))
			fillPctTotal = fillPctTotal.Add(fillPercent)
			fillPctCount = fillPctCount.Add(decimal.NewFromInt(1))
		}
		if !v.SubmittedAt.IsZero() && !v.FinalFillAt.IsZero() && v.FinalFillAt.After(v.SubmittedAt) {
			latencies = append(latencies, v.FinalFillAt.Sub(v.SubmittedAt))
		}
		row := map[string]any{"order_id": v.ID, "job_id": v.JobID, "state": v.State, "classification": classification,
			"requested_quantity": v.RequestedQuantity.String(), "filled_quantity": v.FilledQuantity.String(), "fill_percent": fillPercent.String(),
			"limit_price": v.LimitPrice.String(), "average_fill_price": v.AverageFillPrice.String(), "updated_at": v.UpdatedAt.Format(time.RFC3339),
			"error_category": v.ErrorCategory, "terminal_reason": v.TerminalReason}
		if v.LimitPrice.IsPositive() && v.AverageFillPrice.IsPositive() {
			deviation := v.AverageFillPrice.Sub(v.LimitPrice).Div(v.LimitPrice).Mul(decimal.NewFromInt(100))
			if strings.EqualFold(v.Side, "sell") {
				deviation = deviation.Neg()
			}
			row["adverse_fill_vs_limit_percent"] = deviation.String()
			if v.FilledQuantity.IsPositive() {
				filledQuantity = filledQuantity.Add(v.FilledQuantity)
				weightedDeviation = weightedDeviation.Add(v.FilledQuantity.Mul(deviation))
			}
		}
		quality = append(quality, row)
	}
	meanLatency := time.Duration(0)
	for _, d := range latencies {
		meanLatency += d
	}
	if len(latencies) > 0 {
		meanLatency /= time.Duration(len(latencies))
	}
	avgFill, avgDeviation := decimal.Zero, decimal.Zero
	if fillPctCount.IsPositive() {
		avgFill = fillPctTotal.Div(fillPctCount)
	}
	if filledQuantity.IsPositive() {
		avgDeviation = weightedDeviation.Div(filledQuantity)
	}
	terminal := counts["full"] + counts["partial"] + counts["cancelled"] + counts["failed"]
	rates := make(map[string]string)
	if terminal > 0 {
		denom := decimal.NewFromInt(int64(terminal))
		for _, category := range []string{"full", "partial", "cancelled", "failed"} {
			rates[category] = decimal.NewFromInt(int64(counts[category])).Div(denom).Mul(decimal.NewFromInt(100)).String()
		}
	}
	return map[string]any{"orders": quality, "counts": counts, "average_fill_percent": avgFill.String(),
		"rates_percent": rates, "quantity_weighted_adverse_fill_vs_limit_percent": avgDeviation.String(),
		"average_final_fill_latency_seconds": meanLatency.Seconds(), "collection": collectionStatus(len(orders))}, nil
}

func (p *Provider) orders(ctx context.Context, q query, begin, finish time.Time) ([]OrderLifecycle, error) {
	var values []OrderLifecycle
	low, high := kvutil.PathRange(orderKeyspace)
	err := kvutil.AscendDB[OrderLifecycle](ctx, p.db, low, high, func(_ context.Context, _ kv.Reader, _ string, v *OrderLifecycle) error {
		if q.Job != "" && q.Job != v.JobID || q.Account != "" && !strings.EqualFold(q.Account, v.Account) || q.Exchange != "" && !strings.EqualFold(q.Exchange, v.Exchange) || q.Product != "" && !strings.EqualFold(q.Product, v.Product) || q.State != "" && !strings.EqualFold(q.State, v.State) {
			return nil
		}
		if !begin.IsZero() && v.UpdatedAt.Before(begin) || !finish.IsZero() && !v.UpdatedAt.Before(finish) {
			return nil
		}
		values = append(values, *v)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan order lifecycle: %w", err)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].UpdatedAt.Before(values[j].UpdatedAt) })
	if q.Limit > 0 && len(values) > q.Limit {
		values = values[len(values)-q.Limit:]
	}
	return values, nil
}

func (p *Provider) exposureRisk(ctx context.Context, q query) (any, error) {
	positions, currentValue, err := p.currentPositions(ctx, q)
	if err != nil {
		return nil, err
	}
	orders, err := p.orders(ctx, q, time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}
	openBuyReserve, openSellReserve := decimal.Zero, decimal.Zero
	for _, v := range orders {
		if isTerminalOrder(v) {
			continue
		}
		remaining := v.RequestedQuantity.Sub(v.FilledQuantity)
		if remaining.IsNegative() {
			remaining = decimal.Zero
		}
		value := remaining.Mul(v.LimitPrice)
		if strings.EqualFold(v.Side, "buy") {
			openBuyReserve = openBuyReserve.Add(value)
		} else if strings.EqualFold(v.Side, "sell") {
			openSellReserve = openSellReserve.Add(value)
		}
	}
	priced, unpriced := 0, 0
	for _, v := range positions {
		if v.Priced {
			priced++
		} else {
			unpriced++
		}
	}
	return map[string]any{"valuation_currency": "USD", "current_priced_exposure": currentValue.String(),
		"gross_priced_exposure_with_open_buys": currentValue.Add(openBuyReserve).String(), "open_buy_reserve": openBuyReserve.String(),
		"open_sell_reserve": openSellReserve.String(), "priced_position_count": priced, "unpriced_position_count": unpriced,
		"positions": positions, "collection": collectionStatus(len(orders))}, nil
}

func (p *Provider) reconciliation(ctx context.Context, q query, begin, finish time.Time) (any, error) {
	values := make([]ReconciliationResult, 0)
	low, high := kvutil.PathRange(reconciliationKeyspace)
	err := kvutil.AscendDB[ReconciliationResult](ctx, p.db, low, high, func(_ context.Context, _ kv.Reader, _ string, v *ReconciliationResult) error {
		if q.Account != "" && !strings.EqualFold(q.Account, v.Account) || q.Exchange != "" && !strings.EqualFold(q.Exchange, v.Exchange) || q.Type != "" && !strings.EqualFold(q.Type, v.EntityType) {
			return nil
		}
		if !begin.IsZero() && v.At.Before(begin) || !finish.IsZero() && !v.At.Before(finish) {
			return nil
		}
		values = append(values, *v)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan reconciliation records: %w", err)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].At.Before(values[j].At) })
	if q.Limit > 0 && len(values) > q.Limit {
		values = values[len(values)-q.Limit:]
	}
	counts := map[string]int{"matched": 0, "mismatch": 0, "inconclusive": 0}
	items := make([]map[string]any, 0, len(values))
	for _, v := range values {
		classification := strings.ToLower(v.Classification)
		if _, ok := counts[classification]; !ok {
			counts[classification] = 0
		}
		counts[classification]++
		item := map[string]any{"id": v.ID, "timestamp": v.At.Format(time.RFC3339), "account": v.Account, "exchange": v.Exchange,
			"entity_type": v.EntityType, "entity_id": v.EntityID, "asset": v.Asset, "classification": v.Classification, "confidence": v.Confidence,
			"expected_quantity": v.ExpectedQuantity.String(), "reported_quantity": v.ReportedQuantity.String(), "difference_quantity": v.DifferenceQuantity.String()}
		if v.HasPrice {
			item["difference_value"] = v.DifferenceQuantity.Mul(v.Price).String()
		}
		items = append(items, item)
	}
	return map[string]any{"results": items, "counts": counts, "collection": collectionStatus(len(values))}, nil
}

func (p *Provider) events(ctx context.Context, q query, begin, finish time.Time) (any, error) {
	values := make([]OperationalEvent, 0)
	low, high := kvutil.PathRange(eventKeyspace)
	err := kvutil.AscendDB[OperationalEvent](ctx, p.db, low, high, func(_ context.Context, _ kv.Reader, _ string, v *OperationalEvent) error {
		if q.Type != "" && !strings.EqualFold(q.Type, v.Type) || q.State != "" && !strings.EqualFold(q.State, v.Severity) || q.Job != "" && q.Job != v.CorrelationID {
			return nil
		}
		if !begin.IsZero() && v.At.Before(begin) || !finish.IsZero() && !v.At.Before(finish) {
			return nil
		}
		values = append(values, *v)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan operational events: %w", err)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].At.Before(values[j].At) })
	limit := q.Limit
	if limit == 0 {
		limit = 500
	}
	if len(values) > limit {
		values = values[len(values)-limit:]
	}
	items := make([]map[string]any, 0, len(values))
	for _, v := range values {
		items = append(items, map[string]any{"id": v.ID, "timestamp": v.At.Format(time.RFC3339), "type": v.Type, "severity": v.Severity, "entity_type": v.EntityType, "entity_id": v.EntityID, "correlation_id": v.CorrelationID, "attributes": v.Attributes})
	}
	return map[string]any{"events": items, "collection": collectionStatus(len(items))}, nil
}

func (p *Provider) strategyActivity(ctx context.Context, q query, begin, finish time.Time) (any, error) {
	values := make([]StrategyActivity, 0)
	low, high := kvutil.PathRange(activityKeyspace)
	err := kvutil.AscendDB[StrategyActivity](ctx, p.db, low, high, func(_ context.Context, _ kv.Reader, _ string, v *StrategyActivity) error {
		if q.Job != "" && q.Job != v.JobID || q.Exchange != "" && !strings.EqualFold(q.Exchange, v.Exchange) || q.Product != "" && !strings.EqualFold(q.Product, v.Product) || q.Type != "" && !strings.EqualFold(q.Type, v.Kind) {
			return nil
		}
		if !begin.IsZero() && v.At.Before(begin) || !finish.IsZero() && !v.At.Before(finish) {
			return nil
		}
		values = append(values, *v)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan strategy activity: %w", err)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].At.Before(values[j].At) })
	if q.Limit > 0 && len(values) > q.Limit {
		values = values[len(values)-q.Limit:]
	}
	kinds := make(map[string]int)
	items := make([]map[string]any, 0, len(values))
	for _, v := range values {
		kinds[v.Kind]++
		item := map[string]any{"id": v.ID, "timestamp": v.At.Format(time.RFC3339), "job_id": v.JobID, "product": v.Product, "exchange": v.Exchange, "kind": v.Kind, "reason": v.Reason, "open_buy_reserve": v.OpenBuyReserve.String(), "budget": v.Budget.String()}
		if v.Budget.IsPositive() {
			item["capital_utilization_percent"] = v.OpenBuyReserve.Div(v.Budget).Mul(decimal.NewFromInt(100)).String()
		}
		items = append(items, item)
	}
	return map[string]any{"activity": items, "counts_by_kind": kinds, "collection": collectionStatus(len(values))}, nil
}

func collectionStatus(count int) string {
	if count == 0 {
		return "not_collected"
	}
	return "available"
}

func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func isTerminalOrder(v OrderLifecycle) bool {
	state := strings.ToLower(v.State)
	return strings.Contains(state, "fill") || strings.Contains(state, "cancel") || strings.Contains(state, "fail") || strings.Contains(state, "reject") || v.FinalFillAt.IsZero() == false && v.FilledQuantity.GreaterThanOrEqual(v.RequestedQuantity)
}

type position struct {
	Account   string `json:"account"`
	Exchange  string `json:"exchange"`
	Asset     string `json:"asset"`
	Available string `json:"available"`
	Held      string `json:"held"`
	Total     string `json:"total"`
	Price     string `json:"price,omitempty"`
	Value     string `json:"value,omitempty"`
	Priced    bool   `json:"priced"`
}

func (p *Provider) holdings(ctx context.Context, q query) (any, error) {
	out, total, err := p.currentPositions(ctx, q)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"valuation_currency": "USD",
		"positions":          out,
		"priced_value":       total.String(),
		"source":             "persisted_coinbase_snapshot",
	}, nil
}

func (p *Provider) currentPositions(ctx context.Context, q query) ([]position, decimal.Decimal, error) {
	ds := coinbase.NewDatastore(p.db)
	accounts, err := ds.LoadAccounts(ctx)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			accounts = nil
		} else {
			return nil, decimal.Zero, fmt.Errorf("load persisted coinbase accounts: %w", err)
		}
	}
	prices, err := ds.ProductsPriceMap(ctx)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, decimal.Zero, fmt.Errorf("load persisted coinbase prices: %w", err)
	}
	var out []position
	var total decimal.Decimal
	for _, a := range accounts {
		if q.Account != "" && !strings.EqualFold(q.Account, "coinbase") {
			continue
		}
		if q.Exchange != "" && !strings.EqualFold(q.Exchange, "coinbase") {
			continue
		}
		quantity := a.Available.Add(a.Hold)
		if quantity.IsZero() && !q.IncludeZero {
			continue
		}
		v := position{Account: "coinbase", Exchange: "coinbase", Asset: a.CurrencyID, Available: a.Available.String(), Held: a.Hold.String(), Total: quantity.String()}
		price, ok := valuationPrice(prices, a.CurrencyID)
		if ok {
			value := quantity.Mul(price)
			v.Price, v.Value, v.Priced = price.String(), value.String(), true
			total = total.Add(value)
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Asset < out[j].Asset })
	return out, total, nil
}

// CollectSnapshot saves one portfolio point. It is safe to call repeatedly;
// calls within the same minute replace the same deterministic key.
func (p *Provider) CollectSnapshot(ctx context.Context) error {
	positions, total, err := p.currentPositions(ctx, query{})
	if err != nil {
		return err
	}
	if len(positions) == 0 {
		return errors.New("no persisted portfolio positions are available")
	}
	s := &Snapshot{Timestamp: time.Now().UTC().Truncate(time.Minute), PricedValue: total, PositionCount: len(positions)}
	for _, position := range positions {
		if position.Priced {
			s.PricedPositionCount++
		} else {
			s.UnpricedPositionCount++
		}
	}
	key := path.Join(snapshotKeyspace, s.Timestamp.Format("2006-01-02/15/04"))
	if err := kvutil.SetDB(ctx, p.db, key, s); err != nil {
		return fmt.Errorf("save portfolio snapshot: %w", err)
	}
	return nil
}

func (p *Provider) timeSeries(ctx context.Context, q query, begin, end time.Time) (any, error) {
	if begin.IsZero() || end.IsZero() {
		return nil, &analyticsapi.ClientError{Message: "start and end are required for portfolio time-series"}
	}
	if end.Sub(begin) > 730*24*time.Hour {
		return nil, &analyticsapi.ClientError{Message: "portfolio time-series range cannot exceed 730 days"}
	}
	interval := time.Duration(0)
	if q.Interval != "" {
		var err error
		interval, err = time.ParseDuration(q.Interval)
		if err != nil || interval < time.Minute {
			return nil, &analyticsapi.ClientError{Message: "interval must be a duration of at least one minute"}
		}
	}
	limit := q.Limit
	if limit == 0 {
		limit = 5000
	}
	allBegin, allEnd := kvutil.PathRange(snapshotKeyspace)
	var values []*Snapshot
	err := kvutil.AscendDB(ctx, p.db, allBegin, allEnd, func(_ context.Context, _ kv.Reader, _ string, s *Snapshot) error {
		if s.Timestamp.Before(begin) || !s.Timestamp.Before(end) {
			return nil
		}
		values = append(values, s)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan portfolio snapshots: %w", err)
	}
	if interval > 0 {
		buckets := make(map[time.Time]*Snapshot)
		for _, s := range values {
			bucket := s.Timestamp.Truncate(interval)
			if old, ok := buckets[bucket]; !ok || old.Timestamp.Before(s.Timestamp) {
				buckets[bucket] = s
			}
		}
		values = values[:0]
		for _, s := range buckets {
			values = append(values, s)
		}
		sort.Slice(values, func(i, j int) bool { return values[i].Timestamp.Before(values[j].Timestamp) })
	}
	if len(values) > limit {
		values = values[len(values)-limit:]
	}
	points := make([]map[string]any, 0, len(values))
	for _, s := range values {
		points = append(points, map[string]any{
			"timestamp": s.Timestamp.Format(time.RFC3339), "priced_value": s.PricedValue.String(),
			"position_count": s.PositionCount, "priced_position_count": s.PricedPositionCount,
			"unpriced_position_count": s.UnpricedPositionCount,
		})
	}
	return map[string]any{"points": points, "coverage": "from_first_collected_snapshot"}, nil
}

func valuationPrice(prices map[string]decimal.Decimal, asset string) (decimal.Decimal, bool) {
	if asset == "USD" || asset == "USDC" {
		return decimal.NewFromInt(1), true
	}
	v, ok := prices[asset+"-USD"]
	return v, ok && v.IsPositive()
}

func (p *Provider) portfolioHealth(ctx context.Context, q query) (any, error) {
	h, err := p.holdings(ctx, q)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"portfolio": h,
		"warnings": []string{
			"only persisted Coinbase balances are currently available",
			"unpriced positions are excluded from priced_value",
		},
	}, nil
}

func (p *Provider) jobs(ctx context.Context, q query) (any, error) {
	r := job.NewRunner(p.db)
	var items []map[string]any
	err := r.Scan(ctx, nil, func(_ context.Context, _ kv.Reader, jd *gobs.JobData) error {
		if q.Job != "" && q.Job != jd.ID || q.State != "" && !strings.EqualFold(q.State, string(jd.State)) || q.Type != "" && !strings.EqualFold(q.Type, jd.Typename) {
			return nil
		}
		items = append(items, map[string]any{"uid": jd.ID, "type": jd.Typename, "state": jd.State, "manual": jd.Flags != 0})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan jobs: %w", err)
	}
	return map[string]any{"jobs": items, "health_collection": "not_collected"}, nil
}

func (p *Provider) performance(ctx context.Context, q query, begin, end time.Time) (any, error) {
	var period *timerange.Range
	if !begin.IsZero() || !end.IsZero() {
		period = &timerange.Range{Begin: begin, End: end}
	}
	summary := new(gobs.Summary)
	jobCount := 0
	runner := job.NewRunner(p.db)
	err := runner.Scan(ctx, nil, func(ctx context.Context, r kv.Reader, jd *gobs.JobData) error {
		if q.Job != "" && q.Job != jd.ID || q.Type != "" && !strings.EqualFold(q.Type, jd.Typename) {
			return nil
		}
		var (
			s   *gobs.Summary
			err error
		)
		switch strings.ToLower(jd.Typename) {
		case "looper":
			s, err = looper.Summary(ctx, r, jd.ID, period, false)
		case "waller":
			s, err = waller.Summary(ctx, r, jd.ID, period, false)
		case "watcher":
			s, err = watcher.Summary(ctx, r, jd.ID, period, false)
		case "limiter":
			v, loadErr := limiter.Load(ctx, jd.ID, r)
			if loadErr != nil {
				err = loadErr
			} else {
				s = v.GetSummary(period)
			}
		default:
			return nil
		}
		if err != nil {
			return fmt.Errorf("summarize job %q: %w", jd.ID, err)
		}
		if s == nil || q.Product != "" && !strings.EqualFold(q.Product, s.ProductID) || q.Account != "" && !strings.EqualFold(q.Account, s.Account) || q.Exchange != "" && !strings.EqualFold(q.Exchange, s.Exchange) {
			return nil
		}
		summary.Add(s)
		jobCount++
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("summarize jobs: %w", err)
	}
	return map[string]any{
		"job_count": jobCount, "profit": summary.Profit().String(), "fees": summary.Fees().String(),
		"budget": summary.Budget.String(), "return_percent": summary.ReturnPct().String(),
		"annual_return_percent": summary.AnnualPct().String(),
	}, nil
}

func (p *Provider) candles(ctx context.Context, q query, begin, end time.Time) (any, error) {
	if q.Product == "" {
		return nil, &analyticsapi.ClientError{Message: "product is required"}
	}
	if begin.IsZero() || end.IsZero() {
		return nil, &analyticsapi.ClientError{Message: "start and end are required for candle queries"}
	}
	if end.Sub(begin) > 31*24*time.Hour {
		return nil, &analyticsapi.ClientError{Message: "candle range cannot exceed 31 days"}
	}
	if q.Exchange != "" && !strings.EqualFold(q.Exchange, "coinbase") {
		return nil, &analyticsapi.ClientError{Message: "only persisted coinbase candles are available"}
	}
	if q.Limit == 0 {
		q.Limit = 5000
	}
	ds := coinbase.NewDatastore(p.db)
	points := make([]map[string]string, 0)
	err := ds.ScanCandles(ctx, q.Product, begin, end, func(c *gobs.Candle) error {
		if len(points) >= q.Limit {
			return nil
		}
		points = append(points, map[string]string{
			"start": c.StartTime.Time.UTC().Format(time.RFC3339), "duration": c.Duration.String(),
			"open": c.Open.String(), "high": c.High.String(), "low": c.Low.String(), "close": c.Close.String(), "volume": c.Volume.String(),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan candles: %w", err)
	}
	return map[string]any{"exchange": "coinbase", "product": q.Product, "candles": points}, nil
}
