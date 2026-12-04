package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

type redeemHTTPResponse struct {
	Quote  quoteResponse `json:"quote"`
	Status string        `json:"status"`
}

func verify(c harnessConfig) error {
	state, err := readState(c)
	if err != nil {
		return err
	}
	if state.PublishedVersion != state.InitialVersion+1 {
		return fmt.Errorf("load did not publish exactly one successor version")
	}
	failures := make([]string, 0)
	check := func(name string, err error) {
		if err != nil {
			fmt.Printf("FAIL %s: %v\n", name, err)
			failures = append(failures, name)
		} else {
			fmt.Printf("PASS %s\n", name)
		}
	}
	check("mid-load publish version and no response mixed its trace", checkLoadVersions(state))

	first, err := createQuote(c, quoteRequest{Cart: generatedCart(20261230, 30), CustomerID: "m7-determinism", BranchID: "branch-01", VisitCount: 3})
	if err != nil {
		return err
	}
	firstTrace, _ := json.Marshal(first.Trace)
	stable := true
	determinismRefs := make([]quoteRef, 0, 1000)
	determinismRefs = append(determinismRefs, quoteRef{ID: first.ID, Version: first.Version})
	for i := 1; i < 1000; i++ {
		quote, err := createQuote(c, quoteRequest{Cart: generatedCart(20261230, 30), CustomerID: "m7-determinism", BranchID: "branch-01", VisitCount: 3})
		if err != nil {
			return fmt.Errorf("determinism quote %d: %w", i, err)
		}
		trace, _ := json.Marshal(quote.Trace)
		if quote.Total != first.Total || string(trace) != string(firstTrace) {
			stable = false
		}
		determinismRefs = append(determinismRefs, quoteRef{ID: quote.ID, Version: quote.Version})
	}
	state.Determinism = determinismRefs
	check("same cart has identical total and trace across 1,000 quotes", boolError(stable))

	oldOK := checkReplayBatch(c, state.Old)
	check("200 old quotes replay under their stored version", oldOK)

	redemptionRefs, winnerID, err := runRedemptionInvariant(c)
	if err != nil {
		return err
	}
	state.Redemption = redemptionRefs
	state.WinnerID = winnerID
	check("200 concurrent redeems produce one claim, 199 repriced losers, and idempotent retry", nil)
	if err := writeState(c, state); err != nil {
		return err
	}

	all := make([]quoteRef, 0, len(state.Golden)+len(state.Old)+len(state.Load)+len(state.Determinism)+len(state.Redemption))
	all = append(all, state.Golden...)
	all = append(all, state.Old...)
	all = append(all, state.Load...)
	all = append(all, state.Determinism...)
	all = append(all, state.Redemption...)
	versionErr := checkQuoteBatch(c, all, false)
	check("every successful quote has a persisted version matching its trace", versionErr)
	allocationErr := checkQuoteBatch(c, all, true)
	check("line allocations sum exactly to each quote discount", allocationErr)
	if len(failures) > 0 {
		return fmt.Errorf("%d invariants failed: %s", len(failures), strings.Join(failures, ", "))
	}
	return nil
}

func checkLoadVersions(state manifest) error {
	if len(state.Load) == 0 {
		return fmt.Errorf("load produced no quote responses")
	}
	for _, ref := range state.Load {
		if ref.Version != state.InitialVersion && ref.Version != state.PublishedVersion {
			return fmt.Errorf("load quote %s used unexpected version %d", ref.ID, ref.Version)
		}
	}
	return nil
}

func checkReplayBatch(c harnessConfig, refs []quoteRef) error {
	if len(refs) != 200 {
		return fmt.Errorf("got %d replay candidates, want 200", len(refs))
	}
	jobs := make(chan quoteRef)
	errs := make(chan error, len(refs))
	var wait sync.WaitGroup
	workers := 32
	if workers > len(refs) {
		workers = len(refs)
	}
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for ref := range jobs {
				var result replayResponse
				if err := c.getJSON(c.baseURL+"/quotes/"+ref.ID+"/replay", &result); err != nil {
					errs <- err
					continue
				}
				if result.Version != ref.Version || !result.MatchesStored {
					errs <- fmt.Errorf("quote %s replay mismatch (stored version %d, replay %d)", ref.ID, ref.Version, result.Version)
				}
			}
		}()
	}
	for _, ref := range refs {
		jobs <- ref
	}
	close(jobs)
	wait.Wait()
	close(errs)
	for err := range errs {
		return err
	}
	return nil
}

func runRedemptionInvariant(c harnessConfig) ([]quoteRef, string, error) {
	rules := json.RawMessage(`[{"id":"m7-redemption-limit","type":"once_per_30_days","priority":10,"params":{"discount":100}}]`)
	version, err := c.publish(rules)
	if err != nil {
		return nil, "", err
	}
	if err := waitForActiveVersion(c, version); err != nil {
		return nil, "", err
	}
	cart := []cartLine{{ID: "redeem-line", ItemID: "redeem-item", Quantity: 1, UnitPrice: 1000}}
	refs := make([]quoteRef, 200)
	for i := range refs {
		quote, err := createQuote(c, quoteRequest{Cart: cart, CustomerID: "m7-one-customer", BranchID: "branch-01", VisitCount: 3})
		if err != nil {
			return nil, "", fmt.Errorf("redemption quote %d: %w", i, err)
		}
		if quote.Version != version || quote.Total != 900 {
			return nil, "", fmt.Errorf("redemption quote %d not eligible at v%d", i, version)
		}
		refs[i] = quoteRef{ID: quote.ID, Version: quote.Version}
	}
	type response struct {
		code int
		body []byte
		err  error
	}
	responses := make([]response, len(refs))
	var wait sync.WaitGroup
	for i, ref := range refs {
		wait.Add(1)
		go func(i int, ref quoteRef) {
			defer wait.Done()
			body := []byte(`{}`)
			code, data, err := c.raw(http.MethodPost, c.baseURL+"/quotes/"+ref.ID+"/redeem", body)
			responses[i] = response{code: code, body: data, err: err}
		}(i, ref)
	}
	wait.Wait()
	winners, conflicts := 0, 0
	winner := ""
	for i, result := range responses {
		if result.err != nil {
			return nil, "", result.err
		}
		var decoded redeemHTTPResponse
		if err := json.Unmarshal(result.body, &decoded); err != nil {
			return nil, "", err
		}
		switch result.code {
		case http.StatusCreated:
			winners++
			winner = refs[i].ID
		case http.StatusConflict:
			conflicts++
			if decoded.Quote.Total != 1000 || !hasRejection(decoded.Quote.Trace, "m7-redemption-limit", "limit_reached") {
				return nil, "", fmt.Errorf("loser %s was not repriced with limit_reached", refs[i].ID)
			}
		default:
			return nil, "", fmt.Errorf("redeem %s returned %d: %s", refs[i].ID, result.code, result.body)
		}
	}
	if winners != 1 || conflicts != 199 {
		return nil, "", fmt.Errorf("redemption outcomes: %d winners, %d conflicts", winners, conflicts)
	}
	code, _, err := c.raw(http.MethodPost, c.baseURL+"/quotes/"+winner+"/redeem", []byte(`{}`))
	if err != nil || code != http.StatusOK {
		return nil, "", fmt.Errorf("winner retry returned %d: %v", code, err)
	}
	followup, err := createQuote(c, quoteRequest{Cart: cart, CustomerID: "m7-one-customer", BranchID: "branch-01", VisitCount: 3})
	if err != nil {
		return nil, "", err
	}
	if followup.Total != 1000 || !hasRejection(followup.Trace, "m7-redemption-limit", "limit_reached") {
		return nil, "", fmt.Errorf("claim was lost after redemption")
	}
	return refs, winner, nil
}

func waitForActiveVersion(c harnessConfig, version int64) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		allReady := true
		for i := 0; i < 4; i++ {
			var active activeRulesResponse
			if err := c.getJSON(c.baseURL+"/rulesets/active", &active); err != nil || active.Version != version {
				allReady = false
				break
			}
		}
		if allReady {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("replicas did not activate version %d", version)
}

func checkQuoteBatch(c harnessConfig, refs []quoteRef, checkAllocations bool) error {
	if len(refs) == 0 {
		return fmt.Errorf("no quote references")
	}
	jobs := make(chan quoteRef)
	errs := make(chan error, len(refs))
	var wait sync.WaitGroup
	workers := 48
	if workers > len(refs) {
		workers = len(refs)
	}
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for ref := range jobs {
				var quote quoteResponse
				if err := c.getJSON(c.baseURL+"/quotes/"+ref.ID, &quote); err != nil {
					errs <- err
					continue
				}
				if quote.Version == 0 || quote.Version != ref.Version || quote.Trace.Version != quote.Version {
					errs <- fmt.Errorf("quote %s version mismatch: ref %d record %d trace %d", ref.ID, ref.Version, quote.Version, quote.Trace.Version)
					continue
				}
				if checkAllocations {
					if err := allocationInvariant(quote); err != nil {
						errs <- fmt.Errorf("quote %s: %w", ref.ID, err)
					}
				}
			}
		}()
	}
	for _, ref := range refs {
		jobs <- ref
	}
	close(jobs)
	wait.Wait()
	close(errs)
	for err := range errs {
		return err
	}
	return nil
}

func allocationInvariant(quote quoteResponse) error {
	var gross, discount, paid int64
	for _, line := range quote.LineAllocations {
		if line.Gross < 0 || line.Discount < 0 || line.Paid < 0 || line.ItemDiscount+line.OrderDiscount != line.Discount || line.Gross-line.Discount != line.Paid {
			return fmt.Errorf("invalid line allocation %+v", line)
		}
		gross += line.Gross
		discount += line.Discount
		paid += line.Paid
	}
	if gross-quote.Total != discount || paid != quote.Total {
		return fmt.Errorf("gross=%d discount=%d paid=%d total=%d", gross, discount, paid, quote.Total)
	}
	return nil
}
func hasRejection(trace priceTrace, rule, reason string) bool {
	for _, item := range trace.Rejected {
		if item.Rule == rule && item.Reason == reason {
			return true
		}
	}
	return false
}
func boolError(ok bool) error {
	if !ok {
		return fmt.Errorf("observed a total or trace difference")
	}
	return nil
}
