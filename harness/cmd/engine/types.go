package main

import (
	"encoding/json"
	"time"
)

type cartLine struct {
	ID          string   `json:"id"`
	ItemID      string   `json:"item_id"`
	CategoryIDs []string `json:"category_ids,omitempty"`
	Quantity    int      `json:"quantity"`
	UnitPrice   int64    `json:"unit_price"`
}

type appliedPromotion struct {
	Rule   string   `json:"rule"`
	Units  []string `json:"units"`
	Saving int64    `json:"saving"`
}

type rejectedPromotion struct {
	Rule   string `json:"rule"`
	Reason string `json:"reason"`
}

type priceTrace struct {
	Applied  []appliedPromotion  `json:"applied"`
	Rejected []rejectedPromotion `json:"rejected"`
	Version  int64               `json:"version"`
}

type lineAllocation struct {
	LineID        string `json:"line_id"`
	Gross         int64  `json:"gross"`
	ItemDiscount  int64  `json:"item_discount"`
	OrderDiscount int64  `json:"order_discount"`
	Discount      int64  `json:"discount"`
	Paid          int64  `json:"paid"`
}

type quoteResponse struct {
	ID              string           `json:"id"`
	Cart            []cartLine       `json:"cart"`
	CustomerID      string           `json:"customer_id"`
	BranchID        string           `json:"branch_id"`
	Version         int64            `json:"version"`
	Total           int64            `json:"total"`
	Trace           priceTrace       `json:"trace"`
	LineAllocations []lineAllocation `json:"line_allocations"`
	CreatedAt       time.Time        `json:"created_at"`
}

type replayResponse struct {
	QuoteID         string           `json:"quote_id"`
	Version         int64            `json:"version"`
	Total           int64            `json:"total"`
	Trace           priceTrace       `json:"trace"`
	LineAllocations []lineAllocation `json:"line_allocations"`
	MatchesStored   bool             `json:"matches_stored"`
}

type goldenCase struct {
	Name          string          `json:"name"`
	GreedyWrong   bool            `json:"greedy_wrong"`
	Rules         json.RawMessage `json:"rules"`
	Cart          []cartLine      `json:"cart"`
	ExpectedTotal int64           `json:"expected_total"`
}

type quoteRef struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

type manifest struct {
	InitialRules     json.RawMessage `json:"initial_rules"`
	InitialVersion   int64           `json:"initial_version"`
	PublishedVersion int64           `json:"published_version"`
	Golden           []quoteRef      `json:"golden_quotes"`
	Old              []quoteRef      `json:"old_quotes"`
	Load             []quoteRef      `json:"load_quotes"`
	Determinism      []quoteRef      `json:"determinism_quotes"`
	Redemption       []quoteRef      `json:"redemption_quotes"`
	WinnerID         string          `json:"redemption_winner_id"`
}

type loadReport struct {
	TargetRPS       int     `json:"target_rps"`
	Attempted       int     `json:"attempted"`
	Succeeded       int     `json:"succeeded"`
	Failed          int     `json:"failed"`
	AchievedRPS     float64 `json:"achieved_rps"`
	P50MS           float64 `json:"p50_ms"`
	P95MS           float64 `json:"p95_ms"`
	P99MS           float64 `json:"p99_ms"`
	BeforeVersion   int64   `json:"before_version"`
	AfterVersion    int64   `json:"after_version"`
	VersionMismatch int     `json:"version_mismatch"`
}
