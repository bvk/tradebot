package analytics

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/bvk/tradebot/kvutil"
	"github.com/bvkgo/kv"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The operational keyspaces are owned by the optional analytics adapter. They
// are deliberately separate from Tradebot's trading state and are never read
// by the trading engine.
const (
	heartbeatKeyspace      = "/analytics/v1/job-health"
	orderKeyspace          = "/analytics/v1/orders"
	eventKeyspace          = "/analytics/v1/events"
	reconciliationKeyspace = "/analytics/v1/reconciliation"
	activityKeyspace       = "/analytics/v1/strategy-activity"
)

// JobHeartbeat is the latest observed health signal for one job.
type JobHeartbeat struct {
	JobID                string
	At                   time.Time
	State                string
	LastSuccessfulAction time.Time
	LastErrorCategory    string
	LastErrorAt          time.Time
	PauseReason          string
}

// OrderLifecycle is a sanitized order state record. It contains no exchange
// payload, API key, client secret, or raw error text.
type OrderLifecycle struct {
	ID                string
	JobID             string
	Account           string
	Exchange          string
	Product           string
	Side              string
	State             string
	TerminalReason    string
	RequestedQuantity decimal.Decimal
	FilledQuantity    decimal.Decimal
	LimitPrice        decimal.Decimal
	AverageFillPrice  decimal.Decimal
	SubmittedAt       time.Time
	FirstFillAt       time.Time
	FinalFillAt       time.Time
	UpdatedAt         time.Time
	RetryCount        int
	ErrorCategory     string
}

// OperationalEvent is a bounded, safe event-timeline item.
type OperationalEvent struct {
	ID            string
	At            time.Time
	Type          string
	Severity      string
	EntityType    string
	EntityID      string
	CorrelationID string
	Attributes    map[string]string
}

// ReconciliationResult compares expected and reported state without mutating
// either source. Classification is normally matched, mismatch, or inconclusive.
type ReconciliationResult struct {
	ID                 string
	At                 time.Time
	Account            string
	Exchange           string
	EntityType         string
	EntityID           string
	Asset              string
	Classification     string
	Confidence         string
	ExpectedQuantity   decimal.Decimal
	ReportedQuantity   decimal.Decimal
	DifferenceQuantity decimal.Decimal
	Price              decimal.Decimal
	HasPrice           bool
}

// StrategyActivity captures decision telemetry rather than executing a trade.
type StrategyActivity struct {
	ID             string
	JobID          string
	Product        string
	Exchange       string
	At             time.Time
	Kind           string
	Reason         string
	OpenBuyReserve decimal.Decimal
	Budget         decimal.Decimal
}

// Recorder is used only by the separately deployed analytics adapter. Each
// method validates the normalized data then persists it in the analytics
// namespace; it never calls an exchange or Tradebot control surface.
type Recorder struct{ db kv.Database }

func NewRecorder(db kv.Database) *Recorder { return &Recorder{db: db} }

func (r *Recorder) RecordHeartbeat(ctx context.Context, v JobHeartbeat) error {
	if strings.TrimSpace(v.JobID) == "" {
		return errors.New("heartbeat job ID is required")
	}
	v.At = eventTime(v.At)
	return setOperational(ctx, r.db, path.Join(heartbeatKeyspace, v.JobID), &v)
}

func (r *Recorder) RecordOrder(ctx context.Context, v OrderLifecycle) error {
	if strings.TrimSpace(v.ID) == "" || strings.TrimSpace(v.State) == "" {
		return errors.New("order ID and state are required")
	}
	v.UpdatedAt = eventTime(v.UpdatedAt)
	if previous, err := kvutil.GetDB[OrderLifecycle](ctx, r.db, path.Join(orderKeyspace, v.ID)); err == nil {
		mergeOrderLifecycle(&v, previous)
	}
	if err := setOperational(ctx, r.db, path.Join(orderKeyspace, v.ID), &v); err != nil {
		return err
	}
	return r.RecordEvent(ctx, OperationalEvent{
		At: v.UpdatedAt, Type: "order.lifecycle", Severity: orderSeverity(v),
		EntityType: "order", EntityID: v.ID, CorrelationID: v.JobID,
		Attributes: map[string]string{"state": v.State, "exchange": v.Exchange, "product": v.Product, "side": v.Side},
	})
}

func mergeOrderLifecycle(current, previous *OrderLifecycle) {
	if current.JobID == "" {
		current.JobID = previous.JobID
	}
	if current.Account == "" {
		current.Account = previous.Account
	}
	if current.Exchange == "" {
		current.Exchange = previous.Exchange
	}
	if current.Product == "" {
		current.Product = previous.Product
	}
	if current.Side == "" {
		current.Side = previous.Side
	}
	if current.RequestedQuantity.IsZero() {
		current.RequestedQuantity = previous.RequestedQuantity
	}
	if current.LimitPrice.IsZero() {
		current.LimitPrice = previous.LimitPrice
	}
	if current.SubmittedAt.IsZero() {
		current.SubmittedAt = previous.SubmittedAt
	}
	if current.FirstFillAt.IsZero() {
		current.FirstFillAt = previous.FirstFillAt
	}
	if current.FinalFillAt.IsZero() {
		current.FinalFillAt = previous.FinalFillAt
	}
}

func (r *Recorder) RecordEvent(ctx context.Context, v OperationalEvent) error {
	if strings.TrimSpace(v.Type) == "" {
		return errors.New("event type is required")
	}
	v.At = eventTime(v.At)
	if v.ID == "" {
		v.ID = uuid.NewString()
	}
	if v.Severity == "" {
		v.Severity = "info"
	}
	key := path.Join(eventKeyspace, v.At.UTC().Format("2006-01-02/15"), v.ID)
	return setOperational(ctx, r.db, key, &v)
}

func (r *Recorder) RecordReconciliation(ctx context.Context, v ReconciliationResult) error {
	if strings.TrimSpace(v.EntityType) == "" || strings.TrimSpace(v.Classification) == "" {
		return errors.New("reconciliation entity type and classification are required")
	}
	v.At = eventTime(v.At)
	if v.ID == "" {
		v.ID = uuid.NewString()
	}
	key := path.Join(reconciliationKeyspace, v.At.UTC().Format("2006-01-02/15"), v.ID)
	return setOperational(ctx, r.db, key, &v)
}

func (r *Recorder) RecordStrategyActivity(ctx context.Context, v StrategyActivity) error {
	if strings.TrimSpace(v.JobID) == "" || strings.TrimSpace(v.Kind) == "" {
		return errors.New("strategy activity job ID and kind are required")
	}
	v.At = eventTime(v.At)
	if v.ID == "" {
		v.ID = uuid.NewString()
	}
	key := path.Join(activityKeyspace, v.At.UTC().Format("2006-01-02/15"), v.ID)
	return setOperational(ctx, r.db, key, &v)
}

func setOperational[T any](ctx context.Context, db kv.Database, key string, value *T) error {
	if err := kvutil.SetDB(ctx, db, key, value); err != nil {
		return fmt.Errorf("persist analytics operational data: %w", err)
	}
	return nil
}

func eventTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t.UTC()
}

func orderSeverity(v OrderLifecycle) string {
	if v.ErrorCategory != "" || v.TerminalReason != "" {
		return "warning"
	}
	return "info"
}
