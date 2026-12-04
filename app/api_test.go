package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type memoryPricingRepository struct {
	mu          sync.Mutex
	nextVersion int64
	nextQuote   int
	active      int64
	rules       map[int64][]byte
	quotes      map[string]QuoteRecord
}

func newMemoryPricingRepository(firstVersion int64) *memoryPricingRepository {
	return &memoryPricingRepository{nextVersion: firstVersion, rules: map[int64][]byte{}, quotes: map[string]QuoteRecord{}}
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
		return VersionedRules{}, context.DeadlineExceeded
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
		return QuoteRecord{}, context.DeadlineExceeded
	}
	return quote, nil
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
