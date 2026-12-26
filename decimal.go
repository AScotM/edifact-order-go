// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strings"
)

// Decimal preserves the exact input spelling. No binary floating-point
// arithmetic is used. JSON may contain a string or an ordinary decimal number.
type Decimal string

var decimalPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func (d *Decimal) UnmarshalJSON(data []byte) error {
	var text string
	if len(data) > 0 && data[0] == '"' {
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
	} else {
		text = string(data)
	}
	if !decimalPattern.MatchString(text) || len(text) > 25 {
		return fmt.Errorf("expected a nonnegative decimal without exponent")
	}
	*d = Decimal(text)
	return nil
}

// parseDecimal validates field precision and returns a normalized spelling.
func parseDecimal(d Decimal, maxDigits, maxScale int) (*big.Rat, string, error) {
	raw := string(d)
	if !decimalPattern.MatchString(raw) {
		return nil, "", fmt.Errorf("expected a nonnegative decimal")
	}
	whole, fraction, _ := strings.Cut(raw, ".")
	if len(whole)+len(fraction) > maxDigits || len(fraction) > maxScale {
		return nil, "", fmt.Errorf("decimal exceeds %d digits or %d fractional digits", maxDigits, maxScale)
	}
	r, ok := new(big.Rat).SetString(raw)
	if !ok {
		return nil, "", fmt.Errorf("invalid decimal")
	}
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	fraction = strings.TrimRight(fraction, "0")
	if fraction != "" {
		whole += "." + fraction
	}
	return r, whole, nil
}

// roundCents rounds a nonnegative rational to two decimal places, half up.
func roundCents(r *big.Rat) *big.Int {
	numerator := new(big.Int).Mul(r.Num(), big.NewInt(100))
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(numerator, r.Denom(), remainder)
	if new(big.Int).Lsh(remainder, 1).Cmp(r.Denom()) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	return quotient
}

func formatCents(cents *big.Int) string {
	s := cents.String()
	for len(s) < 3 {
		s = "0" + s
	}
	return s[:len(s)-2] + "." + s[len(s)-2:]
}

func checkMoney(field string, provided Decimal, expected *big.Int) error {
	if provided == "" {
		return nil
	}
	value, _, err := parseDecimal(provided, 18, 2)
	if err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	if value.Cmp(new(big.Rat).SetFrac(expected, big.NewInt(100))) != 0 {
		return fmt.Errorf("%s: expected %s", field, formatCents(expected))
	}
	return nil
}
