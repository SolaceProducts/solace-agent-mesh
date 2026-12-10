// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

const usageMoneyScaleDigits = 10

const usageMoneyUnreadable = "—"

var usageMoneyPattern = regexp.MustCompile(`^(-)?(\d+)(?:\.(\d+))?$`)

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

func parseUsageMoney(amount string) (scaled *big.Int, ok bool) {
	match := usageMoneyPattern.FindStringSubmatch(amount)
	if match == nil {
		return nil, false
	}
	sign, whole, fraction := match[1], match[2], match[3]
	kept := fraction
	if len(kept) > usageMoneyScaleDigits {
		kept = kept[:usageMoneyScaleDigits]
	}
	kept += strings.Repeat("0", usageMoneyScaleDigits-len(kept))
	scaled, _ = new(big.Int).SetString(whole+kept, 10)
	if len(fraction) > usageMoneyScaleDigits && fraction[usageMoneyScaleDigits] >= '5' {
		scaled.Add(scaled, big.NewInt(1))
	}
	if sign != "" {
		scaled.Neg(scaled)
	}
	return scaled, true
}

func toUsageMoney(scaled *big.Int) string {
	magnitude := new(big.Int).Abs(scaled)
	whole, fraction := new(big.Int).QuoRem(magnitude, pow10(usageMoneyScaleDigits), new(big.Int))
	sign := ""
	if scaled.Sign() < 0 {
		sign = "-"
	}
	digits := fraction.String()
	return sign + whole.String() + "." + strings.Repeat("0", usageMoneyScaleDigits-len(digits)) + digits
}

func usageMoneyPlaces(decimals int) int {
	return min(max(decimals, 0), usageMoneyScaleDigits)
}

func usageMoneyStep(decimals int) *big.Int {
	return pow10(usageMoneyScaleDigits - usageMoneyPlaces(decimals))
}

func formatUsageMoney(amount string, decimals int) string {
	scaled, ok := parseUsageMoney(amount)
	if !ok {
		return usageMoneyUnreadable
	}
	places := usageMoneyPlaces(decimals)
	step := usageMoneyStep(places)
	magnitude := new(big.Int).Abs(scaled)
	rounded := new(big.Int).Add(magnitude, new(big.Int).Quo(step, big.NewInt(2)))
	rounded.Quo(rounded, step)
	whole, fraction := new(big.Int).QuoRem(rounded, pow10(places), new(big.Int))
	out := "$" + groupThousands(whole.String())
	if places > 0 {
		digits := fraction.String()
		out += "." + strings.Repeat("0", places-len(digits)) + digits
	}
	if scaled.Sign() < 0 && rounded.Sign() != 0 {
		out = "-" + out
	}
	return out
}

func formatUsageMoneyWithFloor(amount string, decimals int) string {
	if scaled, ok := parseUsageMoney(amount); ok {
		step := usageMoneyStep(decimals)
		half := new(big.Int).Quo(step, big.NewInt(2))
		if scaled.Sign() > 0 && scaled.Cmp(half) < 0 {
			return "<" + formatUsageMoney(toUsageMoney(step), decimals)
		}
	}
	return formatUsageMoney(amount, decimals)
}

func formatBudgetMoney(amount string) string {
	return strings.TrimSuffix(formatUsageMoney(amount, 2), ".00")
}

func isZeroUsageMoney(amount string) bool {
	scaled, ok := parseUsageMoney(amount)
	return ok && scaled.Sign() == 0
}

const usagePercentEpsilon = 1e-9

func formatUsagePercent(percent float64) string {
	sign := 0.0
	switch {
	case percent > 0:
		sign = 1
	case percent < 0:
		sign = -1
	}
	tenths := int64(math.Trunc(percent*10 + sign*usagePercentEpsilon))
	return strconv.FormatFloat(float64(tenths)/10, 'f', 1, 64) + "%"
}

func groupThousands(digits string) string {
	var b strings.Builder
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}
