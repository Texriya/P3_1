package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type activeRulesResponse struct {
	Version int64           `json:"version"`
	Rules   json.RawMessage `json:"rules"`
}

type quoteRequest struct {
	Cart       []cartLine `json:"cart"`
	CustomerID string     `json:"customer_id"`
	BranchID   string     `json:"branch_id"`
	VisitCount int        `json:"visit_count"`
}

func prepare(c harnessConfig) error {
	for _, url := range []string{c.mockURL + "/branches/branch-01", c.mockURL + "/tills/branch-01", c.mockURL + "/customers/harness-preflight"} {
		var response map[string]any
		if err := c.getJSON(url, &response); err != nil {
			return fmt.Errorf("mock service check %s: %w", url, err)
		}
	}
	if err := generateArtifacts(c.stateDir); err != nil {
		return err
	}
	goldenRaw, err := os.ReadFile(c.goldenPath)
	if err != nil {
		return fmt.Errorf("read golden pack: %w", err)
	}
	var pack []goldenCase
	if err := json.Unmarshal(goldenRaw, &pack); err != nil {
		return err
	}
	wrong := 0
	for _, tc := range pack {
		if tc.GreedyWrong {
			wrong++
		}
	}
	if len(pack) != 40 || wrong != 8 {
		return fmt.Errorf("golden pack has %d cases and %d greedy-wrong cases; want 40 and 8", len(pack), wrong)
	}
	state := manifest{}
	for i, tc := range pack {
		version, err := c.publish(tc.Rules)
		if err != nil {
			return fmt.Errorf("golden %s publish: %w", tc.Name, err)
		}
		if err := waitForActiveVersion(c, version); err != nil {
			return fmt.Errorf("golden %s activation: %w", tc.Name, err)
		}
		quote, err := createQuoteAtVersion(c, quoteRequest{Cart: tc.Cart, CustomerID: fmt.Sprintf("golden-%02d", i), BranchID: "branch-01", VisitCount: 3}, version)
		if err != nil {
			return fmt.Errorf("golden %s quote: %w", tc.Name, err)
		}
		if quote.Total != tc.ExpectedTotal {
			trace, _ := json.Marshal(quote.Trace)
			return fmt.Errorf("golden %s total %d, want %d (quote version %d, trace %s)", tc.Name, quote.Total, tc.ExpectedTotal, quote.Version, trace)
		}
		state.Golden = append(state.Golden, quoteRef{ID: quote.ID, Version: quote.Version})
	}
	rules, err := generateRuleSet(20261204, 500)
	if err != nil {
		return err
	}
	rulesRaw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	version, err := c.publish(rulesRaw)
	if err != nil {
		return err
	}
	if err := waitForActiveVersion(c, version); err != nil {
		return err
	}
	state.InitialVersion, state.InitialRules = version, rulesRaw
	oldCart := generatedCart(20261205, 30)
	for i := 0; i < 200; i++ {
		quote, err := createQuoteAtVersion(c, quoteRequest{Cart: oldCart, CustomerID: fmt.Sprintf("m7-old-%03d", i), BranchID: "branch-01", VisitCount: 3}, version)
		if err != nil {
			return fmt.Errorf("old quote %d: %w", i, err)
		}
		state.Old = append(state.Old, quoteRef{ID: quote.ID, Version: quote.Version})
	}
	if err := writeState(c, state); err != nil {
		return err
	}
	fmt.Printf("PASS mock external services (branch, till, customer)\nPASS golden pack (%d carts; %d greedy-wrong)\nPASS generated 500-rule set and 200 replay quotes (version %d)\n", len(pack), wrong, version)
	return nil
}

func createQuote(c harnessConfig, request quoteRequest) (quoteResponse, error) {
	var quote quoteResponse
	if err := c.postJSON(c.baseURL+"/quotes", request, &quote); err != nil {
		return quote, err
	}
	return quote, nil
}

func createQuoteAtVersion(c harnessConfig, request quoteRequest, version int64) (quoteResponse, error) {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		quote, err := createQuote(c, request)
		if err != nil {
			return quote, err
		}
		if quote.Version == version {
			return quote, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return quoteResponse{}, fmt.Errorf("replicas did not price quote with version %d", version)
}

func saveJSONFile(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}
