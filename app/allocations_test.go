package main

import (
	"math"
	"math/big"
	"reflect"
	"testing"
	"testing/quick"
)

func TestLargestRemainderTieGoesToLastLine(t *testing.T) {
	shares, err := SpreadDiscount([]LineAmount{{LineID: "a", Amount: 1000}, {LineID: "b", Amount: 1000}, {LineID: "c", Amount: 1000}}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{333, 333, 334}
	if !reflect.DeepEqual(shares, want) {
		t.Fatalf("shares=%v want %v", shares, want)
	}
}

func TestSpreadDiscountEdgeCases(t *testing.T) {
	zero, err := SpreadDiscount([]LineAmount{{LineID: "zero", Amount: 0}}, 0)
	if err != nil || !reflect.DeepEqual(zero, []int64{0}) {
		t.Fatalf("zero spread = %v, %v", zero, err)
	}
	one, err := SpreadDiscount([]LineAmount{{LineID: "a", Amount: 1}, {LineID: "b", Amount: 1}, {LineID: "c", Amount: 1}}, 1)
	if err != nil || !reflect.DeepEqual(one, []int64{0, 0, 1}) {
		t.Fatalf("one minor unit spread = %v, %v", one, err)
	}
	max := int64(math.MaxInt64)
	huge, err := SpreadDiscount([]LineAmount{{LineID: "a", Amount: max}, {LineID: "b", Amount: max}, {LineID: "c", Amount: max}}, max)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{3074457345618258602, 3074457345618258602, 3074457345618258603}
	if !reflect.DeepEqual(huge, want) {
		t.Fatalf("huge spread = %v want %v", huge, want)
	}
}

func TestSpreadDiscountProperty(t *testing.T) {
	property := func(amounts []int64, requested uint64) bool {
		if len(amounts) > 40 {
			return true
		}
		lines := make([]LineAmount, len(amounts))
		total := new(big.Int)
		for i, amount := range amounts {
			amount = int64(uint64(amount) & math.MaxInt64)
			lines[i] = LineAmount{LineID: string(rune('a' + i)), Amount: amount}
			total.Add(total, big.NewInt(amount))
		}
		if len(lines) == 0 || total.Sign() == 0 {
			shares, err := SpreadDiscount(lines, 0)
			return err == nil && len(shares) == len(lines)
		}
		discount := int64(requested & math.MaxInt64)
		if total.IsInt64() {
			bound := uint64(total.Int64()) + 1
			if bound != 0 {
				discount = int64(uint64(discount) % bound)
			}
		}
		shares, err := SpreadDiscount(lines, discount)
		if err != nil || len(shares) != len(lines) {
			return false
		}
		var sum int64
		for i, share := range shares {
			if share < 0 || share > lines[i].Amount {
				return false
			}
			sum += share
		}
		return sum == discount
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatal(err)
	}
}

func TestPriceCartAllocatesOrderDiscountAcrossLines(t *testing.T) {
	rules := mustCompile(t, `[{"id":"threshold","type":"spend_threshold","params":{"threshold":3000,"discount":1000}}]`)
	lines := []CartLine{{ID: "a", ItemID: "a", Quantity: 1, UnitPrice: 1000}, {ID: "b", ItemID: "b", Quantity: 1, UnitPrice: 1000}, {ID: "c", ItemID: "c", Quantity: 1, UnitPrice: 1000}}
	got := PriceCart(rules, mustUnits(t, lines), PriceContext{})
	if got.Total != 2000 {
		t.Fatalf("total=%d want 2000", got.Total)
	}
	shares := []int64{got.LineAllocations[0].OrderDiscount, got.LineAllocations[1].OrderDiscount, got.LineAllocations[2].OrderDiscount}
	if !reflect.DeepEqual(shares, []int64{333, 333, 334}) {
		t.Fatalf("line shares=%v", shares)
	}
	var discount int64
	for _, allocation := range got.LineAllocations {
		discount += allocation.Discount
	}
	if discount != 1000 {
		t.Fatalf("line allocations sum to %d, want 1000", discount)
	}
}

func TestReturnRefundUsesPaidLineAmount(t *testing.T) {
	returned, err := ReturnRefund([]LineAllocation{{LineID: "line-a", Gross: 1000, OrderDiscount: 334, Discount: 334, Paid: 666}, {LineID: "line-b", Gross: 1000, OrderDiscount: 333, Discount: 333, Paid: 667}}, []string{"line-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(returned) != 1 || returned[0].Refund != 666 {
		t.Fatalf("refund=%+v want 666", returned)
	}
	if _, err := ReturnRefund([]LineAllocation{{LineID: "line-a", Paid: 666}}, []string{"line-a", "line-a"}); err == nil {
		t.Fatal("expected duplicate return line to fail")
	}
}
