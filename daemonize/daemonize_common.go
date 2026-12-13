// Copyright (c) 2023 BVK Chaitanya

package daemonize

import (
	"context"
	"log"
	"os"
	"time"
)

// HealthChecker checks the newly spawned process from its parent. Returning
// retry=true asks Daemonize to wait and try again.
type HealthChecker = func(ctx context.Context, child *os.Process) (retry bool, err error)

func retryCheck(ctx context.Context, proc *os.Process, check HealthChecker) (retry bool, err error) {
	for retry, err = check(ctx, proc); retry && ctx.Err() == nil; retry, err = check(ctx, proc) {
		if err != nil {
			log.Printf("warning: background process is not yet initialized (retrying): %v", err)
			sctx, scancel := context.WithTimeout(ctx, time.Second)
			<-sctx.Done()
			scancel()
		}
	}
	return
}
