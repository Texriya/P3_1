package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type memoryPricingRepository struct {
	mu          sync.Mutex
	nextVersion int64
	nextQuote   int
	active      int64
	rules       map[int64][]byte
	quotes      map[string]QuoteRecord
	claims      map[string]ClaimRecord
}

func newMemoryPricingRepository(firstVersion int64) *memoryPricingRepository {
	return &memoryPricingRepository{nextVersion: firstVersion, rules: map[int64][]byte{}, quotes: map[string]QuoteRecord{}, claims: map[string]ClaimRecord{}}
}
func (m *memoryPricingRepository) PublishRules(_ context.Context, raw []byte) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	version := m.nextVersion
	m.nextVersion++
	m.rules[version] = append([]byte(nil), raw...)
	m.active = version
	return version, nil
}
func (m *memoryPricingRepository) ActiveRules(context.Context) (VersionedRules, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versioned(m.active)
}
func (m *memoryPricingRepository) RulesByVersion(_ context.Context, version int64) (VersionedRules, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versioned(version)
}
func (m *memoryPricingRepository) versioned(version int64) (VersionedRules, error) {
	raw, ok := m.rules[version]
	if !ok {
		return VersionedRules{}, pgx.ErrNoRows
	}
	return compileVersionedRules(VersionedRules{Version: version, Rules: append([]byte(nil), raw...)})
}
func (m *memoryPricingRepository) SaveQuote(_ context.Context, quote *QuoteRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextQuote++
	quote.ID = "quote-" + strconv.FormatInt(int64(m.nextQuote), 10)
	quote.CreatedAt = time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	m.quotes[quote.ID] = *quote
	return nil
}
func (m *memoryPricingRepository) GetQuote(_ context.Context, id string) (QuoteRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	quote, ok := m.quotes[id]
	if !ok {
		return QuoteRecord{}, pgx.ErrNoRows
	}
	return quote, nil
}
func (m *memoryPricingRepository) QuotesSince(_ context.Context, since, afterCreatedAt time.Time, afterID string, limit int) ([]QuoteRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	quotes := make([]QuoteRecord, 0)
	for _, quote := range m.quotes {
		if quote.CreatedAt.Before(since) {
			continue
		}
		if !afterCreatedAt.IsZero() && (quote.CreatedAt.Before(afterCreatedAt) || quote.CreatedAt.Equal(afterCreatedAt) && afterID != "" && quote.ID <= afterID) {
			continue
		}
		quotes = append(quotes, quote)
	}
	sort.Slice(quotes, func(i, j int) bool {
		if quotes[i].CreatedAt.Equal(quotes[j].CreatedAt) {
			return quotes[i].ID < quotes[j].ID
		}
		return quotes[i].CreatedAt.Before(quotes[j].CreatedAt)
	})
	if len(quotes) > limit {
		quotes = quotes[:limit]
	}
	return quotes, nil
}
func (m *memoryPricingRepository) UpdateQuote(_ context.Context, quote QuoteRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.quotes[quote.ID]
	if !ok {
		return pgx.ErrNoRows
	}
	current.Total, current.Trace, current.LineAllocations, current.Context = quote.Total, quote.Trace, quote.LineAllocations, quote.Context
	m.quotes[quote.ID] = current
	return nil
}
func claimMapKey(customerID, ruleID string) string { return customerID + "\x00" + ruleID }
func (m *memoryPricingRepository) ActiveClaims(_ context.Context, customerID string, ruleIDs []string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	result := make([]string, 0)
	for _, ruleID := range ruleIDs {
		claim, ok := m.claims[claimMapKey(customerID, ruleID)]
		if !ok || claim.Status == "released" {
			continue
		}
		if claim.ExpiresAt.After(now) {
			result = append(result, ruleID)
		}
	}
	sort.Strings(result)
	return result, nil
}
func (m *memoryPricingRepository) ReserveClaims(_ context.Context, customerID, quoteID string, ruleIDs []string) ([]ClaimRecord, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	claims := make([]ClaimRecord, 0)
	blocked := make([]string, 0)
	for _, ruleID := range uniqueSorted(ruleIDs) {
		key := claimMapKey(customerID, ruleID)
		claim, ok := m.claims[key]
		if ok && claim.Status != "released" && !claim.ExpiresAt.After(now) {
			claim.Status = "released"
			m.claims[key] = claim
			ok = false
		}
		if ok && claim.Status != "released" {
			if claim.QuoteID == quoteID {
				claim.Created = false
				claims = append(claims, claim)
			} else {
				blocked = append(blocked, ruleID)
			}
			continue
		}
		claim = ClaimRecord{RuleID: ruleID, QuoteID: quoteID, Status: "reserved", ExpiresAt: now.Add(15 * time.Minute), Created: true}
		m.claims[key] = claim
		claims = append(claims, claim)
	}
	return claims, blocked, nil
}
func (m *memoryPricingRepository) ConfirmClaims(_ context.Context, customerID, quoteID string, ruleIDs []string) ([]ClaimRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]ClaimRecord, 0)
	for _, ruleID := range uniqueSorted(ruleIDs) {
		key := claimMapKey(customerID, ruleID)
		claim, ok := m.claims[key]
		if ok && claim.QuoteID == quoteID && claim.Status != "released" {
			claim.Status = "redeemed"
			claim.ExpiresAt = time.Now().Add(30 * 24 * time.Hour)
			claim.Created = false
			m.claims[key] = claim
			result = append(result, claim)
		}
	}
	return result, nil
}
func (m *memoryPricingRepository) ReleaseClaims(_ context.Context, quoteID string) ([]ClaimRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]ClaimRecord, 0)
	for key, claim := range m.claims {
		if claim.QuoteID == quoteID && claim.Status != "released" {
			claim.Status = "released"
			claim.Created = false
			m.claims[key] = claim
			result = append(result, claim)
		}
	}
	return result, nil
}
func (m *memoryPricingRepository) SweepExpiredClaims(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var count int64
	for key, claim := range m.claims {
		if claim.Status == "reserved" || claim.Status == "redeemed" {
			if !claim.ExpiresAt.After(now) {
				claim.Status = "released"
				m.claims[key] = claim
				count++
			}
		}
	}
	return count, nil
}

func TestQuoteReplayKeepsStoredRuleVersion(t *testing.T) {
	repository := newMemoryPricingRepository(12)
	registry := NewRuleRegistry()
	api := pricingAPI{repository: repository, registry: registry}
	mux := http.NewServeMux()
	api.register(mux)

	publish := func(body string) int64 {
		t.Helper()
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/rulesets", strings.NewReader(body)))
		if response.Code != http.StatusCreated {
			t.Fatalf("publish status=%d: %s", response.Code, response.Body.String())
		}
		var result struct {
			Version int64 `json:"version"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Version
	}
	if got := publish(`[{"id":"discount","type":"fixed","params":{"item_ids":["x"],"amount":100}}]`); got != 12 {
		t.Fatalf("first version=%d want 12", got)
	}
	quoteResponse := httptest.NewRecorder()
	quoteBody := `{"cart":[{"id":"x-line","item_id":"x","quantity":1,"unit_price":1000}],"customer_id":"customer-1","branch_id":"branch-1"}`
	mux.ServeHTTP(quoteResponse, httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(quoteBody)))
	if quoteResponse.Code != http.StatusCreated {
		t.Fatalf("quote status=%d: %s", quoteResponse.Code, quoteResponse.Body.String())
	}
	var saved QuoteRecord
	if err := json.Unmarshal(quoteResponse.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Version != 12 || saved.Total != 900 {
		t.Fatalf("saved quote=%+v", saved)
	}
	if got := publish(`[{"id":"discount","type":"fixed","params":{"item_ids":["x"],"amount":300}}]`); got != 13 {
		t.Fatalf("second version=%d want 13", got)
	}

	// Simulate a replica that knows only active v13; replay must fetch immutable v12.
	coldRegistry := NewRuleRegistry()
	activeV13, err := repository.ActiveRules(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	coldRegistry.Activate(activeV13)
	coldMux := http.NewServeMux()
	(pricingAPI{repository: repository, registry: coldRegistry}).register(coldMux)
	responseReplay := httptest.NewRecorder()
	coldMux.ServeHTTP(responseReplay, httptest.NewRequest(http.MethodGet, "/quotes/quote-1/replay", nil))
	if responseReplay.Code != http.StatusOK {
		t.Fatalf("replay status=%d: %s", responseReplay.Code, responseReplay.Body.String())
	}
	var replay replayResponse
	if err := json.Unmarshal(responseReplay.Body.Bytes(), &replay); err != nil {
		t.Fatal(err)
	}
	if replay.Version != 12 || replay.Total != 900 || !replay.MatchesStored || !reflect.DeepEqual(replay.Trace, saved.Trace) {
		t.Fatalf("replay did not preserve v12 quote: %+v", replay)
	}
	activeResponse := httptest.NewRecorder()
	mux.ServeHTTP(activeResponse, httptest.NewRequest(http.MethodGet, "/rulesets/active", nil))
	var active struct {
		Version int64 `json:"version"`
	}
	if err := json.Unmarshal(activeResponse.Body.Bytes(), &active); err != nil {
		t.Fatal(err)
	}
	if activeResponse.Code != http.StatusOK || active.Version != 13 {
		t.Fatalf("active endpoint returned %d, version %d", activeResponse.Code, active.Version)
	}
}

func TestSimulateRepricesOnlyRecentQuotesWithoutPublishing(t *testing.T) {
	repository := newMemoryPricingRepository(1)
	registry := NewRuleRegistry()
	mux := http.NewServeMux()
	api := pricingAPI{repository: repository, registry: registry}
	api.register(mux)

	publish := httptest.NewRecorder()
	mux.ServeHTTP(publish, httptest.NewRequest(http.MethodPost, "/rulesets", strings.NewReader(`[{"id":"base","type":"fixed","params":{"item_ids":["x"],"amount":100}}]`)))
	if publish.Code != http.StatusCreated {
		t.Fatalf("publish status=%d: %s", publish.Code, publish.Body.String())
	}
	quoteBody := `{"cart":[{"id":"x-line","item_id":"x","quantity":1,"unit_price":1000}],"customer_id":"customer-1","branch_id":"branch-1"}`
	for i := 0; i < 2; i++ {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(quoteBody)))
		if response.Code != http.StatusCreated {
			t.Fatalf("quote status=%d: %s", response.Code, response.Body.String())
		}
	}
	repository.mu.Lock()
	old := repository.quotes["quote-1"]
	old.CreatedAt = time.Now().UTC().Add(-8 * 24 * time.Hour)
	repository.quotes[old.ID] = old
	recent := repository.quotes["quote-2"]
	recent.CreatedAt = time.Now().UTC().Add(-time.Hour)
	repository.quotes[recent.ID] = recent
	repository.mu.Unlock()

	simulation := httptest.NewRecorder()
	draftRules := `[{"id":"draft","type":"fixed","params":{"item_ids":["x"],"amount":300}}]`
	mux.ServeHTTP(simulation, httptest.NewRequest(http.MethodPost, "/simulate", strings.NewReader(draftRules)))
	if simulation.Code != http.StatusOK {
		t.Fatalf("simulate status=%d: %s", simulation.Code, simulation.Body.String())
	}
	var result simulationResponse
	if err := json.Unmarshal(simulation.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.QuoteCount != 1 || result.OriginalTotal != 900 || result.SimulatedTotal != 700 || result.TotalDelta != -200 {
		t.Fatalf("unexpected simulation totals: %+v", result)
	}
	if repository.active != 1 || len(repository.rules) != 1 {
		t.Fatalf("simulation changed published rules: active=%d versions=%d", repository.active, len(repository.rules))
	}
}
