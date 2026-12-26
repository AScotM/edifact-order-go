// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

const version = "2.0.0"

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("edifact-order", flag.ContinueOnError)
	flags.SetOutput(stderr)
	input := flags.String("input", "", "JSON order file, or - for stdin")
	output := flags.String("output", "-", "new EDI output file, or - for stdout")
	una := flags.String("una", defaultUNA, "six UNA service characters")
	pretty := flags.Bool("pretty", false, "add LF between segments for human review")
	validate := flags.Bool("validate", false, "validate and encode without publishing")
	showVersion := flags.Bool("version", false, "print version")
	flags.Usage = func() {
		fmt.Fprintf(stderr, "EDIFACT Order Go %s\nUsage: edifact-order --input order.json [--output order.edi]\n", version)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 1
	}
	if *showVersion {
		fmt.Fprintln(stdout, version)
		return 0
	}
	if flags.NArg() != 0 || *input == "" || *output == "" {
		flags.Usage()
		return 1
	}
	separators, err := parseUNA(*una)
	if err != nil {
		fmt.Fprintln(stderr, "input error:", err)
		return 1
	}

	var reader io.Reader = stdin
	if *input != "-" {
		file, err := os.Open(*input)
		if err != nil {
			fmt.Fprintln(stderr, "input error:", err)
			return 2
		}
		defer file.Close()
		reader = file
	}
	order, err := decodeOrder(reader)
	if err != nil {
		fmt.Fprintln(stderr, "input error:", err)
		return 2
	}
	content, err := Generate(ctx, order, separators, *pretty)
	if err != nil {
		fmt.Fprintln(stderr, "generation error:", err)
		return 2
	}
	if *validate {
		fmt.Fprintln(stdout, "Valid order; EDIFACT encoding successful.")
		return 0
	}
	if *output == "-" {
		err = writeComplete(stdout, content)
	} else {
		err = publish(ctx, *output, content)
		if err == nil {
			fmt.Fprintf(stderr, "Published %q\n", *output)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "output error:", err)
		return 3
	}
	return 0
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
