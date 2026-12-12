package analytics

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/bvk/tradebot/gobs"
	"github.com/bvk/tradebot/job"
	"github.com/bvk/tradebot/kvutil"
	"github.com/bvkgo/kv"
)

// Collector records the analytics data that can be observed safely from the
// running Tradebot process. It is started only by the opt-in private API.
type Collector struct {
	Provider *Provider
	Recorder *Recorder
	db       kv.Database

	SnapshotEvery  time.Duration
	HeartbeatEvery time.Duration
	Retention      time.Duration
	Report         func(context.Context, error)

	mu     sync.Mutex
	states map[string]string
}

func NewCollector(db kv.Database) *Collector {
	return &Collector{
		Provider:       NewProvider(db),
		Recorder:       NewRecorder(db),
		db:             db,
		SnapshotEvery:  5 * time.Minute,
		HeartbeatEvery: time.Minute,
		Retention:      730 * 24 * time.Hour,
		states:         make(map[string]string),
	}
}

// Run records an initial heartbeat/snapshot, then continues until ctx ends.
func (c *Collector) Run(ctx context.Context) {
	c.collectHeartbeats(ctx)
	c.collectSnapshot(ctx)
	c.prune(ctx)
	heartbeats := time.NewTicker(c.HeartbeatEvery)
	snapshots := time.NewTicker(c.SnapshotEvery)
	pruning := time.NewTicker(24 * time.Hour)
	defer heartbeats.Stop()
	defer snapshots.Stop()
	defer pruning.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeats.C:
			c.collectHeartbeats(ctx)
		case <-snapshots.C:
			c.collectSnapshot(ctx)
		case <-pruning.C:
			c.prune(ctx)
		}
	}
}

func (c *Collector) prune(ctx context.Context) {
	if c.Retention <= 0 {
		return
	}
	cutoff := time.Now().UTC().Add(-c.Retention)
	for _, err := range []error{
		pruneValues[Snapshot](ctx, c.db, snapshotKeyspace, cutoff, func(v *Snapshot) time.Time { return v.Timestamp }),
		pruneValues[OperationalEvent](ctx, c.db, eventKeyspace, cutoff, func(v *OperationalEvent) time.Time { return v.At }),
		pruneValues[ReconciliationResult](ctx, c.db, reconciliationKeyspace, cutoff, func(v *ReconciliationResult) time.Time { return v.At }),
		pruneValues[StrategyActivity](ctx, c.db, activityKeyspace, cutoff, func(v *StrategyActivity) time.Time { return v.At }),
		pruneValues[OrderLifecycle](ctx, c.db, orderKeyspace, cutoff, func(v *OrderLifecycle) time.Time { return v.UpdatedAt }),
	} {
		if err != nil {
			c.report(ctx, fmt.Errorf("analytics retention pruning: %w", err))
		}
	}
}

func pruneValues[T any](ctx context.Context, db kv.Database, keyspace string, cutoff time.Time, timestamp func(*T) time.Time) error {
	begin, end := kvutil.PathRange(keyspace)
	var keys []string
	if err := kvutil.AscendDB[T](ctx, db, begin, end, func(_ context.Context, _ kv.Reader, key string, value *T) error {
		if at := timestamp(value); !at.IsZero() && at.Before(cutoff) {
			keys = append(keys, key)
		}
		return nil
	}); err != nil {
		return err
	}
	if len(keys) == 0 {
		return nil
	}
	return kv.WithReadWriter(ctx, db, func(ctx context.Context, rw kv.ReadWriter) error {
		for _, key := range keys {
			if err := rw.Delete(ctx, key); err != nil {
				return err
			}
		}
		return nil
	})
}

func (c *Collector) collectSnapshot(ctx context.Context) {
	if err := c.Provider.CollectSnapshot(ctx); err != nil {
		c.report(ctx, fmt.Errorf("analytics portfolio snapshot: %w", err))
	}
}

func (c *Collector) collectHeartbeats(ctx context.Context) {
	runner := job.NewRunner(c.db)
	err := runner.Scan(ctx, nil, func(ctx context.Context, _ kv.Reader, jd *gobs.JobData) error {
		state := string(jd.State)
		if err := c.Recorder.RecordHeartbeat(ctx, JobHeartbeat{
			JobID: jd.ID, At: time.Now().UTC(), State: state,
		}); err != nil {
			return err
		}
		c.mu.Lock()
		previous, known := c.states[jd.ID]
		c.states[jd.ID] = state
		c.mu.Unlock()
		if !known || previous != state {
			if err := c.Recorder.RecordEvent(ctx, OperationalEvent{
				Type: "job.state", Severity: "info", EntityType: "job", EntityID: jd.ID,
				Attributes: map[string]string{"state": state, "previous_state": previous},
			}); err != nil {
				return err
			}
			if err := c.Recorder.RecordStrategyActivity(ctx, StrategyActivity{
				JobID: jd.ID, At: time.Now().UTC(), Kind: "job_state", Reason: state,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.report(ctx, fmt.Errorf("analytics job heartbeat collection: %w", err))
	}
}

func (c *Collector) report(ctx context.Context, err error) {
	if c.Report != nil {
		c.Report(ctx, err)
	}
}
