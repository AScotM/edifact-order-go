// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
)

const maxItems = 10000

type Address struct {
	Name       string   `json:"name"`
	Lines      []string `json:"lines,omitempty"`
	ID         string   `json:"id,omitempty"`
	IDType     string   `json:"id_type,omitempty"`
	City       string   `json:"city,omitempty"`
	Region     string   `json:"region,omitempty"`
	PostalCode string   `json:"postal_code,omitempty"`
	Country    string   `json:"country,omitempty"`
}

type EDIOrderItem struct {
	LineNumber       int     `json:"line_number"`
	BuyerItemCode    string  `json:"buyer_item_code"`
	SupplierItemCode string  `json:"supplier_item_code,omitempty"`
	Quantity         Decimal `json:"quantity"`
	UnitPrice        Decimal `json:"unit_price"`
	UnitOfMeasure    string  `json:"unit_of_measure,omitempty"`
	Description      string  `json:"description,omitempty"`
	TaxRate          Decimal `json:"tax_rate,omitempty"`
	Amount           Decimal `json:"amount,omitempty"`
	DeliveryDate     string  `json:"delivery_date,omitempty"`
}

type EDIOrder struct {
	InterchangeSenderID    string         `json:"interchange_sender_id"`
	InterchangeReceiverID  string         `json:"interchange_receiver_id"`
	InterchangeControlRef  string         `json:"interchange_control_ref"`
	MessageRefNumber       string         `json:"message_ref_number"`
	OrderNumber            string         `json:"order_number"`
	PreparationTime        string         `json:"preparation_time"`
	OrderDate              string         `json:"order_date"`
	Currency               string         `json:"currency"`
	Buyer                  Address        `json:"buyer"`
	Seller                 Address        `json:"seller"`
	Delivery               *Address       `json:"delivery,omitempty"`
	Invoice                *Address       `json:"invoice,omitempty"`
	DeliveryDate           string         `json:"delivery_date,omitempty"`
	DeliveryTerms          string         `json:"delivery_terms,omitempty"`
	DeliveryTermsCode      string         `json:"delivery_terms_code,omitempty"`
	PaymentTerms           string         `json:"payment_terms,omitempty"`
	PaymentTermsCode       string         `json:"payment_terms_code,omitempty"`
	PaymentDays            *int           `json:"payment_days,omitempty"`
	TransportMode          string         `json:"transport_mode,omitempty"`
	TransportModeCode      string         `json:"transport_mode_code,omitempty"`
	Items                  []EDIOrderItem `json:"items"`
	TotalAmount            Decimal        `json:"total_amount,omitempty"`
	TotalLines             *int           `json:"total_lines,omitempty"`
	TotalQuantity          Decimal        `json:"total_quantity,omitempty"`
	TestIndicator          int            `json:"test_indicator,omitempty"`
	AssociationCode        string         `json:"association_code,omitempty"`
}

type calculatedLine struct {
	Quantity  string
	Price     string
	Amount    string
	TaxRate   string
	Delivery  string
}

type calculatedOrder struct {
	PreparedAt   time.Time
	Date         string
	Delivery     string
	Lines        []calculatedLine
	Total        string
}

var codePattern = regexp.MustCompile(`^[A-Z0-9]+$`)
var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
var countryPattern = regexp.MustCompile(`^[A-Z]{2}$`)

func textField(field, text string, maximum int, required bool) error {
	if (required || text != "") && strings.TrimSpace(text) == "" {
		return fmt.Errorf("%s: required", field)
	}
	if len(text) > maximum {
		return fmt.Errorf("%s: exceeds %d characters", field, maximum)
	}
	// Intentional printable ASCII subset of UNOC. No silent transliteration.
	for i := 0; i < len(text); i++ {
		if text[i] < 32 || text[i] > 126 {
			return fmt.Errorf("%s: only printable ASCII is supported", field)
		}
	}
	return nil
}

func codeField(field, code string, maximum int) error {
	if code == "" {
		return nil
	}
	if len(code) > maximum || !codePattern.MatchString(code) {
		return fmt.Errorf("%s: expected up to %d uppercase letters/digits", field, maximum)
	}
	return nil
}

func parseDate(field, value string, required bool) (string, error) {
	if value == "" && !required {
		return "", nil
	}
	date, err := time.Parse("2006-01-02", value)
	if err != nil || date.Year() < 1 || date.Year() > 9999 {
		return "", fmt.Errorf("%s: expected a valid YYYY-MM-DD date", field)
	}
	return date.Format("20060102"), nil
}

func (a Address) validate(field string) error {
	if strings.TrimSpace(a.ID) == "" && strings.TrimSpace(a.Name) == "" {
		return fmt.Errorf("%s: provide a name or party identifier", field)
	}
	for _, spec := range []struct {
		name string
		value string
		size int
	}{
		{"name", a.Name, 70}, {"id", a.ID, 35},
		{"city", a.City, 35}, {"region", a.Region, 9},
		{"postal_code", a.PostalCode, 9},
	} {
		if err := textField(field+"."+spec.name, spec.value, spec.size, false); err != nil {
			return err
		}
	}
	if a.IDType != "" && strings.TrimSpace(a.ID) == "" {
		return fmt.Errorf("%s.id_type requires id", field)
	}
	if err := codeField(field+".id_type", a.IDType, 3); err != nil {
		return err
	}
	if a.Country != "" && !countryPattern.MatchString(a.Country) {
		return fmt.Errorf("%s.country: expected a two-letter uppercase country code", field)
	}
	if len(a.Lines) > 4 {
		return fmt.Errorf("%s.lines: at most four street lines", field)
	}
	for i, line := range a.Lines {
		if err := textField(fmt.Sprintf("%s.lines[%d]", field, i), line, 35, true); err != nil {
			return err
		}
	}
	return nil
}

func (o EDIOrder) Validate() error {
	_, err := o.calculate()
	return err
}

func (o EDIOrder) calculate() (*calculatedOrder, error) {
	for _, spec := range []struct {
		name string
		value string
		size int
	}{
		{"interchange_sender_id", o.InterchangeSenderID, 35},
		{"interchange_receiver_id", o.InterchangeReceiverID, 35},
		{"interchange_control_ref", o.InterchangeControlRef, 14},
		{"message_ref_number", o.MessageRefNumber, 14},
		{"order_number", o.OrderNumber, 35},
	} {
		if err := textField(spec.name, spec.value, spec.size, true); err != nil {
			return nil, err
		}
	}
	prepared, err := time.Parse(time.RFC3339, o.PreparationTime)
	if err != nil {
		return nil, fmt.Errorf("preparation_time: expected RFC3339 timestamp")
	}
	prepared = prepared.UTC()
	if prepared.Year() < 2000 || prepared.Year() > 2099 {
		return nil, fmt.Errorf("preparation_time: UNB two-digit year profile supports 2000-2099")
	}
	date, err := parseDate("order_date", o.OrderDate, true)
	if err != nil {
		return nil, err
	}
	delivery, err := parseDate("delivery_date", o.DeliveryDate, false)
	if err != nil {
		return nil, err
	}
	if !currencyPattern.MatchString(o.Currency) {
		return nil, fmt.Errorf("currency: expected a three-letter uppercase currency code")
	}
	if o.TestIndicator != 0 && o.TestIndicator != 1 {
		return nil, fmt.Errorf("test_indicator: expected 0 or 1")
	}
	if err := codeField("association_code", o.AssociationCode, 6); err != nil {
		return nil, err
	}
	for _, party := range []struct {
		name string
		value *Address
	}{
		{"buyer", &o.Buyer}, {"seller", &o.Seller},
		{"delivery", o.Delivery}, {"invoice", o.Invoice},
	} {
		if party.value != nil {
			if err := party.value.validate(party.name); err != nil {
				return nil, err
			}
		}
	}

	for _, spec := range []struct {
		name string
		value string
		size int
	}{
		{"delivery_terms_code", o.DeliveryTermsCode, 3},
		{"payment_terms_code", o.PaymentTermsCode, 17},
		{"transport_mode_code", o.TransportModeCode, 3},
	} {
		if err := codeField(spec.name, spec.value, spec.size); err != nil {
			return nil, err
		}
	}
	for _, spec := range []struct {
		name string
		value string
		size int
	}{
		{"delivery_terms", o.DeliveryTerms, 70},
		{"payment_terms", o.PaymentTerms, 70},
		{"transport_mode", o.TransportMode, 17},
	} {
		if err := textField(spec.name, spec.value, spec.size, false); err != nil {
			return nil, err
		}
	}
	if o.PaymentTerms != "" && o.PaymentTermsCode == "" {
		return nil, fmt.Errorf("payment_terms requires payment_terms_code; alternatively use payment_days")
	}
	if o.PaymentDays != nil && (*o.PaymentDays < 0 || *o.PaymentDays > 999) {
		return nil, fmt.Errorf("payment_days must be between 0 and 999")
	}
	if len(o.Items) == 0 || len(o.Items) > maxItems {
		return nil, fmt.Errorf("items: expected 1 to %d lines", maxItems)
	}
	if o.TotalLines != nil && *o.TotalLines != len(o.Items) {
		return nil, fmt.Errorf("total_lines does not match number of items")
	}

	result := &calculatedOrder{
		PreparedAt: prepared, Date: date, Delivery: delivery,
		Lines: make([]calculatedLine, 0, len(o.Items)),
	}
	total := new(big.Int)
	totalQuantity := new(big.Rat)
	seen := make(map[int]bool, len(o.Items))
	for index, item := range o.Items {
		field := fmt.Sprintf("items[%d]", index)
		if item.LineNumber < 1 || item.LineNumber > 999999 || seen[item.LineNumber] {
			return nil, fmt.Errorf("%s.line_number: expected unique value 1-999999", field)
		}
		seen[item.LineNumber] = true
		if err := textField(field+".buyer_item_code", item.BuyerItemCode, 35, true); err != nil {
			return nil, err
		}
		if err := textField(field+".supplier_item_code", item.SupplierItemCode, 35, false); err != nil {
			return nil, err
		}
		if err := textField(field+".description", item.Description, 70, false); err != nil {
			return nil, err
		}
		if err := codeField(field+".unit_of_measure", item.UnitOfMeasure, 3); err != nil {
			return nil, err
		}
		quantity, q, err := parseDecimal(item.Quantity, 15, 6)
		if err != nil || quantity.Sign() <= 0 {
			return nil, fmt.Errorf("%s.quantity: expected positive decimal, up to 15 digits and 6 decimal places", field)
		}
		price, p, err := parseDecimal(item.UnitPrice, 15, 6)
		if err != nil {
			return nil, fmt.Errorf("%s.unit_price: %w", field, err)
		}
		cents := roundCents(new(big.Rat).Mul(quantity, price))
		if len(cents.String()) > 18 {
			return nil, fmt.Errorf("%s.amount: exceeds monetary field size", field)
		}
		if err := checkMoney(field+".amount", item.Amount, cents); err != nil {
			return nil, err
		}
		tax := ""
		if item.TaxRate != "" {
			rate, normalized, err := parseDecimal(item.TaxRate, 9, 6)
			if err != nil || rate.Cmp(big.NewRat(100, 1)) > 0 {
				return nil, fmt.Errorf("%s.tax_rate: expected VAT percentage 0-100", field)
			}
			tax = normalized
		}
		lineDelivery, err := parseDate(field+".delivery_date", item.DeliveryDate, false)
		if err != nil {
			return nil, err
		}
		result.Lines = append(result.Lines, calculatedLine{
			Quantity: q, Price: p, Amount: formatCents(cents), TaxRate: tax, Delivery: lineDelivery,
		})
		total.Add(total, cents)
		totalQuantity.Add(totalQuantity, quantity)
	}
	if len(total.String()) > 18 {
		return nil, fmt.Errorf("total_amount exceeds monetary field size")
	}
	if err := checkMoney("total_amount", o.TotalAmount, total); err != nil {
		return nil, err
	}
	if o.TotalQuantity != "" {
		q, _, err := parseDecimal(o.TotalQuantity, 18, 6)
		if err != nil || q.Cmp(totalQuantity) != 0 {
			return nil, fmt.Errorf("total_quantity does not match line quantities")
		}
	}
	result.Total = formatCents(total)
	return result, nil
}
