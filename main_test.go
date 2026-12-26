// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func loadExample(t *testing.T) EDIOrder {
	t.Helper()
	data, err := os.ReadFile("examples/order.json")
	if err != nil {
		t.Fatal(err)
	}
	order, err := decodeOrder(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return order
}

func separatorsForTest(t *testing.T, value string) Separators {
	t.Helper()
	s, err := parseUNA(value)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestGoldenOrder(t *testing.T) {
	order := loadExample(t)
	content, err := Generate(context.Background(), order, separatorsForTest(t, defaultUNA), true)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("examples/order.pretty.edi")
	if err != nil {
		t.Fatal(err)
	}
	if content != string(want) {
		t.Fatalf("generated order differs from golden fixture:\n%s", content)
	}
	lines := strings.Split(strings.TrimSpace(content), "\n")
	if !strings.HasPrefix(lines[2], "UNH+") {
		t.Fatal("expected message header after UNA and UNB")
	}
	trailer := strings.Split(strings.TrimSuffix(lines[len(lines)-2], "'"), "+")
	count, err := strconv.Atoi(trailer[1])
	if err != nil || count != len(lines)-3 {
		t.Fatalf("incorrect UNT count: %v", trailer)
	}
	if !strings.HasSuffix(content, "UNZ+1+INT00001'\n") {
		t.Fatal("interchange trailer mismatch")
	}
}

func TestExactAmountsAndHalfUp(t *testing.T) {
	order := loadExample(t)
	order.Items = []EDIOrderItem{
		{LineNumber: 1, BuyerItemCode: "A", Quantity: "3", UnitPrice: "0.335", Amount: "1.01"},
		{LineNumber: 2, BuyerItemCode: "B", Quantity: "0.1", UnitPrice: "0.2", Amount: "0.02"},
	}
	order.TotalAmount = "1.03"
	order.TotalQuantity = "3.1"
	calc, err := order.calculate()
	if err != nil {
		t.Fatal(err)
	}
	if calc.Total != "1.03" || calc.Lines[0].Amount != "1.01" ||
		calc.Lines[1].Amount != "0.02" || calc.Lines[0].Price != "0.335" {
		t.Fatalf("wrong exact calculations: %+v", calc)
	}
	order.Items[0].Amount = "1.00"
	if err := order.Validate(); err == nil {
		t.Fatal("incorrect line amount was accepted")
	}
}

func TestOptionalTotals(t *testing.T) {
	order := loadExample(t)
	order.TotalAmount = ""
	order.TotalQuantity = ""
	order.TotalLines = nil
	for i := range order.Items {
		order.Items[i].Amount = ""
	}
	calc, err := order.calculate()
	if err != nil || calc.Total != "754.95" {
		t.Fatalf("could not calculate omitted totals: %v", err)
	}
}

func TestInvalidOrders(t *testing.T) {
	tests := []struct {
		name string
		change func(*EDIOrder)
	}{
		{"duplicate line", func(o *EDIOrder) { o.Items[1].LineNumber = o.Items[0].LineNumber }},
		{"zero quantity", func(o *EDIOrder) { o.Items[0].Quantity = "0" }},
		{"negative price", func(o *EDIOrder) { o.Items[0].UnitPrice = "-1" }},
		{"too precise", func(o *EDIOrder) { o.Items[0].Quantity = "0.0000001" }},
		{"bad total", func(o *EDIOrder) { o.TotalAmount = "999" }},
		{"bad date", func(o *EDIOrder) { o.OrderDate = "2026-02-30" }},
		{"invalid encoding", func(o *EDIOrder) { o.Buyer.Name = "Žalias" }},
		{"control character", func(o *EDIOrder) { o.OrderNumber = "PO\nX" }},
		{"empty seller", func(o *EDIOrder) { o.Seller = Address{} }},
		{"tax greater than 100", func(o *EDIOrder) { o.Items[0].TaxRate = "101" }},
		{"missing payment code", func(o *EDIOrder) { o.PaymentTerms = "Net 30" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			order := loadExample(t)
			test.change(&order)
			if err := order.Validate(); err == nil {
				t.Fatal("invalid order accepted")
			}
		})
	}
}

func TestCustomUNAAndEscaping(t *testing.T) {
	s := separatorsForTest(t, ";*,! ~")
	order := loadExample(t)
	order.Items[0].Description = "A*B;C!D~E"
	content, err := Generate(context.Background(), order, s, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		"UNA;*,! ~\n",
		"IMD*F**;;;A!*B!;C!!D!~E~",
		"MOA*203;255,00~",
		"MOA*79;754,95~",
		"UNZ*1*INT00001~",
	} {
		if !strings.Contains(content, fragment) {
			t.Fatalf("missing %q in generated output: %s", fragment, content)
		}
	}
	for _, invalid := range []string{"", ":+.?*'", "++ .?'", "A+ .?'", ":+x? '"} {
		if _, err := parseUNA(invalid); err == nil {
			t.Fatalf("invalid UNA accepted: %q", invalid)
		}
	}
}

func TestDefaultReleaseEscaping(t *testing.T) {
	s := separatorsForTest(t, defaultUNA)
	encoded, err := s.segment("IMD", scalar("F"), scalar(""), composite("", "", "", "A?B+C:D'E"))
	if err != nil {
		t.Fatal(err)
	}
	if encoded != "IMD+F++:::A??B?+C?:D?'E'" {
		t.Fatalf("unexpected escaping: %s", encoded)
	}
}

func TestStrictJSON(t *testing.T) {
	for _, raw := range []string{
		`{"order_number":"a","order_number":"b"}`,
		`{"order_number":"a","ORDER_NUMBER":"b"}`,
		`{"buyer":{"name":"a","name":"b"}}`,
		`{"unknown_field":1}`,
		`{"items":[{"quantity":1e2}]}`,
		`{"items":[{"quantity":-1}]}`,
		`{} {}`,
	} {
		if _, err := decodeOrder(strings.NewReader(raw)); err == nil {
			t.Fatalf("invalid JSON input accepted: %s", raw)
		}
	}
	order, err := decodeOrder(strings.NewReader(`{"items":[{"quantity":0.1,"unit_price":"0.2"}]}`))
	if err != nil || order.Items[0].Quantity != "0.1" || order.Items[0].UnitPrice != "0.2" {
		t.Fatalf("decimal tokens were not preserved: %v", err)
	}
}

func TestAtomicNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "order.edi")
	if err := publish(context.Background(), path, "original"); err != nil {
		t.Fatal(err)
	}
	if err := publish(context.Background(), path, "replacement"); err == nil {
		t.Fatal("existing destination overwritten")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "original" {
		t.Fatalf("destination changed: %q, %v", data, err)
	}
	stat, err := os.Stat(path)
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("output is not private")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary output not cleaned up: %v", entries)
	}
}

func TestCancelledGenerationAndPublish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	order := loadExample(t)
	if _, err := Generate(ctx, order, separatorsForTest(t, defaultUNA), false); err == nil {
		t.Fatal("cancelled generation succeeded")
	}
	path := filepath.Join(t.TempDir(), "order.edi")
	if err := publish(ctx, path, "data"); err == nil {
		t.Fatal("cancelled publication succeeded")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("cancelled publication created file")
	}
}

type shortWriter struct{}
func (shortWriter) Write(data []byte) (int, error) {
	return len(data)/2, nil
}

func TestShortWrite(t *testing.T) {
	if err := writeComplete(shortWriter{}, "hello"); err != io.ErrShortWrite {
		t.Fatalf("short write not detected: %v", err)
	}
}

func TestCLI(t *testing.T) {
	data, err := os.ReadFile("examples/order.json")
	if err != nil {
		t.Fatal(err)
	}
	var out, diagnostics bytes.Buffer
	ctx := context.Background()
	if code := run(ctx, []string{"--input", "-", "--pretty"}, bytes.NewReader(data), &out, &diagnostics); code != 0 {
		t.Fatalf("exit %d: %s", code, diagnostics.String())
	}
	if !strings.HasPrefix(out.String(), "UNA:+.? '\nUNB+") || diagnostics.Len() != 0 {
		t.Fatal("stdout is not a clean EDI stream")
	}
	out.Reset()
	destination := filepath.Join(t.TempDir(), "validation.edi")
	args := []string{"--input", "-", "--output", destination, "--validate"}
	if code := run(ctx, args, bytes.NewReader(data), &out, &diagnostics); code != 0 {
		t.Fatalf("validate exit %d: %s", code, diagnostics.String())
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("validate mode created output")
	}
	if code := run(ctx, []string{"--input", "-"}, strings.NewReader("{}"),
		&out, &diagnostics); code != 2 {
		t.Fatalf("invalid order returned %d", code)
	}
}

func TestNoLineBreaksByDefault(t *testing.T) {
	edi, err := Generate(context.Background(), loadExample(t), separatorsForTest(t, defaultUNA), false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(edi, "\n") || !strings.HasSuffix(edi, "'") {
		t.Fatalf("unexpected whitespace: %q", edi)
	}
}
