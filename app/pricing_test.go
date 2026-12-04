package main

import (
	"encoding/json"
	"testing"
)

func mustCompile(t *testing.T, raw string) *CompiledRules {
	t.Helper()
	rules, err := ParseRules([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := CompileRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}
func mustUnits(t *testing.T, lines []CartLine) []CartUnit {
	t.Helper()
	u, e := ExpandCart(lines)
	if e != nil {
		t.Fatal(e)
	}
	return u
}
func appliedSaving(result PriceResult, id string) int64 {
	for _, p := range result.Trace.Applied {
		if p.Rule == id {
			return p.Saving
		}
	}
	return 0
}
func rejection(result PriceResult, id string) string {
	for _, r := range result.Trace.Rejected {
		if r.Rule == id {
			return r.Reason
		}
	}
	return ""
}

func TestBestPriceBeatsGreedyBuyGet(t *testing.T) {
	rules := mustCompile(t, `[{"id":"X","type":"buy_x_get_y","params":{"buy_quantity":2,"get_quantity":1,"buy_item_ids":["shirt"],"get_item_ids":["cap"]}},{"id":"Y","type":"percentage","params":{"item_ids":["shirt"],"percent_bps":4000}}]`)
	units := mustUnits(t, []CartLine{{ID: "shirt", ItemID: "shirt", Quantity: 2, UnitPrice: 2000}, {ID: "cap", ItemID: "cap", Quantity: 1, UnitPrice: 1000}})
	got := PriceCart(rules, units, PriceContext{Version: 12})
	if got.Total != 3400 {
		t.Fatalf("total=%d want 3400", got.Total)
	}
	if appliedSaving(got, "Y") != 1600 || appliedSaving(got, "X") != 0 {
		t.Fatalf("unexpected applied offers: %+v", got.Trace.Applied)
	}
	if reason := rejection(got, "X"); reason != "worse_total" {
		t.Fatalf("X rejection=%q", reason)
	}
}

func TestExclusivityChoosesBestOffer(t *testing.T) {
	rules := mustCompile(t, `[{"id":"P","type":"percentage","exclusivity_group":"g","params":{"item_ids":["shirt"],"percent_bps":1000}},{"id":"Q","type":"percentage","exclusivity_group":"g","params":{"item_ids":["shirt"],"percent_bps":1500}}]`)
	got := PriceCart(rules, mustUnits(t, []CartLine{{ID: "s", ItemID: "shirt", Quantity: 1, UnitPrice: 1000}}), PriceContext{})
	if got.Total != 850 || appliedSaving(got, "Q") != 150 {
		t.Fatalf("unexpected result: %+v", got)
	}
	if reason := rejection(got, "P"); reason != "exclusive_with:Q" {
		t.Fatalf("P rejection=%q", reason)
	}
}

func TestTieBreakIsStableForOneThousandRuns(t *testing.T) {
	rules := mustCompile(t, `[{"id":"z-rule","type":"fixed","priority":4,"params":{"item_ids":["x"],"amount":50}},{"id":"a-rule","type":"fixed","priority":4,"params":{"item_ids":["x"],"amount":50}}]`)
	units := mustUnits(t, []CartLine{{ID: "x", ItemID: "x", Quantity: 1, UnitPrice: 100}})
	first := PriceCart(rules, units, PriceContext{Version: 9})
	encoded, _ := json.Marshal(first)
	if appliedSaving(first, "a-rule") != 50 {
		t.Fatalf("lexicographic tie-break failed: %+v", first.Trace)
	}
	for i := 0; i < 1000; i++ {
		current := PriceCart(rules, units, PriceContext{Version: 9})
		b, _ := json.Marshal(current)
		if string(b) != string(encoded) {
			t.Fatalf("run %d differs: %s != %s", i, b, encoded)
		}
	}
}

func TestStackableDiscountsCapAtUnitPrice(t *testing.T) {
	rules := mustCompile(t, `[{"id":"a","type":"percentage","stackable":true,"params":{"item_ids":["x"],"percent_bps":8000}},{"id":"b","type":"percentage","stackable":true,"params":{"item_ids":["x"],"percent_bps":8000}}]`)
	got := PriceCart(rules, mustUnits(t, []CartLine{{ID: "x", ItemID: "x", Quantity: 1, UnitPrice: 100}}), PriceContext{})
	if got.Total != 0 {
		t.Fatalf("stacked savings exceeded cap or failed: %+v", got)
	}
}

func TestSearchMatchesBruteForceForSmallPercentOffers(t *testing.T) {
	rules := mustCompile(t, `[{"id":"a","type":"percentage","priority":1,"params":{"item_ids":["x","y"],"percent_bps":1000}},{"id":"b","type":"percentage","priority":2,"exclusivity_group":"g","params":{"item_ids":["x"],"percent_bps":3000}},{"id":"c","type":"percentage","priority":3,"exclusivity_group":"g","params":{"item_ids":["y"],"percent_bps":2500}}]`)
	units := mustUnits(t, []CartLine{{ID: "x", ItemID: "x", Quantity: 2, UnitPrice: 101}, {ID: "y", ItemID: "y", Quantity: 1, UnitPrice: 77}})
	got := PriceCart(rules, units, PriceContext{NodeBudget: 100000})
	// Independent exhaustive assignment: each unit selects none or one eligible rule.
	best := int64(0)
	for x1 := 0; x1 < 3; x1++ {
		for x2 := 0; x2 < 3; x2++ {
			for y := 0; y < 3; y++ {
				group := ""
				discount := int64(0)
				ok := true
				for _, choice := range []int{x1, x2} {
					if choice == 1 {
						discount += 10
					}
					if choice == 2 {
						if group != "" && group != "b" {
							ok = false
						}
						group = "b"
						discount += 30
					}
				}
				if y == 1 {
					discount += 7
				}
				if y == 2 {
					if group != "" && group != "c" {
						ok = false
					}
					group = "c"
					discount += 19
				}
				if ok && discount > best {
					best = discount
				}
			}
		}
	}
	if got.Total != 279-best {
		t.Fatalf("search total %d, brute force total %d", got.Total, 279-best)
	}
}
func TestOrderAndBundleRuleOffers(t *testing.T) {
	cases := []struct {
		name, rule string
		lines      []CartLine
		context    PriceContext
		want       int64
	}{
		{"bundle", `[{"id":"bundle","type":"bundle_price","params":{"bundle_item_ids":["a","b"],"bundle_price":300}}]`, []CartLine{{ID: "a", ItemID: "a", Quantity: 1, UnitPrice: 200}, {ID: "b", ItemID: "b", Quantity: 1, UnitPrice: 200}}, PriceContext{}, 300},
		{"spend", `[{"id":"spend","type":"spend_threshold","params":{"threshold":300,"discount":50}}]`, []CartLine{{ID: "a", ItemID: "a", Quantity: 1, UnitPrice: 400}}, PriceContext{}, 350},
		{"visit", `[{"id":"visit","type":"nth_visit","params":{"visit_number":3,"discount":60}}]`, []CartLine{{ID: "a", ItemID: "a", Quantity: 1, UnitPrice: 400}}, PriceContext{VisitCount: 3}, 340},
		{"once", `[{"id":"once","type":"once_per_30_days","params":{"discount":70}}]`, []CartLine{{ID: "a", ItemID: "a", Quantity: 1, UnitPrice: 400}}, PriceContext{}, 330},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := PriceCart(mustCompile(t, tc.rule), mustUnits(t, tc.lines), tc.context)
			if got.Total != tc.want {
				t.Fatalf("total=%d want %d", got.Total, tc.want)
			}
		})
	}
	claimed := PriceCart(mustCompile(t, `[{"id":"once","type":"once_per_30_days","params":{"discount":70}}]`), mustUnits(t, []CartLine{{ID: "a", ItemID: "a", Quantity: 1, UnitPrice: 400}}), PriceContext{ClaimedRuleIDs: map[string]bool{"once": true}})
	if claimed.Total != 400 || rejection(claimed, "once") != "limit_reached" {
		t.Fatalf("claimed rule should be excluded: %+v", claimed)
	}
}
