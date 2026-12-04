package main

import (
	"fmt"
	"math/big"
	"sort"
)

type LineAmount struct {
	LineID string
	Amount int64
}

type LineAllocation struct {
	LineID        string `json:"line_id"`
	Gross         int64  `json:"gross"`
	ItemDiscount  int64  `json:"item_discount"`
	OrderDiscount int64  `json:"order_discount"`
	Discount      int64  `json:"discount"`
	Paid          int64  `json:"paid"`
}

type ReturnedLine struct {
	LineID string `json:"line_id"`
	Refund int64  `json:"refund"`
}

type ReturnSummary struct {
	Returned    []ReturnedLine `json:"returned"`
	TotalRefund int64          `json:"total_refund"`
}

// SpreadDiscount assigns every minor unit with the largest-remainder method.
// Equal remainders are awarded from the last cart line backwards.
func SpreadDiscount(lines []LineAmount, discount int64) ([]int64, error) {
	if discount < 0 {
		return nil, fmt.Errorf("discount cannot be negative")
	}
	shares := make([]int64, len(lines))
	total := new(big.Int)
	weights := make([]*big.Int, len(lines))
	seen := make(map[string]bool, len(lines))
	for i, line := range lines {
		if line.LineID == "" || seen[line.LineID] {
			return nil, fmt.Errorf("line IDs must be non-empty and unique")
		}
		seen[line.LineID] = true
		if line.Amount < 0 {
			return nil, fmt.Errorf("line %q amount cannot be negative", line.LineID)
		}
		weights[i] = big.NewInt(line.Amount)
		total.Add(total, weights[i])
	}
	if discount == 0 {
		return shares, nil
	}
	if total.Sign() == 0 || big.NewInt(discount).Cmp(total) > 0 {
		return nil, fmt.Errorf("discount must be no greater than the positive line total")
	}
	discountBig := big.NewInt(discount)
	remainders := make([]*big.Int, len(lines))
	allocated := int64(0)
	for i, weight := range weights {
		product := new(big.Int).Mul(discountBig, weight)
		quotient, remainder := new(big.Int), new(big.Int)
		quotient.QuoRem(product, total, remainder)
		shares[i] = quotient.Int64()
		allocated += shares[i]
		remainders[i] = remainder
	}
	order := make([]int, len(lines))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if cmp := remainders[a].Cmp(remainders[b]); cmp != 0 {
			return cmp > 0
		}
		return a > b
	})
	for i := int64(0); i < discount-allocated; i++ {
		shares[order[i]]++
	}
	return shares, nil
}

// ReturnRefund computes refunds from the stored paid amount, and rejects unknown or
// repeated line IDs so one request cannot double-count a line.
func ReturnRefund(allocations []LineAllocation, lineIDs []string) ([]ReturnedLine, error) {
	if len(lineIDs) == 0 {
		return nil, fmt.Errorf("at least one line ID is required")
	}
	paidByID := make(map[string]int64, len(allocations))
	for _, allocation := range allocations {
		if allocation.Paid < 0 {
			return nil, fmt.Errorf("line %q has a negative paid amount", allocation.LineID)
		}
		if _, exists := paidByID[allocation.LineID]; exists {
			return nil, fmt.Errorf("duplicate allocation for line %q", allocation.LineID)
		}
		paidByID[allocation.LineID] = allocation.Paid
	}
	seen := make(map[string]bool, len(lineIDs))
	returned := make([]ReturnedLine, 0, len(lineIDs))
	for _, id := range lineIDs {
		if seen[id] {
			return nil, fmt.Errorf("line %q appears more than once", id)
		}
		seen[id] = true
		paid, exists := paidByID[id]
		if !exists {
			return nil, fmt.Errorf("unknown line %q", id)
		}
		returned = append(returned, ReturnedLine{LineID: id, Refund: paid})
	}
	return returned, nil
}

func isOrderRule(ruleType RuleType) bool {
	return ruleType == RuleSpendThreshold || ruleType == RuleNthVisit || ruleType == RuleOncePer30Days
}
