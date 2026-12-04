package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"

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
}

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
	units, err := ExpandCart(request.Cart)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result := PriceCart(active.Compiled, units, PriceContext{Version: active.Version, VisitCount: request.VisitCount})
	quote := QuoteRecord{Cart: request.Cart, CustomerID: request.CustomerID, BranchID: request.BranchID, Version: active.Version, Total: result.Total, Trace: result.Trace, LineAllocations: result.LineAllocations, Context: QuoteContext{VisitCount: request.VisitCount}}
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
	result := PriceCart(set.Compiled, units, PriceContext{Version: set.Version, VisitCount: quote.Context.VisitCount})
	response := replayResponse{QuoteID: quote.ID, Version: set.Version, Total: result.Total, Trace: result.Trace, LineAllocations: result.LineAllocations, MatchesStored: result.Total == quote.Total && reflect.DeepEqual(result.Trace, quote.Trace) && reflect.DeepEqual(result.LineAllocations, quote.LineAllocations)}
	writeJSON(w, http.StatusOK, response)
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
