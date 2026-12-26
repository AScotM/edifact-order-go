# EDIFACT Order Go 2.0.0

A dependency-free Go command-line generator for a defined subset of UN/EDIFACT
D.96A ORDERS purchase orders. Read a JSON order, validate its structure and
monetary values, and produce one complete interchange.

No network calls, daemon, database, or third-party Go libraries.

## Build and test

Go 1.27 on Linux:

```bash
go version
go build -o edifact-order .
go test ./...
go vet ./...
```

All source files are ordinary, editable Go. Build the package, not just
`main.go`. The Makefile provides build, test, vet, fmt and clean targets.

## Quick start

Validate the included example before producing an interchange:

```bash
./edifact-order --input examples/order.json --validate
./edifact-order --input examples/order.json --pretty
./edifact-order --input examples/order.json --output order.edi
```

Input from stdin and EDI output to stdout:

```bash
cat examples/order.json | ./edifact-order --input -
```

The example is fictional and explicitly marked as a test interchange.

| Option | Description |
| --- | --- |
| `--input FILE` | Required UTF-8 JSON order file, or `-` for stdin. |
| `--output FILE` | New destination file; default `-` writes to stdout. |
| `--validate` | Validate and encode in memory without publishing an EDI file. |
| `--pretty` | Insert LF after each segment for human inspection only. |
| `--una STRING` | Six service characters in UNA order; default `:+.? '`. |
| `--version` | Print version. |

Default EDI output is compact and contains no line breaks. Diagnostics
go to stderr; a generated interchange on stdout is not mixed with messages.

The output directory must already exist. The destination must not exist.
The generator writes a temporary mode-0600 file in the same directory,
syncs and closes it, then publishes using a hard link. Existing files are
never overwritten. Filesystems without hard-link support return an error;
there is no non-atomic fallback. Directory metadata is not fsynced, so
atomic visibility is not the same as a crash-durability guarantee.
Use a trusted output directory. Forced termination can leave a hidden
temporary file behind.

Exit codes: 0 success, 1 invalid CLI options, 2 input/validation/generation
failure, 3 output failure.

## Input format

See `examples/order.json` for the complete example.

Required header fields:

- `interchange_sender_id`, `interchange_receiver_id` (up to 35 characters).
- `interchange_control_ref`, `message_ref_number` (up to 14 characters).
- `order_number` (up to 35 characters).
- `preparation_time` (RFC3339 timestamp; converted to UTC for UNB, years 2000–2099).
- `order_date` (YYYY-MM-DD).
- `currency` (three uppercase letters; use a currency with two minor digits).
- `buyer`, `seller` (name or identifier).
- `items` (1–10,000 lines).

Optional header fields:

- `delivery`, `invoice`: additional parties.
- `delivery_date`: requested delivery date.
- `payment_days`: 0–999 days after invoice date; alternatively/also
  `payment_terms_code` (required if supplying `payment_terms` text).
- `transport_mode_code`, `transport_mode`: transport mode code and description.
- `delivery_terms_code`, `delivery_terms`: delivery terms code and description.
- `total_amount`, `total_lines`, `total_quantity`: supplied totals to verify.
  Total quantity is an arithmetic check only; it is not emitted, and mixed units
  do not represent a meaningful aggregate quantity.
- `test_indicator`: 1 for test, 0 or omitted for normal interchange.
- `association_code`: optional partner-agreed association code. It is not
  populated with EAN008 by default and does not automatically imply conformance.

### Party fields

`name` (up to 70 characters), `id` (up to 35), `id_type` (optional code
list responsible agency, not inferred), `lines` (up to four street/address
lines of 35 characters), `city`, `region`, `postal_code`, `country`
(two uppercase letters). A party must have at least a name or identifier.

### Item fields

| Field | Meaning |
| --- | --- |
| `line_number` | Unique integer, 1–999999. |
| `buyer_item_code` | Required internal buyer item identifier. |
| `supplier_item_code` | Optional seller item identifier, emitted in PIA. |
| `quantity` | Positive exact decimal, up to 15 digits and 6 decimal places. |
| `unit_price` | Nonnegative exact decimal, same precision limit. |
| `unit_of_measure` | Optional code (default PCE). |
| `description` | Optional printable ASCII, up to 70 characters. |
| `tax_rate` | Optional VAT percentage, 0–100; included as line TAX. |
| `amount` | Optional expected net line amount (at most two decimal places). |
| `delivery_date` | Optional requested line delivery date, YYYY-MM-DD. |

The JSON reader rejects unknown fields, duplicate object keys (including
case aliases), trailing documents, invalid UTF-8, excessive nesting, and
inputs exceeding 8 MiB. Decimal values may be quoted strings (recommended)
or unquoted JSON decimal numbers; exponents and negative numbers are refused.

## Decimal arithmetic and scope

Amounts use exact rational numbers, not float64. Each line amount is
quantity × net unit price rounded to two decimal places, half up. The
message net total is the sum of those rounded lines. Given line/total amounts
must match exactly; omitted amounts are calculated. Quantity and price
retain available precision (trailing zeroes are normalized).

This is a fixed two-decimal monetary profile. It does not derive currency
minor units from the currency code, calculate payable VAT totals, discounts,
allowances, tax exemptions, duties, or accounting entries. Optional VAT
rates are transmitted in TAX; they do not alter net amounts or imply a
tax category. Use partner-defined rules for those calculations.

## EDIFACT structure

The generator emits UNA, UNB (fixed UNOC:3), one ORDERS:D:96A:UN message,
UNT and UNZ. It supports the following purchase-order segments:

```text
UNA UNB
UNH BGM DTM [DTM] NAD NAD [NAD] [NAD] CUX [PAT] [TDT] [TOD]
  LIN [PIA] [IMD] QTY [DTM] MOA PRI [TAX]     (per line)
UNS MOA CNT UNT
UNZ
```

UNA is always emitted, including with default separators; release escaping
is applied to data components. Syntax 3 uses a reserved space as the fifth
service character. The decimal separator must be period or comma; other
service characters must be distinct printable ASCII punctuation. Example:

```bash
./edifact-order --input examples/order.json --una ';*,! ~' --pretty
```

UNB date and time share one component group; test indicator occupies its
proper optional element. Buyer and supplier internal codes use BP and SA
respectively. Line amount uses MOA 203, summary net line total MOA 79,
and line control total CNT 2. UNT counts UNH through UNT inclusive, rather
than the interchange envelope.

The implemented UNOC syntax uses only a printable ASCII subset. Non-ASCII
data is rejected explicitly instead of silently transliterated or emitted
under a mismatched character set.

This is a deliberately bounded **D.96A ORDERS subset**, not a universal EDIFACT
parser or certified EANCOM implementation. It does not support arbitrary
message releases, functional groups, multiple orders in one interchange,
the full code-list catalogue, or partner-specific message implementation
guides. Codes are validated for syntax and supported lengths; verify their
business meaning and required segments against the recipient's specification
before using the output for actual ordering. The generator does not transmit
anything or manage interchange reference uniqueness across invocations.

Reference material consulted:
- [UN/EDIFACT D.96A LIN segment](https://service.unece.org/trade/untdid/d96a/trsd/trsdlin.htm)
- [UN/EDIFACT D.96A TDT segment](https://service.unece.org/trade/untdid/d96a/trsd/trsdtdt.htm)
- [D.96A ORDERS message directory](https://www.edifactory.de/edifact/directory/D96A/message/ORDERS)
- [UN/CEFACT service segments](https://service.unece.org/trade/untdid/mig/TBG5-Service-Segments-210.pdf)

## Source layout

```text
main.go                   CLI
input.go                  Bounded strict JSON decoding
decimal.go                Exact decimal and monetary arithmetic
order.go                  Order model, validation, totals
generator.go              Segment composition, escaping and interchange encoding
output.go                 Atomic no-overwrite publication
main_test.go              Regression tests
examples/order.json       Fictional test order
examples/order.pretty.edi Expected readable interchange (golden fixture)
go.mod                    Go 1.27 module
Makefile                  Build and test targets
LICENSE                   GNU GPLv3
```

Regression tests cover the golden interchange, segment counts, exact decimal
rounding, optional totals, malformed orders, custom UNA, release escaping,
strict JSON, atomic publication, cancellation, short writes and the CLI.

The preparation environment did not contain a Go compiler. The expected
example totals and UNT/UNB field structure were independently checked, but
Go compilation, formatting, vet and test execution need to be done locally.

## License

GNU General Public License version 3 or later. See LICENSE.
