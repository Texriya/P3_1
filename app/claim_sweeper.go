package main

import (
	"context"
	"log"
	"time"
)

func runClaimSweeper(ctx context.Context, repository PricingRepository, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := repository.SweepExpiredClaims(ctx); err != nil && ctx.Err() == nil {
			log.Printf("claim sweeper failed: %v", err)
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}
