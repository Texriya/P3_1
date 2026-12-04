package main

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

type ClaimRecord struct {
	RuleID    string    `json:"rule_id"`
	QuoteID   string    `json:"quote_id"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
	Created   bool      `json:"-"`
}

func (s postgresPricingRepository) ActiveClaims(ctx context.Context, customerID string, ruleIDs []string) ([]string, error) {
	if len(ruleIDs) == 0 {
		return []string{}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT DISTINCT rule_id FROM promotion_claims WHERE customer_id = $1 AND rule_id = ANY($2::text[]) AND status IN ('reserved', 'redeemed') AND expires_at > now() ORDER BY rule_id`, customerID, ruleIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}

func (s postgresPricingRepository) ReserveClaims(ctx context.Context, customerID, quoteID string, ruleIDs []string) ([]ClaimRecord, []string, error) {
	ruleIDs = uniqueSorted(ruleIDs)
	if len(ruleIDs) == 0 {
		return []ClaimRecord{}, []string{}, nil
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)
	for _, ruleID := range ruleIDs {
		if err := lockCustomerRule(ctx, tx, customerID, ruleID); err != nil {
			return nil, nil, err
		}
	}
	claims := make([]ClaimRecord, 0, len(ruleIDs))
	blocked := make([]string, 0)
	for _, ruleID := range ruleIDs {
		if _, err := tx.Exec(ctx, `UPDATE promotion_claims SET status = 'released', updated_at = now() WHERE customer_id = $1 AND rule_id = $2 AND status IN ('reserved', 'redeemed') AND expires_at <= now()`, customerID, ruleID); err != nil {
			return nil, nil, err
		}
		var existing ClaimRecord
		err := tx.QueryRow(ctx, `SELECT rule_id, quote_id::text, status, expires_at FROM promotion_claims WHERE customer_id = $1 AND rule_id = $2 AND status IN ('reserved', 'redeemed') AND expires_at > now() ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, customerID, ruleID).Scan(&existing.RuleID, &existing.QuoteID, &existing.Status, &existing.ExpiresAt)
		if err == nil {
			if existing.QuoteID == quoteID {
				claims = append(claims, existing)
			} else {
				blocked = append(blocked, ruleID)
			}
			continue
		}
		if err != pgx.ErrNoRows {
			return nil, nil, err
		}
		var created ClaimRecord
		created.Created = true
		if err := tx.QueryRow(ctx, `INSERT INTO promotion_claims (customer_id, rule_id, quote_id, status, expires_at) VALUES ($1, $2, $3, 'reserved', now() + interval '15 minutes') ON CONFLICT (quote_id, rule_id) DO UPDATE SET status = 'reserved', expires_at = now() + interval '15 minutes', updated_at = now() WHERE promotion_claims.status = 'released' RETURNING rule_id, quote_id::text, status, expires_at`, customerID, ruleID, quoteID).Scan(&created.RuleID, &created.QuoteID, &created.Status, &created.ExpiresAt); err != nil {
			return nil, nil, err
		}
		claims = append(claims, created)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	sort.Slice(claims, func(i, j int) bool { return claims[i].RuleID < claims[j].RuleID })
	return claims, blocked, nil
}

func (s postgresPricingRepository) ConfirmClaims(ctx context.Context, customerID, quoteID string, ruleIDs []string) ([]ClaimRecord, error) {
	ruleIDs = uniqueSorted(ruleIDs)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	for _, ruleID := range ruleIDs {
		if err := lockCustomerRule(ctx, tx, customerID, ruleID); err != nil {
			return nil, err
		}
	}
	claims := make([]ClaimRecord, 0, len(ruleIDs))
	for _, ruleID := range ruleIDs {
		var claim ClaimRecord
		err := tx.QueryRow(ctx, `UPDATE promotion_claims SET status = 'redeemed', expires_at = now() + interval '30 days', updated_at = now() WHERE customer_id = $1 AND rule_id = $2 AND quote_id = $3 AND status = 'reserved' AND expires_at > now() RETURNING rule_id, quote_id::text, status, expires_at`, customerID, ruleID, quoteID).Scan(&claim.RuleID, &claim.QuoteID, &claim.Status, &claim.ExpiresAt)
		if err == pgx.ErrNoRows {
			err = tx.QueryRow(ctx, `SELECT rule_id, quote_id::text, status, expires_at FROM promotion_claims WHERE customer_id = $1 AND rule_id = $2 AND quote_id = $3 AND status = 'redeemed' AND expires_at > now()`, customerID, ruleID, quoteID).Scan(&claim.RuleID, &claim.QuoteID, &claim.Status, &claim.ExpiresAt)
		}
		if err == pgx.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	sort.Slice(claims, func(i, j int) bool { return claims[i].RuleID < claims[j].RuleID })
	return claims, nil
}

func (s postgresPricingRepository) ReleaseClaims(ctx context.Context, quoteID string) ([]ClaimRecord, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT customer_id, rule_id FROM promotion_claims WHERE quote_id = $1 ORDER BY customer_id, rule_id`, quoteID)
	if err != nil {
		return nil, err
	}
	type lockKey struct{ customer, rule string }
	keys := make([]lockKey, 0)
	for rows.Next() {
		var key lockKey
		if err := rows.Scan(&key.customer, &key.rule); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, key := range keys {
		if err := lockCustomerRule(ctx, tx, key.customer, key.rule); err != nil {
			return nil, err
		}
	}
	returned, err := tx.Query(ctx, `UPDATE promotion_claims SET status = 'released', updated_at = now() WHERE quote_id = $1 AND status IN ('reserved', 'redeemed') RETURNING rule_id, quote_id::text, status, expires_at`, quoteID)
	if err != nil {
		return nil, err
	}
	claims := make([]ClaimRecord, 0)
	for returned.Next() {
		var claim ClaimRecord
		if err := returned.Scan(&claim.RuleID, &claim.QuoteID, &claim.Status, &claim.ExpiresAt); err != nil {
			returned.Close()
			return nil, err
		}
		claims = append(claims, claim)
	}
	if err := returned.Err(); err != nil {
		returned.Close()
		return nil, err
	}
	returned.Close()
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	sort.Slice(claims, func(i, j int) bool { return claims[i].RuleID < claims[j].RuleID })
	return claims, nil
}

func (s postgresPricingRepository) SweepExpiredClaims(ctx context.Context) (int64, error) {
	tag, err := s.db.Exec(ctx, `UPDATE promotion_claims SET status = 'released', updated_at = now() WHERE status IN ('reserved', 'redeemed') AND expires_at <= now()`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func lockCustomerRule(ctx context.Context, tx pgx.Tx, customerID, ruleID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, customerID+"\x1f"+ruleID)
	return err
}
