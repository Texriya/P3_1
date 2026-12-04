package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const claimRuleBody = `[{"id":"monthly","type":"once_per_30_days","params":{"discount":100}}]`
const claimQuoteBody = `{"cart":[{"id":"line","item_id":"x","quantity":1,"unit_price":1000}],"customer_id":"customer-one","branch_id":"branch-one"}`

func claimTestAPI(t *testing.T) (*http.ServeMux, *memoryPricingRepository) {
	t.Helper()
	repository := newMemoryPricingRepository(1)
	registry := NewRuleRegistry()
	mux := http.NewServeMux()
	(pricingAPI{repository: repository, registry: registry}).register(mux)
	published := httptest.NewRecorder()
	mux.ServeHTTP(published, httptest.NewRequest(http.MethodPost, "/rulesets", strings.NewReader(claimRuleBody)))
	if published.Code != http.StatusCreated {
		t.Fatalf("publish status %d: %s", published.Code, published.Body.String())
	}
	return mux, repository
}

func createClaimTestQuote(t *testing.T, mux *http.ServeMux) QuoteRecord {
	t.Helper()
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/quotes", strings.NewReader(claimQuoteBody)))
	if response.Code != http.StatusCreated {
		t.Fatalf("quote status %d: %s", response.Code, response.Body.String())
	}
	var quote QuoteRecord
	if err := json.Unmarshal(response.Body.Bytes(), &quote); err != nil {
		t.Fatal(err)
	}
	return quote
}

func redeemTestQuote(mux *http.ServeMux, quoteID string, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/quotes/"+quoteID+"/redeem", strings.NewReader(body))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response
}

func TestTwoHundredConcurrentRedeemsHaveOneWinner(t *testing.T) {
	mux, repository := claimTestAPI(t)
	quotes := make([]QuoteRecord, 200)
	for i := range quotes {
		quotes[i] = createClaimTestQuote(t, mux)
	}
	results := make([]int, len(quotes))
	responses := make([]redeemResponse, len(quotes))
	var wait sync.WaitGroup
	for i, quote := range quotes {
		wait.Add(1)
		go func(i int, quote QuoteRecord) {
			defer wait.Done()
			response := redeemTestQuote(mux, quote.ID, "")
			results[i] = response.Code
			if err := json.Unmarshal(response.Body.Bytes(), &responses[i]); err != nil {
				t.Errorf("response %d decode: %v", i, err)
			}
		}(i, quote)
	}
	wait.Wait()
	winners, conflicts := 0, 0
	for i, code := range results {
		switch code {
		case http.StatusCreated:
			winners++
		case http.StatusConflict:
			conflicts++
			if responses[i].Quote.Total != 1000 || rejection(PriceResult{Trace: responses[i].Quote.Trace}, "monthly") != "limit_reached" {
				t.Errorf("loser %d was not repriced with limit_reached: %+v", i, responses[i])
			}
		default:
			t.Errorf("unexpected response code %d", code)
		}
	}
	if winners != 1 || conflicts != 199 {
		t.Fatalf("got %d winners and %d conflicts", winners, conflicts)
	}
	active, err := repository.ActiveClaims(context.Background(), "customer-one", []string{"monthly"})
	if err != nil || len(active) != 1 {
		t.Fatalf("active claims=%v err=%v", active, err)
	}
}

func TestRedeemRetryReadOnlyQuoteReleaseAndExpiry(t *testing.T) {
	mux, repository := claimTestAPI(t)
	quote := createClaimTestQuote(t, mux)
	first := redeemTestQuote(mux, quote.ID, "")
	if first.Code != http.StatusCreated {
		t.Fatalf("first redeem=%d %s", first.Code, first.Body.String())
	}
	var firstResult redeemResponse
	if err := json.Unmarshal(first.Body.Bytes(), &firstResult); err != nil {
		t.Fatal(err)
	}
	retry := redeemTestQuote(mux, quote.ID, "")
	if retry.Code != http.StatusOK {
		t.Fatalf("retry status=%d: %s", retry.Code, retry.Body.String())
	}
	var retryResult redeemResponse
	if err := json.Unmarshal(retry.Body.Bytes(), &retryResult); err != nil {
		t.Fatal(err)
	}
	if len(retryResult.Claims) != 1 || retryResult.Claims[0].QuoteID != quote.ID || retryResult.Claims[0].Status != "reserved" {
		t.Fatalf("retry created another claim: %+v", retryResult.Claims)
	}

	// Quoting after a reservation checks the claim but adds no state.
	second := createClaimTestQuote(t, mux)
	if second.Total != 1000 || rejection(PriceResult{Trace: second.Trace}, "monthly") != "limit_reached" {
		t.Fatalf("active claim was not observed: %+v", second)
	}
	if active, _ := repository.ActiveClaims(context.Background(), "customer-one", []string{"monthly"}); len(active) != 1 {
		t.Fatalf("quote modified claim state: %v", active)
	}

	release := httptest.NewRecorder()
	mux.ServeHTTP(release, httptest.NewRequest(http.MethodPost, "/quotes/"+quote.ID+"/release", nil))
	if release.Code != http.StatusOK {
		t.Fatalf("release status=%d: %s", release.Code, release.Body.String())
	}
	third := createClaimTestQuote(t, mux)
	if response := redeemTestQuote(mux, third.ID, `{"confirm":true}`); response.Code != http.StatusCreated {
		t.Fatalf("reclaim status=%d: %s", response.Code, response.Body.String())
	}
	key := claimMapKey("customer-one", "monthly")
	repository.mu.Lock()
	claim := repository.claims[key]
	claim.ExpiresAt = time.Now().Add(-time.Second)
	repository.claims[key] = claim
	repository.mu.Unlock()
	count, err := repository.SweepExpiredClaims(context.Background())
	if err != nil || count != 1 {
		t.Fatalf("sweeper released %d claims, err=%v", count, err)
	}
	fourth := createClaimTestQuote(t, mux)
	if response := redeemTestQuote(mux, fourth.ID, ""); response.Code != http.StatusCreated {
		t.Fatalf("reclaim after expiry status=%d: %s", response.Code, response.Body.String())
	}
}

func TestConfirmMarksClaimRedeemedForThirtyDays(t *testing.T) {
	mux, _ := claimTestAPI(t)
	quote := createClaimTestQuote(t, mux)
	response := redeemTestQuote(mux, quote.ID, `{"confirm":true}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("confirm status=%d: %s", response.Code, response.Body.String())
	}
	var result redeemResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "redeemed" || len(result.Claims) != 1 || result.Claims[0].Status != "redeemed" {
		t.Fatalf("unexpected confirmed result: %+v", result)
	}
	if result.Claims[0].ExpiresAt.IsZero() {
		t.Fatal("claim expiration was not set")
	}
	if result.Quote.Trace.Version != 1 {
		t.Fatalf("quote version changed during redeem: %d", result.Quote.Trace.Version)
	}
}
