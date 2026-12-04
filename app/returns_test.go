package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

type memoryReturnStore struct {
	allocations []LineAllocation
	returned    map[string]ReturnedLine
}

func (s *memoryReturnStore) LoadAllocations(context.Context, string) ([]LineAllocation, error) {
	return s.allocations, nil
}
func (s *memoryReturnStore) RecordReturns(_ context.Context, _ string, requested []ReturnedLine) ([]ReturnedLine, error) {
	if s.returned == nil {
		s.returned = map[string]ReturnedLine{}
	}
	for _, line := range requested {
		if _, exists := s.returned[line.LineID]; !exists {
			s.returned[line.LineID] = line
		}
	}
	return s.ListReturns(context.Background(), "")
}
func (s *memoryReturnStore) ListReturns(context.Context, string) ([]ReturnedLine, error) {
	result := make([]ReturnedLine, 0, len(s.returned))
	for _, line := range s.returned {
		result = append(result, line)
	}
	return result, nil
}

func TestQuoteReturnGetAndPostHandlers(t *testing.T) {
	store := &memoryReturnStore{allocations: []LineAllocation{{LineID: "last", Gross: 1000, OrderDiscount: 334, Discount: 334, Paid: 666}}}
	handler := quoteReturnHandler{store: store}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /quotes/{id}/return", handler.get)
	mux.HandleFunc("POST /quotes/{id}/return", handler.post)

	post := httptest.NewRequest(http.MethodPost, "/quotes/quote-1/return", strings.NewReader(`{"line_ids":["last"]}`))
	postResponse := httptest.NewRecorder()
	mux.ServeHTTP(postResponse, post)
	if postResponse.Code != http.StatusOK {
		t.Fatalf("POST status=%d: %s", postResponse.Code, postResponse.Body.String())
	}
	var posted ReturnSummary
	if err := json.Unmarshal(postResponse.Body.Bytes(), &posted); err != nil {
		t.Fatal(err)
	}
	if posted.TotalRefund != 666 {
		t.Fatalf("POST refund=%d want 666", posted.TotalRefund)
	}

	// Retrying the same request is idempotent and does not create another refund.
	retry := httptest.NewRecorder()
	mux.ServeHTTP(retry, httptest.NewRequest(http.MethodPost, "/quotes/quote-1/return", strings.NewReader(`{"line_ids":["last"]}`)))
	var retried ReturnSummary
	if err := json.Unmarshal(retry.Body.Bytes(), &retried); err != nil {
		t.Fatal(err)
	}
	if retry.Code != http.StatusOK || retried.TotalRefund != 666 {
		t.Fatalf("retry response=%d %+v", retry.Code, retried)
	}

	get := httptest.NewRecorder()
	mux.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/quotes/quote-1/return", nil))
	var fetched ReturnSummary
	if err := json.Unmarshal(get.Body.Bytes(), &fetched); err != nil {
		t.Fatal(err)
	}
	if get.Code != http.StatusOK || fetched.TotalRefund != 666 || !reflect.DeepEqual(fetched.Returned, posted.Returned) {
		t.Fatalf("GET response=%d %+v", get.Code, fetched)
	}
}
