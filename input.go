// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const maxInputSize = 8 * 1024 * 1024

func decodeOrder(reader io.Reader) (EDIOrder, error) {
	var order EDIOrder
	data, err := io.ReadAll(io.LimitReader(reader, maxInputSize+1))
	if err != nil {
		return order, fmt.Errorf("read order: %w", err)
	}
	if len(data) > maxInputSize {
		return order, fmt.Errorf("order exceeds %d bytes", maxInputSize)
	}
	if !utf8.Valid(data) {
		return order, fmt.Errorf("input is not valid UTF-8 JSON")
	}

	// encoding/json normally accepts duplicate keys (last value wins).
	// Reject them, including case aliases, before typed decoding.
	scanner := json.NewDecoder(bytes.NewReader(data))
	scanner.UseNumber()
	if err := checkJSONValue(scanner, 0); err != nil {
		return order, err
	}
	if _, err := scanner.Token(); err != io.EOF {
		return order, fmt.Errorf("expected exactly one JSON document")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&order); err != nil {
		return order, fmt.Errorf("decode order: %w", err)
	}
	return order, nil
}

func checkJSONValue(decoder *json.Decoder, depth int) error {
	if depth > 64 {
		return fmt.Errorf("JSON nesting exceeds 64 levels")
	}
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		seen := map[string]bool{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok {
				return fmt.Errorf("expected JSON object key")
			}
			normalized := strings.ToLower(name)
			if seen[normalized] {
				return fmt.Errorf("duplicate JSON field %q", name)
			}
			seen[normalized] = true
			if err := checkJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err := checkJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unexpected JSON delimiter")
	}
	_, err = decoder.Token()
	return err
}
