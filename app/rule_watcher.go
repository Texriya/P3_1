package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const rulesetPollInterval = 2 * time.Second

type notificationResult struct {
	notification *pgconn.Notification
	err          error
}

// watchRuleUpdates subscribes before its first refresh, then uses notifications for fast
// updates and polling to recover missed notifications or transient listener failures.
func watchRuleUpdates(ctx context.Context, dsn string, repository PricingRepository, registry *RuleRegistry) {
	ticker := time.NewTicker(rulesetPollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			log.Printf("ruleset listener connect failed: %v", err)
			if !waitContext(ctx, time.Second) {
				return
			}
			continue
		}
		if _, err := conn.Exec(ctx, `LISTEN ruleset_published`); err != nil {
			log.Printf("ruleset listener subscribe failed: %v", err)
			_ = conn.Close(context.Background())
			if !waitContext(ctx, time.Second) {
				return
			}
			continue
		}
		refreshActiveRules(ctx, repository, registry)
		notifications := make(chan notificationResult, 1)
		go func() {
			for {
				notification, err := conn.WaitForNotification(ctx)
				select {
				case notifications <- notificationResult{notification: notification, err: err}:
				case <-ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		}()
		connected := true
		for connected {
			select {
			case <-ticker.C:
				refreshActiveRules(ctx, repository, registry)
			case result := <-notifications:
				if result.err != nil {
					if !errors.Is(result.err, context.Canceled) {
						log.Printf("ruleset listener disconnected: %v", result.err)
					}
					connected = false
				} else {
					refreshActiveRules(ctx, repository, registry)
				}
			case <-ctx.Done():
				_ = conn.Close(context.Background())
				return
			}
		}
		_ = conn.Close(context.Background())
		if !waitContext(ctx, time.Second) {
			return
		}
	}
}

func refreshActiveRules(ctx context.Context, repository PricingRepository, registry *RuleRegistry) {
	refreshCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	set, err := repository.ActiveRules(refreshCtx)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			log.Printf("active rules refresh failed: %v", err)
		}
		return
	}
	registry.Activate(set)
}

func waitContext(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
