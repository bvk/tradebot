package analytics

import (
	"context"
	"time"

	"github.com/bvk/tradebot/exchange"
	"github.com/bvkgo/kv"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Telemetry decorates Tradebot product operations with safe lifecycle records.
// It is installed only inside the running Tradebot process.
type Telemetry struct{ recorder *Recorder }

func NewTelemetry(db kv.Database) *Telemetry { return &Telemetry{recorder: NewRecorder(db)} }

func (t *Telemetry) WrapProduct(jobID string, product exchange.Product) exchange.Product {
	if t == nil || jobID == "" {
		return product
	}
	return telemetryProduct{Product: product, telemetry: t, jobID: jobID}
}

type telemetryProduct struct {
	exchange.Product
	telemetry *Telemetry
	jobID     string
}

func (p telemetryProduct) LimitBuy(ctx context.Context, clientID uuid.UUID, size, price decimal.Decimal) (exchange.Order, error) {
	order, err := p.Product.LimitBuy(ctx, clientID, size, price)
	p.telemetry.submitted(ctx, p, order, err, "BUY", size, price)
	return order, err
}

func (p telemetryProduct) LimitSell(ctx context.Context, clientID uuid.UUID, size, price decimal.Decimal) (exchange.Order, error) {
	order, err := p.Product.LimitSell(ctx, clientID, size, price)
	p.telemetry.submitted(ctx, p, order, err, "SELL", size, price)
	return order, err
}

func (p telemetryProduct) Cancel(ctx context.Context, serverID string) error {
	err := p.Product.Cancel(ctx, serverID)
	if err == nil {
		_ = p.telemetry.recorder.RecordOrder(ctx, OrderLifecycle{ID: serverID, JobID: p.jobID, Account: p.AccountName(), Exchange: p.ExchangeName(), Product: p.ProductID(), State: "cancel_requested", UpdatedAt: time.Now().UTC()})
	}
	return err
}

func (p telemetryProduct) Get(ctx context.Context, serverID string) (exchange.OrderDetail, error) {
	detail, err := p.Product.Get(ctx, serverID)
	if err == nil {
		p.telemetry.detail(ctx, p, detail)
	}
	return detail, err
}

func (t *Telemetry) submitted(ctx context.Context, p telemetryProduct, order exchange.Order, err error, side string, size, price decimal.Decimal) {
	if err != nil {
		return
	}
	_ = t.recorder.RecordOrder(ctx, OrderLifecycle{ID: order.ServerID(), JobID: p.jobID, Account: p.AccountName(), Exchange: p.ExchangeName(), Product: p.ProductID(), Side: side, State: "submitted", RequestedQuantity: size, LimitPrice: price, SubmittedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()})
	_ = t.recorder.RecordStrategyActivity(ctx, StrategyActivity{JobID: p.jobID, Product: p.ProductID(), Exchange: p.ExchangeName(), At: time.Now().UTC(), Kind: "order_submitted"})
}

func (t *Telemetry) detail(ctx context.Context, p telemetryProduct, detail exchange.OrderDetail) {
	now := time.Now().UTC()
	filled := detail.ExecutedSize()
	average := decimal.Zero
	if filled.IsPositive() {
		average = detail.ExecutedValue().Div(filled)
	}
	v := OrderLifecycle{ID: detail.ServerID(), JobID: p.jobID, Account: p.AccountName(), Exchange: p.ExchangeName(), Product: p.ProductID(), Side: detail.OrderSide(), State: detail.OrderStatus(), FilledQuantity: filled, AverageFillPrice: average, SubmittedAt: detail.CreatedAt().Time, UpdatedAt: now}
	if filled.IsPositive() {
		v.FirstFillAt = now
	}
	if detail.IsDone() {
		v.FinalFillAt = detail.FinishedAt().Time
		if v.FinalFillAt.IsZero() {
			v.FinalFillAt = now
		}
	}
	_ = t.recorder.RecordOrder(ctx, v)
}
