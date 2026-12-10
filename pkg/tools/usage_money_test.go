// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import "testing"

func TestFormatUsageMoney_MatchesTheDashboard(t *testing.T) {
	for _, tc := range []struct {
		amount   string
		decimals int
		want     string
	}{
		{"1240.5800000000", 2, "$1,240.58"},
		{"1234567.0000000000", 2, "$1,234,567.00"},
		{"0.0050000000", 2, "$0.01"},
		{"0.0049999999", 2, "$0.00"},
		{"-1.0050000000", 2, "-$1.01"},
		{"-0.0010000000", 2, "$0.00"},
		{"0.2031000000", 3, "$0.203"},
		{"0.0992233009", 3, "$0.099"},
		{"NaN", 2, "—"},
		{"1e3", 3, "—"},
		{"1.2345678901", 12, "$1.2345678901"},
		{"1.5000000000", -1, "$2"},
		{"0.00000000015", 10, "$0.0000000002"},
	} {
		if got := formatUsageMoney(tc.amount, tc.decimals); got != tc.want {
			t.Errorf("formatUsageMoney(%q, %d) = %q, want %q", tc.amount, tc.decimals, got, tc.want)
		}
	}
}

func TestFormatUsageMoneyWithFloor_MatchesTheDashboard(t *testing.T) {
	for _, tc := range []struct {
		amount   string
		decimals int
		want     string
	}{
		{"1240.5800000000", 4, "$1,240.5800"},
		{"0.0041837000", 4, "$0.0042"},
		{"0.0000500000", 4, "$0.0001"},
		{"0.0000499999", 4, "<$0.0001"},
		{"0.0000000000", 4, "$0.0000"},
		{"NaN", 4, "—"},
		{"0.0049999999", 2, "<$0.01"},
		{"0.0050000000", 2, "$0.01"},
	} {
		if got := formatUsageMoneyWithFloor(tc.amount, tc.decimals); got != tc.want {
			t.Errorf("formatUsageMoneyWithFloor(%q, %d) = %q, want %q", tc.amount, tc.decimals, got, tc.want)
		}
	}
}

func TestFormatBudgetMoney_MatchesTheDashboard(t *testing.T) {
	for amount, want := range map[string]string{"450.0000000000": "$450", "2400.5000000000": "$2,400.50"} {
		if got := formatBudgetMoney(amount); got != want {
			t.Errorf("formatBudgetMoney(%q) = %q, want %q", amount, got, want)
		}
	}
}

func TestFormatUsagePercent_MatchesTheDashboard(t *testing.T) {
	for _, tc := range []struct {
		percent float64
		want    string
	}{
		{79.96, "79.9%"}, {91.62222222222223, "91.6%"}, {36, "36.0%"}, {0, "0.0%"},
		{104.4, "104.4%"}, {0.29, "0.2%"}, {57.3, "57.3%"}, {-17.36, "-17.3%"}, {-0.04, "0.0%"},
		{79.99999999999999, "80.0%"}, {-79.99999999999999, "-80.0%"}, {0.57 * 100, "57.0%"}, {79.9999, "79.9%"},
	} {
		if got := formatUsagePercent(tc.percent); got != tc.want {
			t.Errorf("formatUsagePercent(%v) = %q, want %q", tc.percent, got, tc.want)
		}
	}
}

func TestParseUsageMoney_RoundsPastTheTenthDigitHalfUp(t *testing.T) {
	for amount, want := range map[string]string{
		"1240.5800000000": "1240.5800000000",
		"-0.0000000001":   "-0.0000000001",
		"0.00000000014":   "0.0000000001",
		"0.00000000015":   "0.0000000002",
		"-0.00000000015":  "-0.0000000002",
	} {
		scaled, ok := parseUsageMoney(amount)
		if !ok || toUsageMoney(scaled) != want {
			t.Errorf("parseUsageMoney(%q) = %v, %v; want %s", amount, scaled, ok, want)
		}
	}
	if _, ok := parseUsageMoney("1e3"); ok {
		t.Error(`parseUsageMoney("1e3") parsed, want it refused`)
	}
}
