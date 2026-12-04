package main

import (
	"fmt"
	"slices"
	"strings"
)

// The production budget limits worst-case work on large candidate sets; the
// deterministic greedy incumbent remains available when this budget is exhausted.
const defaultSearchNodes = 5000
const maxOffers = 12000

type PriceContext struct {
	Version        int64
	VisitCount     int
	ClaimedRuleIDs map[string]bool
	NodeBudget     int
}
type AppliedPromotion struct {
	Rule   string   `json:"rule"`
	Units  []string `json:"units"`
	Saving int64    `json:"saving"`
}
type RejectedPromotion struct {
	Rule   string `json:"rule"`
	Reason string `json:"reason"`
}
type PriceTrace struct {
	Applied  []AppliedPromotion  `json:"applied"`
	Rejected []RejectedPromotion `json:"rejected"`
	Version  int64               `json:"version"`
}
type PriceResult struct {
	Total           int64            `json:"total"`
	Trace           PriceTrace       `json:"trace"`
	LineAllocations []LineAllocation `json:"line_allocations"`
}
type offer struct {
	rule    CompiledRule
	unitIDs []string
	saving  int64
	deltas  []unitDelta
}
type candidateResult struct {
	offers []offer
	status map[string]string
}
type unitDelta struct {
	id     string
	amount int64
}
type searchState struct {
	unitSavings map[string]int64
	occupied    map[string]string
	groups      map[string]string
	groupCounts map[string]int
	ruleCounts  map[string]int
	totalSaving int64
	priority    int
}

// PriceCart reads only the immutable compiled rules and supplied cart. Work is bounded
// by a deterministic node budget; candidate generation and suffix bounds avoid database
// work, and the fallback is deterministic so replicas return the same answer.
func PriceCart(rules *CompiledRules, units []CartUnit, ctx PriceContext) PriceResult {
	gross := int64(0)
	prices := make(map[string]int64, len(units))
	for _, u := range units {
		gross += u.UnitPrice
		prices[u.ID] = u.UnitPrice
	}
	generated := generateOffers(rules, units, ctx)
	offers := generated.offers
	slices.SortStableFunc(offers, func(a, b offer) int {
		if a.saving != b.saving {
			if a.saving > b.saving {
				return -1
			}
			return 1
		}
		if a.rule.Priority != b.rule.Priority {
			if a.rule.Priority > b.rule.Priority {
				return -1
			}
			return 1
		}
		if a.rule.ID != b.rule.ID {
			return strings.Compare(a.rule.ID, b.rule.ID)
		}
		return compareUnitIDs(a.unitIDs, b.unitIDs)
	})
	if len(offers) > maxOffers {
		offers = offers[:maxOffers]
	}
	budget := ctx.NodeBudget
	if budget <= 0 {
		budget = defaultSearchNodes
	}
	bestSelected := greedySelection(offers, prices)
	bestState := selectionState(bestSelected, offers, prices)
	selected := make([]bool, len(offers))
	state := newSearchState()
	suffix := make([]int64, len(offers)+1)
	for i := len(offers) - 1; i >= 0; i-- {
		suffix[i] = suffix[i+1] + offers[i].saving
	}
	nodes := 0
	var visit func(int)
	visit = func(pos int) {
		if nodes >= budget {
			return
		}
		nodes++
		if state.totalSaving+suffix[pos] < bestState.totalSaving {
			return
		}
		if pos == len(offers) {
			if betterState(state, bestState, selected, bestSelected, offers) {
				bestState = cloneState(state)
				bestSelected = append([]bool(nil), selected...)
			}
			return
		}
		if apply(&offers[pos], state, prices) {
			selected[pos] = true
			visit(pos + 1)
			selected[pos] = false
			undo(&offers[pos], state)
		}
		visit(pos + 1)
	}
	visit(0)
	return makePriceResult(gross, bestSelected, offers, units, generated.status, ctx.Version)
}

func newSearchState() *searchState {
	return &searchState{unitSavings: map[string]int64{}, occupied: map[string]string{}, groups: map[string]string{}, groupCounts: map[string]int{}, ruleCounts: map[string]int{}}
}
func cloneState(s *searchState) *searchState {
	c := newSearchState()
	for k, v := range s.unitSavings {
		c.unitSavings[k] = v
	}
	for k, v := range s.occupied {
		c.occupied[k] = v
	}
	for k, v := range s.groups {
		c.groups[k] = v
	}
	for k, v := range s.groupCounts {
		c.groupCounts[k] = v
	}
	for k, v := range s.ruleCounts {
		c.ruleCounts[k] = v
	}
	c.totalSaving = s.totalSaving
	c.priority = s.priority
	return c
}
func selectionState(selected []bool, offers []offer, prices map[string]int64) *searchState {
	s := newSearchState()
	for i, on := range selected {
		if on {
			if apply(&offers[i], s, prices) {
			}
		}
	}
	return s
}
func greedySelection(offers []offer, prices map[string]int64) []bool {
	selected := make([]bool, len(offers))
	s := newSearchState()
	for i := range offers {
		if apply(&offers[i], s, prices) {
			selected[i] = true
		}
	}
	return selected
}
func betterState(a, b *searchState, as, bs []bool, offers []offer) bool {
	if a.totalSaving != b.totalSaving {
		return a.totalSaving > b.totalSaving
	}
	if a.priority != b.priority {
		return a.priority > b.priority
	}
	aIDs, bIDs := selectedRuleIDs(as, offers), selectedRuleIDs(bs, offers)
	for i := 0; i < len(aIDs) && i < len(bIDs); i++ {
		if aIDs[i] != bIDs[i] {
			return aIDs[i] < bIDs[i]
		}
	}
	return len(aIDs) < len(bIDs)
}
func selectedRuleIDs(selected []bool, offers []offer) []string {
	ids := make([]string, 0)
	seen := map[string]bool{}
	for i, on := range selected {
		if on && !seen[offers[i].rule.ID] {
			seen[offers[i].rule.ID] = true
			ids = append(ids, offers[i].rule.ID)
		}
	}
	slices.Sort(ids)
	return ids
}
func apply(o *offer, s *searchState, prices map[string]int64) bool {
	if g := o.rule.ExclusivityGroup; g != "" {
		if id := s.groups[g]; id != "" && id != o.rule.ID {
			return false
		}
	}
	if !o.rule.Stackable {
		for _, id := range o.unitIDs {
			if owner := s.occupied[id]; owner != "" && owner != o.rule.ID {
				return false
			}
		}
	}
	remaining := o.saving
	if cap(o.deltas) < len(o.unitIDs) {
		o.deltas = make([]unitDelta, 0, len(o.unitIDs))
	}
	deltas := o.deltas[:0]
	for _, id := range o.unitIDs {
		if remaining <= 0 {
			break
		}
		capacity := prices[id] - s.unitSavings[id]
		if capacity <= 0 {
			continue
		}
		take := capacity
		if take > remaining {
			take = remaining
		}
		s.unitSavings[id] += take
		s.totalSaving += take
		remaining -= take
		deltas = append(deltas, unitDelta{id: id, amount: take})
	}
	added := o.saving - remaining
	if added <= 0 {
		for _, d := range deltas {
			s.unitSavings[d.id] -= d.amount
			s.totalSaving -= d.amount
		}
		o.deltas = deltas[:0]
		return false
	}
	if !o.rule.Stackable {
		for _, id := range o.unitIDs {
			s.occupied[id] = o.rule.ID
		}
	}
	if g := o.rule.ExclusivityGroup; g != "" {
		s.groups[g] = o.rule.ID
		s.groupCounts[g]++
	}
	if s.ruleCounts[o.rule.ID] == 0 {
		s.priority += o.rule.Priority
	}
	s.ruleCounts[o.rule.ID]++
	o.deltas = deltas
	return true
}
func undo(o *offer, s *searchState) {
	for _, d := range o.deltas {
		s.unitSavings[d.id] -= d.amount
		s.totalSaving -= d.amount
	}
	if !o.rule.Stackable {
		for _, id := range o.unitIDs {
			delete(s.occupied, id)
		}
	}
	if g := o.rule.ExclusivityGroup; g != "" {
		s.groupCounts[g]--
		if s.groupCounts[g] == 0 {
			delete(s.groupCounts, g)
			delete(s.groups, g)
		}
	}
	s.ruleCounts[o.rule.ID]--
	if s.ruleCounts[o.rule.ID] == 0 {
		delete(s.ruleCounts, o.rule.ID)
		s.priority -= o.rule.Priority
	}
	o.deltas = o.deltas[:0]
}

func generateOffers(rules *CompiledRules, units []CartUnit, ctx PriceContext) candidateResult {
	out := candidateResult{status: map[string]string{}}
	if rules == nil {
		return out
	}
	gross := int64(0)
	allUnitIDs := unitIDs(units)
	for _, u := range units {
		gross += u.UnitPrice
	}
	for _, ri := range relevantRuleIndices(rules, units) {
		r := rules.Rules[ri]
		if ctx.ClaimedRuleIDs[r.ID] && r.Type == RuleOncePer30Days {
			out.status[r.ID] = "limit_reached"
			continue
		}
		var made []offer
		add := func(ids []string, saving int64) {
			if saving > 0 {
				made = append(made, offer{rule: r, unitIDs: ids, saving: saving})
			}
		}
		switch r.Type {
		case RulePercentage, RuleFixed:
			for _, u := range units {
				if ruleTargets(r, u) {
					save := r.Params.Amount
					if r.Type == RulePercentage {
						save = percentageSaving(u.UnitPrice, r.Params.PercentBPS)
					}
					if save > u.UnitPrice {
						save = u.UnitPrice
					}
					add([]string{u.ID}, save)
				}
			}
		case RuleBuyXGetY:
			buys := filterItemIDs(units, r.Params.BuyItemIDs)
			gets := filterItemIDs(units, r.Params.GetItemIDs)
			if len(r.Params.BuyItemIDs) == 0 {
				buys = filterTargetUnits(r, units)
			}
			if len(r.Params.GetItemIDs) == 0 {
				gets = filterTargetUnits(r, units)
			}
			if r.Params.BuyQuantity > 0 && r.Params.GetQuantity > 0 && len(buys) >= r.Params.BuyQuantity && len(gets) > 0 {
				count := len(buys) / r.Params.BuyQuantity * r.Params.GetQuantity
				if count > len(gets) {
					count = len(gets)
				}
				getSet := map[string]bool{}
				for _, u := range gets {
					getSet[u.ID] = true
				}
				// When buy and get targets overlap, reserve the fewest required buy units,
				// preferring non-reward units and then higher priced reward units.
				buyOrder := append([]CartUnit(nil), buys...)
				slices.SortFunc(buyOrder, func(a, b CartUnit) int {
					if getSet[a.ID] != getSet[b.ID] {
						if getSet[a.ID] {
							return 1
						}
						return -1
					}
					if getSet[a.ID] && a.UnitPrice != b.UnitPrice {
						if a.UnitPrice > b.UnitPrice {
							return -1
						}
						return 1
					}
					return strings.Compare(a.ID, b.ID)
				})
				for count > 0 {
					needed := ((count + r.Params.GetQuantity - 1) / r.Params.GetQuantity) * r.Params.BuyQuantity
					if needed > len(buyOrder) {
						needed = len(buyOrder)
					}
					reserved := map[string]bool{}
					for _, u := range buyOrder[:needed] {
						reserved[u.ID] = true
					}
					rewards := make([]CartUnit, 0, len(gets))
					for _, u := range gets {
						if !reserved[u.ID] {
							rewards = append(rewards, u)
						}
					}
					slices.SortFunc(rewards, func(a, b CartUnit) int {
						if a.UnitPrice != b.UnitPrice {
							if a.UnitPrice < b.UnitPrice {
								return -1
							}
							return 1
						}
						return strings.Compare(a.ID, b.ID)
					})
					if len(rewards) >= count {
						ids := append(unitIDs(buyOrder[:needed]), unitIDs(rewards[:count])...)
						saving := int64(0)
						for _, u := range rewards[:count] {
							saving += u.UnitPrice
						}
						add(ids, saving)
						break
					}
					count--
				}
			}
		case RuleBundlePrice:
			chosen := make([]CartUnit, 0, len(r.Params.BundleItemIDs))
			used := map[string]bool{}
			ok := true
			for _, item := range r.Params.BundleItemIDs {
				found := false
				for _, u := range units {
					if u.ItemID == item && !used[u.ID] {
						chosen = append(chosen, u)
						used[u.ID] = true
						found = true
						break
					}
				}
				if !found {
					ok = false
					break
				}
			}
			sum := int64(0)
			for _, u := range chosen {
				sum += u.UnitPrice
			}
			if ok && sum > r.Params.BundlePrice {
				add(unitIDs(chosen), sum-r.Params.BundlePrice)
			}
		case RuleSpendThreshold:
			if gross >= r.Params.Threshold {
				add(allUnitIDs, minInt64(r.Params.Discount, gross))
			}
		case RuleNthVisit:
			if ctx.VisitCount == r.Params.VisitNumber && r.Params.Discount > 0 {
				add(allUnitIDs, minInt64(r.Params.Discount, gross))
			}
		case RuleOncePer30Days:
			if r.Params.Discount > 0 {
				add(allUnitIDs, minInt64(r.Params.Discount, gross))
			}
		}
		if len(made) == 0 {
			out.status[r.ID] = "not_applicable"
		} else {
			out.offers = append(out.offers, made...)
		}
	}
	return out
}
func relevantRuleIndices(rules *CompiledRules, units []CartUnit) []int {
	if rules == nil {
		return nil
	}
	seen := make([]bool, len(rules.Rules))
	indices := make([]int, 0, len(rules.Global)+len(units)*2)
	add := func(i int) {
		if i >= 0 && i < len(seen) && !seen[i] {
			seen[i] = true
			indices = append(indices, i)
		}
	}
	for _, i := range rules.Global {
		add(i)
	}
	for _, u := range units {
		for _, i := range rules.ByItem[u.ItemID] {
			add(i)
		}
		for _, category := range u.CategoryIDs {
			for _, i := range rules.ByCategory[category] {
				add(i)
			}
		}
	}
	slices.SortFunc(indices, func(a, b int) int { return strings.Compare(rules.Rules[a].ID, rules.Rules[b].ID) })
	return indices
}
func ruleTargets(r CompiledRule, u CartUnit) bool {
	return containsID(r.Params.ItemIDs, u.ItemID) || intersects(r.Params.CategoryIDs, u.CategoryIDs)
}
func filterTargetUnits(r CompiledRule, units []CartUnit) []CartUnit {
	out := make([]CartUnit, 0)
	for _, u := range units {
		if ruleTargets(r, u) {
			out = append(out, u)
		}
	}
	return out
}
func filterItemIDs(units []CartUnit, ids []string) []CartUnit {
	out := make([]CartUnit, 0)
	for _, u := range units {
		if containsID(ids, u.ItemID) {
			out = append(out, u)
		}
	}
	return out
}
func unitIDs(units []CartUnit) []string {
	out := make([]string, len(units))
	for i, u := range units {
		out[i] = u.ID
	}
	slices.Sort(out)
	return out
}
func containsID(ids []string, target string) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}
func intersects(a, b []string) bool {
	for _, v := range a {
		if containsID(b, v) {
			return true
		}
	}
	return false
}
func compareUnitIDs(a, b []string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}
func percentageSaving(price, basisPoints int64) int64 {
	return (price/10000)*basisPoints + (price%10000)*basisPoints/10000
}
func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
func makePriceResult(gross int64, selected []bool, offers []offer, units []CartUnit, status map[string]string, version int64) PriceResult {
	prices := map[string]int64{}
	for _, u := range units {
		prices[u.ID] = u.UnitPrice
	}
	state := newSearchState()
	byRule := map[string]*AppliedPromotion{}
	ruleByGroup := map[string]string{}
	var orderOffers []offer
	lineGross := make(map[string]int64, len(units))
	lineOrder := make([]string, 0, len(units))
	lineItemDiscount := make(map[string]int64, len(units))
	lineByUnit := make(map[string]string, len(units))
	for _, u := range units {
		if _, exists := lineGross[u.LineID]; !exists {
			lineOrder = append(lineOrder, u.LineID)
		}
		lineGross[u.LineID] += u.UnitPrice
		lineByUnit[u.ID] = u.LineID
	}
	for i, on := range selected {
		if !on {
			continue
		}
		o := &offers[i]
		if isOrderRule(o.rule.Type) {
			orderOffers = append(orderOffers, *o)
			continue
		}
		p := byRule[o.rule.ID]
		if p == nil {
			p = &AppliedPromotion{Rule: o.rule.ID}
			byRule[o.rule.ID] = p
		}
		apply(o, state, prices)
		p.Units = append(p.Units, o.unitIDs...)
		for _, delta := range o.deltas {
			p.Saving += delta.amount
			lineItemDiscount[lineByUnit[delta.id]] += delta.amount
		}
		if o.rule.ExclusivityGroup != "" {
			ruleByGroup[o.rule.ExclusivityGroup] = o.rule.ID
		}
	}
	remaining := gross - state.totalSaving
	orderDiscount := int64(0)
	for _, o := range orderOffers {
		saving := minInt64(o.saving, remaining)
		if saving <= 0 {
			continue
		}
		p := byRule[o.rule.ID]
		if p == nil {
			p = &AppliedPromotion{Rule: o.rule.ID}
			byRule[o.rule.ID] = p
		}
		p.Saving += saving
		p.Units = append(p.Units, o.unitIDs...)
		orderDiscount += saving
		remaining -= saving
		if o.rule.ExclusivityGroup != "" {
			ruleByGroup[o.rule.ExclusivityGroup] = o.rule.ID
		}
	}
	lineWeights := make([]LineAmount, len(lineOrder))
	for i, id := range lineOrder {
		lineWeights[i] = LineAmount{LineID: id, Amount: lineGross[id] - lineItemDiscount[id]}
	}
	orderShares, err := SpreadDiscount(lineWeights, orderDiscount)
	if err != nil {
		panic(fmt.Sprintf("internal order discount allocation failed: %v", err))
	}
	allocations := make([]LineAllocation, len(lineOrder))
	totalDiscount := int64(0)
	for i, id := range lineOrder {
		itemDiscount := lineItemDiscount[id]
		discount := itemDiscount + orderShares[i]
		allocations[i] = LineAllocation{LineID: id, Gross: lineGross[id], ItemDiscount: itemDiscount, OrderDiscount: orderShares[i], Discount: discount, Paid: lineGross[id] - discount}
		totalDiscount += discount
	}
	applied := make([]AppliedPromotion, 0, len(byRule))
	for _, p := range byRule {
		p.Units = uniqueSorted(p.Units)
		applied = append(applied, *p)
	}
	slices.SortFunc(applied, func(a, b AppliedPromotion) int { return strings.Compare(a.Rule, b.Rule) })
	selectedRule := map[string]bool{}
	for _, p := range applied {
		selectedRule[p.Rule] = true
	}
	rejected := make([]RejectedPromotion, 0)
	seen := map[string]bool{}
	for _, o := range offers {
		if selectedRule[o.rule.ID] || seen[o.rule.ID] {
			continue
		}
		seen[o.rule.ID] = true
		reason := "worse_total"
		if id := ruleByGroup[o.rule.ExclusivityGroup]; o.rule.ExclusivityGroup != "" && id != "" {
			reason = "exclusive_with:" + id
		} else if o.saving > state.totalSaving && !o.rule.Stackable {
			reason = "unit_conflict"
		}
		rejected = append(rejected, RejectedPromotion{Rule: o.rule.ID, Reason: reason})
	}
	for id, reason := range status {
		if !selectedRule[id] && !seen[id] {
			rejected = append(rejected, RejectedPromotion{Rule: id, Reason: reason})
		}
	}
	slices.SortFunc(rejected, func(a, b RejectedPromotion) int { return strings.Compare(a.Rule, b.Rule) })
	return PriceResult{Total: gross - totalDiscount, Trace: PriceTrace{Applied: applied, Rejected: rejected, Version: version}, LineAllocations: allocations}
}
