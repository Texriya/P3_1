package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

type pricingAPI struct {
	repository PricingRepository
	registry   *RuleRegistry
}

type quoteRequest struct {
	Cart       []CartLine `json:"cart"`
	CustomerID string     `json:"customer_id"`
	BranchID   string     `json:"branch_id"`
	VisitCount int        `json:"visit_count,omitempty"`
}

type replayResponse struct {
	QuoteID         string           `json:"quote_id"`
	Version         int64            `json:"version"`
	Total           int64            `json:"total"`
	Trace           PriceTrace       `json:"trace"`
	LineAllocations []LineAllocation `json:"line_allocations"`
	MatchesStored   bool             `json:"matches_stored"`
}

func (a pricingAPI) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /rulesets", a.publishRules)
	mux.HandleFunc("GET /rulesets/active", a.activeRules)
	mux.HandleFunc("POST /quotes", a.createQuote)
	mux.HandleFunc("GET /quotes/{id}", a.getQuote)
	mux.HandleFunc("GET /quotes/{id}/replay", a.replayQuote)
	mux.HandleFunc("POST /quotes/{id}/redeem", a.redeemQuote)
	mux.HandleFunc("POST /quotes/{id}/release", a.releaseQuote)
	mux.HandleFunc("POST /simulate", a.simulate)
}

const simulationPageSize = 500

type simulationResponse struct {
	WindowStart    time.Time `json:"window_start"`
	WindowEnd      time.Time `json:"window_end"`
	QuoteCount     int64     `json:"quote_count"`
	OriginalTotal  int64     `json:"original_total"`
	SimulatedTotal int64     `json:"simulated_total"`
	TotalDelta     int64     `json:"total_delta"`
}

func (a pricingAPI) simulate(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		http.Error(w, "draft rules body is too large or unreadable", http.StatusBadRequest)
		return
	}
	rules, err := ParseRules(raw)
	if err != nil {
		http.Error(w, "invalid draft rules: "+err.Error(), http.StatusBadRequest)
		return
	}
	compiled, err := CompileRules(rules)
	if err != nil {
		http.Error(w, "invalid draft rules: "+err.Error(), http.StatusBadRequest)
		return
	}
	windowEnd := time.Now().UTC()
	windowStart := windowEnd.Add(-7 * 24 * time.Hour)
	result := simulationResponse{WindowStart: windowStart, WindowEnd: windowEnd}
	afterCreatedAt := windowStart
	afterID := ""
	for {
		quotes, err := a.repository.QuotesSince(r.Context(), windowStart, afterCreatedAt, afterID, simulationPageSize)
		if err != nil {
			http.Error(w, "could not read recent quotes", http.StatusInternalServerError)
			return
		}
		for _, quote := range quotes {
			units, err := ExpandCart(quote.Cart)
			if err != nil {
				http.Error(w, "a stored cart is invalid", http.StatusInternalServerError)
				return
			}
			draft := PriceCart(compiled, units, PriceContext{VisitCount: quote.Context.VisitCount, ClaimedRuleIDs: stringSet(quote.Context.ClaimedRuleIDs)})
			var ok bool
			if result.OriginalTotal, ok = addInt64(result.OriginalTotal, quote.Total); !ok {
				http.Error(w, "simulation total overflow", http.StatusInternalServerError)
				return
			}
			if result.SimulatedTotal, ok = addInt64(result.SimulatedTotal, draft.Total); !ok {
				http.Error(w, "simulation total overflow", http.StatusInternalServerError)
				return
			}
			result.QuoteCount++
			afterCreatedAt, afterID = quote.CreatedAt, quote.ID
		}
		if len(quotes) < simulationPageSize {
			break
		}
	}
	var ok bool
	if result.TotalDelta, ok = subtractInt64(result.SimulatedTotal, result.OriginalTotal); !ok {
		http.Error(w, "simulation delta overflow", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func addInt64(a, b int64) (int64, bool) {
	if b > 0 && a > maxMoneyInt64-b || b < 0 && a < minMoneyInt64-b {
		return 0, false
	}
	return a + b, true
}

func subtractInt64(a, b int64) (int64, bool) {
	if b > 0 && a < minMoneyInt64+b || b < 0 && a > maxMoneyInt64+b {
		return 0, false
	}
	return a - b, true
}

const (
	maxMoneyInt64 = int64(1<<63 - 1)
	minMoneyInt64 = -maxMoneyInt64 - 1
)

func (a pricingAPI) publishRules(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		http.Error(w, "rules body is too large or unreadable", http.StatusBadRequest)
		return
	}
	rules, err := ParseRules(raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	compiled, err := CompileRules(rules)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	canonical, err := json.Marshal(rules)
	if err != nil {
		http.Error(w, "could not encode rules", http.StatusInternalServerError)
		return
	}
	version, err := a.repository.PublishRules(r.Context(), canonical)
	if err != nil {
		http.Error(w, "could not publish rules", http.StatusInternalServerError)
		return
	}
	a.registry.Activate(VersionedRules{Version: version, Rules: canonical, Compiled: compiled})
	writeJSON(w, http.StatusCreated, map[string]int64{"version": version})
}

func (a pricingAPI) activeRules(w http.ResponseWriter, r *http.Request) {
	active := a.registry.Active()
	if active == nil {
		http.Error(w, "no active rule set", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Version int64           `json:"version"`
		Rules   json.RawMessage `json:"rules"`
	}{Version: active.Version, Rules: active.Rules})
}

func (a pricingAPI) createQuote(w http.ResponseWriter, r *http.Request) {
	var request quoteRequest
	if err := decodeBody(w, r, &request, 2<<20); err != nil {
		http.Error(w, "invalid quote body", http.StatusBadRequest)
		return
	}
	if request.CustomerID == "" || request.BranchID == "" || request.Cart == nil {
		http.Error(w, "cart, customer_id, and branch_id are required", http.StatusBadRequest)
		return
	}
	// Read the active pointer once. This quote and its persisted version never mix rule sets.
	active := a.registry.Active()
	if active == nil {
		http.Error(w, "no active rule set", http.StatusServiceUnavailable)
		return
	}
	if request.VisitCount < 0 {
		http.Error(w, "visit_count cannot be negative", http.StatusBadRequest)
		return
	}
	onceRules := active.Compiled.OncePer30DaysIDs
	claimed, err := a.repository.ActiveClaims(r.Context(), request.CustomerID, onceRules)
	if err != nil {
		http.Error(w, "could not check active claims", http.StatusInternalServerError)
		return
	}
	sort.Strings(claimed)
	claimedSet := stringSet(claimed)
	units, err := ExpandCart(request.Cart)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result := PriceCart(active.Compiled, units, PriceContext{Version: active.Version, VisitCount: request.VisitCount, ClaimedRuleIDs: claimedSet})
	quote := QuoteRecord{Cart: request.Cart, CustomerID: request.CustomerID, BranchID: request.BranchID, Version: active.Version, Total: result.Total, Trace: result.Trace, LineAllocations: result.LineAllocations, Context: QuoteContext{VisitCount: request.VisitCount, ClaimedRuleIDs: claimed}}
	if err := a.repository.SaveQuote(r.Context(), &quote); err != nil {
		http.Error(w, "could not save quote", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, quote)
}

func (a pricingAPI) getQuote(w http.ResponseWriter, r *http.Request) {
	quote, err := a.repository.GetQuote(r.Context(), r.PathValue("id"))
	if err != nil {
		writePricingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, quote)
}

func (a pricingAPI) replayQuote(w http.ResponseWriter, r *http.Request) {
	quote, err := a.repository.GetQuote(r.Context(), r.PathValue("id"))
	if err != nil {
		writePricingError(w, err)
		return
	}
	set, ok := a.registry.Get(quote.Version)
	if !ok {
		loaded, loadErr := a.repository.RulesByVersion(r.Context(), quote.Version)
		err = loadErr
		if err != nil {
			writePricingError(w, err)
			return
		}
		set = &loaded
		a.registry.Cache(loaded)
	}
	units, err := ExpandCart(quote.Cart)
	if err != nil {
		http.Error(w, "stored cart is invalid", http.StatusInternalServerError)
		return
	}
	result := PriceCart(set.Compiled, units, PriceContext{Version: set.Version, VisitCount: quote.Context.VisitCount, ClaimedRuleIDs: stringSet(quote.Context.ClaimedRuleIDs)})
	response := replayResponse{QuoteID: quote.ID, Version: set.Version, Total: result.Total, Trace: result.Trace, LineAllocations: result.LineAllocations, MatchesStored: result.Total == quote.Total && reflect.DeepEqual(result.Trace, quote.Trace) && reflect.DeepEqual(result.LineAllocations, quote.LineAllocations)}
	writeJSON(w, http.StatusOK, response)
}

func (a pricingAPI) redeemQuote(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Confirm bool `json:"confirm"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid redeem body", http.StatusBadRequest)
		return
	}
	if len(bytes.TrimSpace(body)) != 0 {
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			http.Error(w, "invalid redeem body", http.StatusBadRequest)
			return
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			http.Error(w, "invalid redeem body", http.StatusBadRequest)
			return
		}
	}
	quote, err := a.repository.GetQuote(r.Context(), r.PathValue("id"))
	if err != nil {
		writePricingError(w, err)
		return
	}
	set, err := a.rulesForVersion(r.Context(), quote.Version)
	if err != nil {
		writePricingError(w, err)
		return
	}
	ruleIDs := onceRulesInQuote(quote, set.Compiled)
	claims, blocked, err := a.repository.ReserveClaims(r.Context(), quote.CustomerID, quote.ID, ruleIDs)
	if err != nil {
		http.Error(w, "could not reserve promotion", http.StatusInternalServerError)
		return
	}
	for _, rejected := range quote.Trace.Rejected {
		if rejected.Reason == "limit_reached" && containsID(onceRuleIDs(set.Compiled), rejected.Rule) {
			blocked = append(blocked, rejected.Rule)
		}
	}
	blocked = uniqueSorted(blocked)
	if len(blocked) != 0 {
		quote.Context.ClaimedRuleIDs = uniqueSorted(append(quote.Context.ClaimedRuleIDs, blocked...))
		if err := a.repriceQuote(r.Context(), &quote, set); err != nil {
			http.Error(w, "could not reprice quote", http.StatusInternalServerError)
			return
		}
		if err := a.repository.UpdateQuote(r.Context(), quote); err != nil {
			http.Error(w, "could not save repriced quote", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusConflict, redeemResponse{Quote: quote, Claims: claims, Status: "limit_reached", BlockedRuleIDs: blocked})
		return
	}
	wasCreated := false
	for _, claim := range claims {
		if claim.Created {
			wasCreated = true
		}
	}
	if request.Confirm {
		claims, err = a.repository.ConfirmClaims(r.Context(), quote.CustomerID, quote.ID, ruleIDs)
		if err != nil {
			http.Error(w, "could not confirm promotion", http.StatusInternalServerError)
			return
		}
		for i := range claims {
			claims[i].Created = wasCreated
		}
	}
	status, code := "no_claims", http.StatusOK
	created := false
	for _, claim := range claims {
		if claim.Created {
			created = true
		}
	}
	if request.Confirm && len(claims) != 0 {
		status = "redeemed"
	} else if len(claims) != 0 {
		status = "reserved"
	}
	if created {
		code = http.StatusCreated
	}
	writeJSON(w, code, redeemResponse{Quote: quote, Claims: claims, Status: status})
}

func (a pricingAPI) releaseQuote(w http.ResponseWriter, r *http.Request) {
	quoteID := r.PathValue("id")
	if _, err := a.repository.GetQuote(r.Context(), quoteID); err != nil {
		writePricingError(w, err)
		return
	}
	claims, err := a.repository.ReleaseClaims(r.Context(), quoteID)
	if err != nil {
		http.Error(w, "could not release promotion claims", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"quote_id": quoteID, "claims": claims, "released_count": len(claims)})
}

func (a pricingAPI) rulesForVersion(ctx context.Context, version int64) (*VersionedRules, error) {
	if set, ok := a.registry.Get(version); ok {
		return set, nil
	}
	set, err := a.repository.RulesByVersion(ctx, version)
	if err != nil {
		return nil, err
	}
	a.registry.Cache(set)
	return &set, nil
}

func (a pricingAPI) repriceQuote(ctx context.Context, quote *QuoteRecord, set *VersionedRules) error {
	units, err := ExpandCart(quote.Cart)
	if err != nil {
		return err
	}
	result := PriceCart(set.Compiled, units, PriceContext{Version: set.Version, VisitCount: quote.Context.VisitCount, ClaimedRuleIDs: stringSet(quote.Context.ClaimedRuleIDs)})
	quote.Total, quote.Trace, quote.LineAllocations = result.Total, result.Trace, result.LineAllocations
	return nil
}

func onceRulesInQuote(quote QuoteRecord, rules *CompiledRules) []string {
	applied := make(map[string]bool, len(quote.Trace.Applied))
	for _, promotion := range quote.Trace.Applied {
		applied[promotion.Rule] = true
	}
	ids := make([]string, 0)
	for _, rule := range rules.Rules {
		if rule.Type == RuleOncePer30Days && applied[rule.ID] {
			ids = append(ids, rule.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

func onceRuleIDs(rules *CompiledRules) []string {
	ids := make([]string, 0)
	for _, rule := range rules.Rules {
		if rule.Type == RuleOncePer30Days {
			ids = append(ids, rule.ID)
		}
	}
	return ids
}

func stringSet(ids []string) map[string]bool {
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

type redeemResponse struct {
	Quote          QuoteRecord   `json:"quote"`
	Claims         []ClaimRecord `json:"claims"`
	Status         string        `json:"status"`
	BlockedRuleIDs []string      `json:"blocked_rule_ids,omitempty"`
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("request must contain one JSON value")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writePricingError(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	http.Error(w, "pricing request failed", http.StatusInternalServerError)
}
