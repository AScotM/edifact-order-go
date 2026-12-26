// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// publish creates the destination only after writing, syncing and closing a
// private file in the same directory. Hard linking is atomic and never
// replaces an existing destination. No unsafe overwrite fallback is used.
func publish(ctx context.Context, path, content string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	directory := filepath.Dir(path)
	temp, err := os.CreateTemp(directory, ".edifact-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary output: %w", err)
	}
	name := temp.Name()
	defer os.Remove(name)
	defer temp.Close()

	if err := writeComplete(temp, content); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("sync temporary output: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary output: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Link(name, path); err != nil {
		return fmt.Errorf("publish %q (destination must not exist): %w", path, err)
	}
	return nil
}

func writeComplete(writer io.Writer, text string) error {
	n, err := io.WriteString(writer, text)
	if err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	if n != len(text) {
		return io.ErrShortWrite
	}
	return nil
}
