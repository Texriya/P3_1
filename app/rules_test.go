package main

import "testing"

func TestParseAndCompileRuleTypes(t *testing.T) {
	input := []byte(`[
	 {"id":"pct","type":"percentage","priority":1,"stackable":false,"params":{"item_ids":["shirt"],"percent_bps":1500}},
	 {"id":"fixed","type":"fixed","params":{"category_ids":["food"],"amount":100}},
	 {"id":"bxgy","type":"buy_x_get_y","params":{"buy_quantity":2,"get_quantity":1,"buy_item_ids":["a"],"get_item_ids":["b"]}},
	 {"id":"bundle","type":"bundle_price","params":{"bundle_item_ids":["a","b"],"bundle_price":500}},
	 {"id":"spend","type":"spend_threshold","params":{"threshold":1000,"discount":100}},
	 {"id":"visit","type":"nth_visit","params":{"visit_number":3,"discount":50}},
	 {"id":"limit","type":"once_per_30_days","params":{"discount":50}}
	]`)
	rules, err := ParseRules(input)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := CompileRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(compiled.Rules) != 7 {
		t.Fatalf("got %d compiled rules", len(compiled.Rules))
	}
	relevant := compiled.Relevant("shirt", nil)
	foundPercentage := false
	for _, rule := range relevant {
		if rule.ID == "pct" {
			foundPercentage = true
		}
	}
	if !foundPercentage {
		t.Fatal("item index missed percentage rule")
	}
	if got := compiled.Rules[6].Params.WindowDays; got != 30 {
		t.Fatalf("once-per-30-days window = %d", got)
	}
}

func TestExpandCartUsesUnitIdentity(t *testing.T) {
	units, err := ExpandCart([]CartLine{{ID: "shirt", ItemID: "sku-1", Quantity: 2, UnitPrice: 1200}})
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 2 || units[0].ID != "shirt#1" || units[1].ID != "shirt#2" {
		t.Fatalf("unexpected units: %#v", units)
	}
}

func TestParseRulesRejectsInvalidPercentage(t *testing.T) {
	_, err := ParseRules([]byte(`[{"id":"bad","type":"percentage","params":{"item_ids":["x"],"percent_bps":10001}}]`))
	if err == nil {
		t.Fatal("expected validation error")
	}
}
