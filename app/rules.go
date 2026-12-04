package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type RuleType string

const (
	RulePercentage     RuleType = "percentage"
	RuleFixed          RuleType = "fixed"
	RuleBuyXGetY       RuleType = "buy_x_get_y"
	RuleBundlePrice    RuleType = "bundle_price"
	RuleSpendThreshold RuleType = "spend_threshold"
	RuleNthVisit       RuleType = "nth_visit"
	RuleOncePer30Days  RuleType = "once_per_30_days"
)

type Rule struct {
	ID               string          `json:"id"`
	Type             RuleType        `json:"type"`
	Priority         int             `json:"priority"`
	ExclusivityGroup string          `json:"exclusivity_group"`
	Stackable        bool            `json:"stackable"`
	Params           json.RawMessage `json:"params"`
}

// RuleParams keeps all monetary values in minor units. Percentage is in basis points.
type RuleParams struct {
	ItemIDs       []string `json:"item_ids,omitempty"`
	CategoryIDs   []string `json:"category_ids,omitempty"`
	PercentBPS    int64    `json:"percent_bps,omitempty"`
	Amount        int64    `json:"amount,omitempty"`
	BuyQuantity   int      `json:"buy_quantity,omitempty"`
	GetQuantity   int      `json:"get_quantity,omitempty"`
	BuyItemIDs    []string `json:"buy_item_ids,omitempty"`
	GetItemIDs    []string `json:"get_item_ids,omitempty"`
	BundleItemIDs []string `json:"bundle_item_ids,omitempty"`
	BundlePrice   int64    `json:"bundle_price,omitempty"`
	Threshold     int64    `json:"threshold,omitempty"`
	Discount      int64    `json:"discount,omitempty"`
	VisitNumber   int      `json:"visit_number,omitempty"`
	WindowDays    int      `json:"window_days,omitempty"`
}

type CompiledRule struct {
	Rule
	Params RuleParams
}

type CompiledRules struct {
	Rules            []CompiledRule
	ByItem           map[string][]int
	ByCategory       map[string][]int
	Global           []int
	OncePer30DaysIDs []string
}

func ParseRules(data []byte) ([]Rule, error) {
	var rules []Rule
	if err := json.Unmarshal(data, &rules); err != nil {
		return nil, fmt.Errorf("decode rules: %w", err)
	}
	if rules == nil {
		return nil, fmt.Errorf("rules must be a JSON array")
	}
	seen := make(map[string]struct{}, len(rules))
	for i := range rules {
		r := &rules[i]
		if r.ID == "" {
			return nil, fmt.Errorf("rule %d: id is required", i)
		}
		if _, ok := seen[r.ID]; ok {
			return nil, fmt.Errorf("rule %q: duplicate id", r.ID)
		}
		seen[r.ID] = struct{}{}
		if r.Params == nil || string(r.Params) == "null" {
			return nil, fmt.Errorf("rule %q: params are required", r.ID)
		}
		if err := validateAndNormalizeRule(r); err != nil {
			return nil, fmt.Errorf("rule %q: %w", r.ID, err)
		}
	}
	return rules, nil
}

func CompileRules(rules []Rule) (*CompiledRules, error) {
	out := &CompiledRules{ByItem: make(map[string][]int), ByCategory: make(map[string][]int)}
	seen := make(map[string]struct{}, len(rules))
	for _, raw := range rules {
		r := raw
		if r.ID == "" {
			return nil, fmt.Errorf("rule id is required")
		}
		if _, exists := seen[r.ID]; exists {
			return nil, fmt.Errorf("rule %q: duplicate id", r.ID)
		}
		seen[r.ID] = struct{}{}
		if err := validateAndNormalizeRule(&r); err != nil {
			return nil, fmt.Errorf("rule %q: %w", r.ID, err)
		}
		var params RuleParams
		if err := json.Unmarshal(r.Params, &params); err != nil {
			return nil, fmt.Errorf("rule %q: decode params: %w", r.ID, err)
		}
		idx := len(out.Rules)
		out.Rules = append(out.Rules, CompiledRule{Rule: r, Params: params})
		if r.Type == RuleOncePer30Days {
			out.OncePer30DaysIDs = append(out.OncePer30DaysIDs, r.ID)
		}
		if len(params.ItemIDs)+len(params.BuyItemIDs)+len(params.GetItemIDs)+len(params.BundleItemIDs) == 0 && len(params.CategoryIDs) == 0 {
			out.Global = append(out.Global, idx)
		}
		for _, id := range uniqueSorted(append(append(append(append([]string{}, params.ItemIDs...), params.BuyItemIDs...), params.GetItemIDs...), params.BundleItemIDs...)) {
			out.ByItem[id] = append(out.ByItem[id], idx)
		}
		for _, id := range uniqueSorted(params.CategoryIDs) {
			out.ByCategory[id] = append(out.ByCategory[id], idx)
		}
	}
	return out, nil
}

func (c *CompiledRules) Relevant(itemID string, categoryIDs []string) []CompiledRule {
	if c == nil {
		return nil
	}
	seen := make(map[int]struct{})
	indices := append([]int(nil), c.Global...)
	for _, i := range c.ByItem[itemID] {
		indices = append(indices, i)
	}
	for _, category := range categoryIDs {
		indices = append(indices, c.ByCategory[category]...)
	}
	for _, i := range indices {
		seen[i] = struct{}{}
	}
	indices = indices[:0]
	for i := range seen {
		indices = append(indices, i)
	}
	slices.SortFunc(indices, func(a, b int) int { return strings.Compare(c.Rules[a].ID, c.Rules[b].ID) })
	result := make([]CompiledRule, 0, len(indices))
	for _, i := range indices {
		result = append(result, c.Rules[i])
	}
	return result
}

func validateAndNormalizeRule(r *Rule) error {
	if r.Type != RulePercentage && r.Type != RuleFixed && r.Type != RuleBuyXGetY && r.Type != RuleBundlePrice && r.Type != RuleSpendThreshold && r.Type != RuleNthVisit && r.Type != RuleOncePer30Days {
		return fmt.Errorf("unsupported type %q", r.Type)
	}
	if len(r.Params) == 0 || string(r.Params) == "null" {
		return fmt.Errorf("params are required")
	}
	var p RuleParams
	if err := json.Unmarshal(r.Params, &p); err != nil {
		return fmt.Errorf("invalid params: %w", err)
	}
	if r.Type == RulePercentage && (p.PercentBPS <= 0 || p.PercentBPS > 10000) {
		return fmt.Errorf("percent_bps must be in 1..10000")
	}
	if r.Type == RuleFixed && p.Amount <= 0 {
		return fmt.Errorf("amount must be positive minor units")
	}
	if r.Type == RuleBuyXGetY {
		if p.BuyQuantity <= 0 || p.GetQuantity <= 0 {
			return fmt.Errorf("buy_quantity and get_quantity must be positive")
		}
		if len(p.BuyItemIDs)+len(p.ItemIDs)+len(p.CategoryIDs) == 0 || len(p.GetItemIDs)+len(p.ItemIDs)+len(p.CategoryIDs) == 0 {
			return fmt.Errorf("buy and get selectors are required")
		}
	}
	if r.Type == RuleBundlePrice && (len(p.BundleItemIDs) == 0 || p.BundlePrice < 0) {
		return fmt.Errorf("bundle_item_ids and non-negative bundle_price are required")
	}
	if r.Type == RuleSpendThreshold && (p.Threshold <= 0 || p.Discount <= 0 || p.Discount > p.Threshold) {
		return fmt.Errorf("threshold and discount must be positive and discount cannot exceed threshold")
	}
	if r.Type == RuleNthVisit && (p.VisitNumber <= 0 || p.Discount <= 0) {
		return fmt.Errorf("visit_number and positive discount are required")
	}
	if r.Type == RuleOncePer30Days {
		if p.Discount <= 0 {
			return fmt.Errorf("discount must be positive")
		}
		p.WindowDays = 30
		encoded, _ := json.Marshal(p)
		r.Params = encoded
	}
	if r.Type == RulePercentage || r.Type == RuleFixed {
		if len(p.ItemIDs)+len(p.CategoryIDs) == 0 {
			return fmt.Errorf("item_ids or category_ids must target at least one item or category")
		}
	}
	return nil
}

func uniqueSorted(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, v := range values {
		if v != "" {
			set[v] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

type CartLine struct {
	ID          string   `json:"id"`
	ItemID      string   `json:"item_id"`
	CategoryIDs []string `json:"category_ids"`
	Quantity    int      `json:"quantity"`
	UnitPrice   int64    `json:"unit_price"`
}

type CartUnit struct {
	ID          string   `json:"id"`
	LineID      string   `json:"line_id"`
	ItemID      string   `json:"item_id"`
	CategoryIDs []string `json:"category_ids"`
	UnitPrice   int64    `json:"unit_price"`
}

func ExpandCart(lines []CartLine) ([]CartUnit, error) {
	units := make([]CartUnit, 0)
	seen := make(map[string]struct{}, len(lines))
	for _, line := range lines {
		if line.ID == "" || line.ItemID == "" {
			return nil, fmt.Errorf("line id and item_id are required")
		}
		if _, exists := seen[line.ID]; exists {
			return nil, fmt.Errorf("duplicate line id %q", line.ID)
		}
		seen[line.ID] = struct{}{}
		if line.Quantity <= 0 {
			return nil, fmt.Errorf("line %q: quantity must be positive", line.ID)
		}
		if line.UnitPrice < 0 {
			return nil, fmt.Errorf("line %q: unit_price cannot be negative", line.ID)
		}
		for n := 1; n <= line.Quantity; n++ {
			units = append(units, CartUnit{ID: fmt.Sprintf("%s#%d", line.ID, n), LineID: line.ID, ItemID: line.ItemID, CategoryIDs: append([]string(nil), line.CategoryIDs...), UnitPrice: line.UnitPrice})
		}
	}
	return units, nil
}
