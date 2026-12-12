package subcmds

import (
	"context"

	"github.com/bvk/tradebot/analytics"
	"github.com/bvkgo/kv"
)

// startAnalyticsCollector records local analytics for every Tradebot run. It
// does not open a listener or make data available outside this process.
func startAnalyticsCollector(ctx context.Context, db kv.Database, report func(context.Context, error)) *analytics.Collector {
	collector := analytics.NewCollector(db)
	collector.Report = report
	go collector.Run(ctx)
	return collector
}
