// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const (
	defaultUNA = ":+.? '"
	maxSegmentLength = 1000
)

type Separators struct {
	Component byte
	Element byte
	Decimal byte
	Release byte
	Terminator byte
}

func parseUNA(value string) (Separators, error) {
	if len(value) != 6 || value[4] != ' ' || (value[2] != '.' && value[2] != ',') {
		return Separators{}, fmt.Errorf("UNA must contain six characters: component, element, decimal, release, space, terminator")
	}
	seen := map[byte]bool{}
	for i := 0; i < len(value); i++ {
		if i == 4 {
			continue
		}
		c := value[i]
		if c < 33 || c > 126 || c >= '0' && c <= '9' ||
			c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || seen[c] {
			return Separators{}, fmt.Errorf("UNA service characters must be distinct printable ASCII punctuation")
		}
		seen[c] = true
	}
	return Separators{
		Component: value[0], Element: value[1], Decimal: value[2],
		Release: value[3], Terminator: value[5],
	}, nil
}

func (s Separators) advice() string {
	return "UNA" + string([]byte{s.Component, s.Element, s.Decimal, s.Release, ' ', s.Terminator})
}

func (s Separators) escape(value string) string {
	var result strings.Builder
	result.Grow(len(value))
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == s.Release || c == s.Component || c == s.Element || c == s.Terminator {
			result.WriteByte(s.Release)
		}
		result.WriteByte(c)
	}
	return result.String()
}

func (s Separators) number(value string) string {
	if s.Decimal == '.' {
		return value
	}
	return strings.ReplaceAll(value, ".", string(s.Decimal))
}

type element []string

func scalar(value string) element {
	return element{value}
}

func composite(parts ...string) element {
	return element(parts)
}

func splitText(text string, width int) []string {
	var parts []string
	for len(text) > width {
		parts = append(parts, text[:width])
		text = text[width:]
	}
	if text != "" {
		parts = append(parts, text)
	}
	return parts
}

func (s Separators) segment(tag string, elements ...element) (string, error) {
	// Preserve significant empty elements/components, omit only trailing empties.
	encoded := make([]string, len(elements))
	for i, parts := range elements {
		n := len(parts)
		for n > 0 && parts[n-1] == "" {
			n--
		}
		escaped := make([]string, n)
		for j := 0; j < n; j++ {
			escaped[j] = s.escape(parts[j])
		}
		encoded[i] = strings.Join(escaped, string(s.Component))
	}
	n := len(encoded)
	for n > 0 && encoded[n-1] == "" {
		n--
	}
	value := tag
	if n > 0 {
		value += string(s.Element) + strings.Join(encoded[:n], string(s.Element))
	}
	value += string(s.Terminator)
	if len(value) > maxSegmentLength {
		return "", fmt.Errorf("%s exceeds %d encoded bytes", tag, maxSegmentLength)
	}
	return value, nil
}

type segmentList struct {
	ctx context.Context
	separators Separators
	values []string
	err error
}

func (l *segmentList) add(tag string, elements ...element) {
	if l.err != nil {
		return
	}
	if err := l.ctx.Err(); err != nil {
		l.err = err
		return
	}
	value, err := l.separators.segment(tag, elements...)
	if err != nil {
		l.err = err
		return
	}
	l.values = append(l.values, value)
}

func (l *segmentList) date(qualifier, date string) {
	if date != "" {
		l.add("DTM", composite(qualifier, date, "102"))
	}
}

func (l *segmentList) address(qualifier string, a Address) {
	l.add("NAD", scalar(qualifier), composite(a.ID, "", a.IDType),
		scalar(""), composite(splitText(a.Name, 35)...), composite(a.Lines...),
		scalar(a.City), scalar(a.Region), scalar(a.PostalCode), scalar(a.Country))
}

// Generate returns one complete interchange. Validation precedes encoding;
// failures never produce a partial interchange. D.96A and syntax UNOC:3 are
// intentionally fixed. The caller must validate partner-specific code lists.
func Generate(ctx context.Context, o EDIOrder, separators Separators, pretty bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Check the public struct as well as CLI arguments.
	if _, err := parseUNA(separators.advice()[3:]); err != nil {
		return "", err
	}
	calc, err := o.calculate()
	if err != nil {
		return "", err
	}
	l := segmentList{ctx: ctx, separators: separators, values: []string{separators.advice()}}
	// S004 is a composite date/time. Test indicator is UNB's 11th element.
	test := ""
	if o.TestIndicator == 1 {
		test = "1"
	}
	l.add("UNB", composite("UNOC", "3"), scalar(o.InterchangeSenderID),
		scalar(o.InterchangeReceiverID),
		composite(calc.PreparedAt.Format("060102"), calc.PreparedAt.Format("1504")),
		scalar(o.InterchangeControlRef),
		scalar(""), scalar(""), scalar(""), scalar(""), scalar(""), scalar(test))

	messageStart := len(l.values)
	l.add("UNH", scalar(o.MessageRefNumber), composite("ORDERS", "D", "96A", "UN", o.AssociationCode))
	l.add("BGM", scalar("220"), scalar(o.OrderNumber), scalar("9"))
	l.date("137", calc.Date)
	l.date("2", calc.Delivery)
	l.address("BY", o.Buyer)
	l.address("SE", o.Seller)
	if o.Delivery != nil {
		l.address("DP", *o.Delivery)
	}
	if o.Invoice != nil {
		l.address("IV", *o.Invoice)
	}
	l.add("CUX", composite("2", o.Currency, "9"))

	if o.PaymentTermsCode != "" || o.PaymentDays != nil {
		terms := []string{o.PaymentTermsCode, "", ""}
		terms = append(terms, splitText(o.PaymentTerms, 35)...)
		period := element(nil)
		if o.PaymentDays != nil {
			period = composite("5", "3", "D", strconv.Itoa(*o.PaymentDays))
		}
		l.add("PAT", scalar("1"), composite(terms...), period)
	}
	if o.TransportModeCode != "" || o.TransportMode != "" {
		l.add("TDT", scalar("20"), scalar(""), composite(o.TransportModeCode, o.TransportMode))
	}
	if o.DeliveryTermsCode != "" || o.DeliveryTerms != "" {
		l.add("TOD", scalar("6"), scalar(""), composite(o.DeliveryTermsCode, "", "", o.DeliveryTerms))
	}

	for i, item := range o.Items {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line := calc.Lines[i]
		// The buyer's internal code is BP, not an asserted GTIN (EN).
		l.add("LIN", scalar(strconv.Itoa(item.LineNumber)), scalar(""), composite(item.BuyerItemCode, "BP"))
		if item.SupplierItemCode != "" {
			l.add("PIA", scalar("1"), composite(item.SupplierItemCode, "SA"))
		}
		if item.Description != "" {
			parts := append([]string{"", "", ""}, splitText(item.Description, 35)...)
			l.add("IMD", scalar("F"), scalar(""), composite(parts...))
		}
		unit := item.UnitOfMeasure
		if unit == "" {
			unit = "PCE"
		}
		l.add("QTY", composite("21", separators.number(line.Quantity), unit))
		l.date("2", line.Delivery)
		l.add("MOA", composite("203", separators.number(line.Amount)))
		l.add("PRI", composite("AAA", separators.number(line.Price)))
		if line.TaxRate != "" {
			l.add("TAX", scalar("7"), scalar("VAT"), scalar(""), scalar(""),
				composite("", "", "", separators.number(line.TaxRate)))
		}
	}

	l.add("UNS", scalar("S"))
	// Net line sum, excluding VAT. No tax-inclusive invoice total implied.
	l.add("MOA", composite("79", separators.number(calc.Total)))
	l.add("CNT", composite("2", strconv.Itoa(len(o.Items))))
	// UNT counts UNH and UNT, not UNA, UNB or UNZ.
	l.add("UNT", scalar(strconv.Itoa(len(l.values)-messageStart+1)), scalar(o.MessageRefNumber))
	l.add("UNZ", scalar("1"), scalar(o.InterchangeControlRef))

	if l.err != nil {
		return "", l.err
	}
	if pretty {
		return strings.Join(l.values, "\n") + "\n", nil
	}
	return strings.Join(l.values, ""), nil
}
