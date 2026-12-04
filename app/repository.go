package main

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type VersionedRules struct {
	Version  int64           `json:"version"`
	Rules    json.RawMessage `json:"rules"`
	Compiled *CompiledRules  `json:"-"`
}

type QuoteContext struct {
	VisitCount     int      `json:"visit_count,omitempty"`
	ClaimedRuleIDs []string `json:"claimed_rule_ids,omitempty"`
}

type QuoteRecord struct {
	ID              string           `json:"id"`
	Cart            []CartLine       `json:"cart"`
	CustomerID      string           `json:"customer_id"`
	BranchID        string           `json:"branch_id"`
	Version         int64            `json:"version"`
	Total           int64            `json:"total"`
	Trace           PriceTrace       `json:"trace"`
	LineAllocations []LineAllocation `json:"line_allocations"`
	Context         QuoteContext     `json:"pricing_context,omitempty"`
	CreatedAt       time.Time        `json:"created_at,omitempty"`
}

type PricingRepository interface {
	PublishRules(context.Context, []byte) (int64, error)
	ActiveRules(context.Context) (VersionedRules, error)
	RulesByVersion(context.Context, int64) (VersionedRules, error)
	SaveQuote(context.Context, *QuoteRecord) error
	GetQuote(context.Context, string) (QuoteRecord, error)
	QuotesSince(context.Context, time.Time, time.Time, string, int) ([]QuoteRecord, error)
	UpdateQuote(context.Context, QuoteRecord) error
	ActiveClaims(context.Context, string, []string) ([]string, error)
	ReserveClaims(context.Context, string, string, []string) ([]ClaimRecord, []string, error)
	ConfirmClaims(context.Context, string, string, []string) ([]ClaimRecord, error)
	ReleaseClaims(context.Context, string) ([]ClaimRecord, error)
	SweepExpiredClaims(context.Context) (int64, error)
}

type postgresPricingRepository struct{ db *pgxpool.Pool }

func (s postgresPricingRepository) PublishRules(ctx context.Context, rules []byte) (int64, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(731904226)); err != nil {
		return 0, err
	}
	var version int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM rule_sets`).Scan(&version); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO rule_sets (version, rules) VALUES ($1, $2::jsonb)`, version, rules); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO active_rule_set (singleton, version) VALUES (TRUE, $1) ON CONFLICT (singleton) DO UPDATE SET version = EXCLUDED.version`, version); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify('ruleset_published', $1)`, strconv.FormatInt(version, 10)); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return version, nil
}

func (s postgresPricingRepository) ActiveRules(ctx context.Context) (VersionedRules, error) {
	var result VersionedRules
	if err := s.db.QueryRow(ctx, `SELECT rs.version, rs.rules FROM active_rule_set AS active JOIN rule_sets AS rs ON rs.version = active.version WHERE active.singleton = TRUE`).Scan(&result.Version, &result.Rules); err != nil {
		return result, err
	}
	return compileVersionedRules(result)
}

func (s postgresPricingRepository) RulesByVersion(ctx context.Context, version int64) (VersionedRules, error) {
	var result VersionedRules
	if err := s.db.QueryRow(ctx, `SELECT version, rules FROM rule_sets WHERE version = $1`, version).Scan(&result.Version, &result.Rules); err != nil {
		return result, err
	}
	return compileVersionedRules(result)
}

func compileVersionedRules(versioned VersionedRules) (VersionedRules, error) {
	rules, err := ParseRules(versioned.Rules)
	if err != nil {
		return VersionedRules{}, err
	}
	compiled, err := CompileRules(rules)
	if err != nil {
		return VersionedRules{}, err
	}
	versioned.Compiled = compiled
	return versioned, nil
}

func (s postgresPricingRepository) SaveQuote(ctx context.Context, quote *QuoteRecord) error {
	cart, err := json.Marshal(quote.Cart)
	if err != nil {
		return err
	}
	trace, err := json.Marshal(quote.Trace)
	if err != nil {
		return err
	}
	allocations, err := json.Marshal(quote.LineAllocations)
	if err != nil {
		return err
	}
	pricingContext, err := json.Marshal(quote.Context)
	if err != nil {
		return err
	}
	return s.db.QueryRow(ctx, `INSERT INTO quotes (cart, customer_id, branch_id, version, total, trace, line_allocations, pricing_context) VALUES ($1::jsonb, $2, $3, $4, $5, $6::jsonb, $7::jsonb, $8::jsonb) RETURNING id::text, created_at`, cart, quote.CustomerID, quote.BranchID, quote.Version, quote.Total, trace, allocations, pricingContext).Scan(&quote.ID, &quote.CreatedAt)
}

func (s postgresPricingRepository) GetQuote(ctx context.Context, id string) (QuoteRecord, error) {
	var quote QuoteRecord
	var cart, trace, allocations, pricingContext []byte
	err := s.db.QueryRow(ctx, `SELECT id::text, cart, customer_id, branch_id, version, total, trace, line_allocations, pricing_context, created_at FROM quotes WHERE id = $1`, id).Scan(&quote.ID, &cart, &quote.CustomerID, &quote.BranchID, &quote.Version, &quote.Total, &trace, &allocations, &pricingContext, &quote.CreatedAt)
	if err != nil {
		return QuoteRecord{}, err
	}
	if err := json.Unmarshal(cart, &quote.Cart); err != nil {
		return QuoteRecord{}, err
	}
	if err := json.Unmarshal(trace, &quote.Trace); err != nil {
		return QuoteRecord{}, err
	}
	if err := json.Unmarshal(allocations, &quote.LineAllocations); err != nil {
		return QuoteRecord{}, err
	}
	if len(pricingContext) != 0 {
		if err := json.Unmarshal(pricingContext, &quote.Context); err != nil {
			return QuoteRecord{}, err
		}
	}
	return quote, nil
}

func (s postgresPricingRepository) QuotesSince(ctx context.Context, since, afterCreatedAt time.Time, afterID string, limit int) ([]QuoteRecord, error) {
	rows, err := s.db.Query(ctx, `SELECT id::text, cart, customer_id, branch_id, version, total, trace, line_allocations, pricing_context, created_at FROM quotes WHERE created_at >= $1 AND ($3::uuid IS NULL OR (created_at, id) > ($2, $3::uuid)) ORDER BY created_at, id LIMIT $4`, since, afterCreatedAt, nullableString(afterID), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	quotes := make([]QuoteRecord, 0, limit)
	for rows.Next() {
		var quote QuoteRecord
		var cart, trace, allocations, pricingContext []byte
		if err := rows.Scan(&quote.ID, &cart, &quote.CustomerID, &quote.BranchID, &quote.Version, &quote.Total, &trace, &allocations, &pricingContext, &quote.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(cart, &quote.Cart); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(trace, &quote.Trace); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(allocations, &quote.LineAllocations); err != nil {
			return nil, err
		}
		if len(pricingContext) != 0 {
			if err := json.Unmarshal(pricingContext, &quote.Context); err != nil {
				return nil, err
			}
		}
		quotes = append(quotes, quote)
	}
	return quotes, rows.Err()
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s postgresPricingRepository) UpdateQuote(ctx context.Context, quote QuoteRecord) error {
	trace, err := json.Marshal(quote.Trace)
	if err != nil {
		return err
	}
	allocations, err := json.Marshal(quote.LineAllocations)
	if err != nil {
		return err
	}
	pricingContext, err := json.Marshal(quote.Context)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE quotes SET total = $2, trace = $3::jsonb, line_allocations = $4::jsonb, pricing_context = $5::jsonb WHERE id = $1`, quote.ID, quote.Total, trace, allocations, pricingContext)
	return err
}
