package main

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
)

func generateRuleSet(seed int64, count int) ([]map[string]any, error) {
	rng := rand.New(rand.NewSource(seed))
	rules := make([]map[string]any, 0, count)
	if count <= 0 {
		return rules, nil
	}
	rules = append(rules, map[string]any{"id": "m7-monthly-limit", "type": "once_per_30_days", "priority": 100, "stackable": false, "params": map[string]any{"discount": 100}})
	for i := 1; i < count; i++ {
		item := func(n int) string { return fmtItem(n % 40) }
		typ := i % 7
		var rule map[string]any
		id := fmtRule(i)
		group := ""
		if i%17 == 0 {
			group = fmtGroup(i % 5)
		}
		base := map[string]any{"id": id, "priority": rng.Intn(10) + 1, "stackable": i%13 == 0}
		if group != "" {
			base["exclusivity_group"] = group
		}
		switch typ {
		case 0:
			base["type"] = "percentage"
			base["params"] = map[string]any{"item_ids": []string{item(i)}, "percent_bps": int64(500 + rng.Intn(6500))}
		case 1:
			base["type"] = "fixed"
			base["params"] = map[string]any{"item_ids": []string{item(i + 7)}, "amount": int64(20 + rng.Intn(250))}
		case 2:
			base["type"] = "buy_x_get_y"
			base["params"] = map[string]any{"buy_quantity": 2, "get_quantity": 1, "buy_item_ids": []string{item(i + 3)}, "get_item_ids": []string{item(i + 11)}}
		case 3:
			base["type"] = "bundle_price"
			base["params"] = map[string]any{"bundle_item_ids": []string{item(i + 2), item(i + 12)}, "bundle_price": int64(250 + rng.Intn(350))}
		case 4:
			base["type"] = "spend_threshold"
			base["params"] = map[string]any{"threshold": int64(2500 + rng.Intn(6000)), "discount": int64(25 + rng.Intn(200))}
		case 5:
			base["type"] = "nth_visit"
			base["params"] = map[string]any{"visit_number": 3, "discount": int64(25 + rng.Intn(150))}
		case 6:
			base["type"] = "once_per_30_days"
			base["params"] = map[string]any{"discount": int64(25 + rng.Intn(180))}
		}
		rule = base
		rules = append(rules, rule)
	}
	return rules, nil
}

func generatedCart(seed int64, lineCount int) []cartLine {
	rng := rand.New(rand.NewSource(seed))
	lines := make([]cartLine, lineCount)
	for i := range lines {
		lines[i] = cartLine{ID: fmtLine(i), ItemID: fmtItem(i % 40), CategoryIDs: []string{fmtCategory(i % 8)}, Quantity: 1 + rng.Intn(2), UnitPrice: int64(125 + rng.Intn(2500))}
	}
	return lines
}

func generateArtifacts(stateDir string) error {
	rules, err := generateRuleSet(20261204, 500)
	if err != nil {
		return err
	}
	carts := make([][]cartLine, 12)
	for i := range carts {
		carts[i] = generatedCart(int64(20261204+i), 30)
	}
	adversarial := make([][]cartLine, 8)
	for i := range adversarial {
		price := int64(2000 + i)
		adversarial[i] = []cartLine{{ID: "shirt-line", ItemID: "shirt", Quantity: 2, UnitPrice: price}, {ID: "cap-line", ItemID: "cap", Quantity: 1, UnitPrice: 1000}}
	}
	data := map[string]any{"seed": 20261204, "rules": rules, "random_carts": carts, "adversarial_carts": adversarial}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stateDir, "generated.json"), raw, 0o644)
}

func fmtItem(n int) string     { return "item-" + twoDigits(n) }
func fmtRule(n int) string     { return "rule-" + fourDigits(n) }
func fmtLine(n int) string     { return "line-" + twoDigits(n) }
func fmtCategory(n int) string { return "category-" + twoDigits(n) }
func fmtGroup(n int) string    { return "group-" + twoDigits(n) }
func twoDigits(n int) string {
	if n < 10 {
		return "0" + itoa(n)
	}
	return itoa(n)
}
func fourDigits(n int) string {
	s := itoa(n)
	for len(s) < 4 {
		s = "0" + s
	}
	return s
}
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
