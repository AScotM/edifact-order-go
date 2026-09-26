package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	SegmentTagUNB = "UNB"
	SegmentTagUNH = "UNH"
	SegmentTagBGM = "BGM"
	SegmentTagDTM = "DTM"
	SegmentTagCUX = "CUX"
	SegmentTagNAD = "NAD"
	SegmentTagTOD = "TOD"
	SegmentTagPAT = "PAT"
	SegmentTagTDT = "TDT"
	SegmentTagLIN = "LIN"
	SegmentTagIMD = "IMD"
	SegmentTagQTY = "QTY"
	SegmentTagPRI = "PRI"
	SegmentTagMOA = "MOA"
	SegmentTagUNS = "UNS"
	SegmentTagCNT = "CNT"
	SegmentTagUNT = "UNT"
	SegmentTagUNZ = "UNZ"

	DateFormatYYMMDD   = "060102"
	DateFormatHHMM     = "1504"
	DateFormatCCYYMMDD = "20060102"

	QualifierDocumentDate     = "137"
	QualifierDeliveryDate     = "2"
	QualifierLineDeliveryDate = "64"

	CodeOrder    = "220"
	CodeOriginal = "9"

	PartyBuyer    = "BY"
	PartySeller   = "SE"
	PartyDelivery = "DP"
	PartyInvoice  = "IV"

	IDTypeBuyer = "9"

	CurrencyReference = "2"

	QuantityOrdered = "21"

	PriceNet = "AAA"

	AmountLine  = "203"
	AmountTotal = "128"

	ControlTotalLines = "2"

	FilePerms        = 0644
	DirPerms         = 0755
	MaxSegmentLength = 1000

	FinancialTolerance = 0.005
)

var (
	ErrInvalidOrder     = errors.New("invalid order data")
	ErrMissingField     = errors.New("required field missing")
	ErrFileWrite        = errors.New("failed to write file")
	ErrInvalidSeparator = errors.New("invalid separator character")
	ErrSegmentTooLong   = errors.New("segment exceeds maximum length")
	ErrContextCancelled = errors.New("context cancelled")

	fileSequence atomic.Uint64
)

type ValidationError struct {
	Field   string
	Message string
}

func (e ValidationError) Error() string {
	return fmt.Sprintf(
		"validation error on field %s: %s",
		e.Field,
		e.Message,
	)
}

type EDISegment struct {
	Tag      string
	Elements []string
}

func (s EDISegment) String(
	separator string,
	terminator string,
) (string, error) {
	if s.Tag == "" {
		return "", errors.New("segment tag cannot be empty")
	}

	result := s.Tag

	if len(s.Elements) > 0 {
		result += separator + strings.Join(s.Elements, separator)
	}

	result += terminator

	if len(result) > MaxSegmentLength {
		return "", ErrSegmentTooLong
	}

	return result, nil
}

type Address struct {
	Name   string
	Lines  []string
	ID     string
	IDType string
}

func (a Address) Validate() error {
	if strings.TrimSpace(a.Name) == "" {
		return &ValidationError{
			Field:   "Address.Name",
			Message: "name is required",
		}
	}

	if len(a.Lines) == 0 {
		return &ValidationError{
			Field:   "Address.Lines",
			Message: "at least one address line is required",
		}
	}

	for i, line := range a.Lines {
		if strings.TrimSpace(line) == "" {
			return &ValidationError{
				Field: fmt.Sprintf(
					"Address.Lines[%d]",
					i,
				),
				Message: "address line cannot be empty",
			}
		}

		if utf8.RuneCountInString(line) > 35 {
			return &ValidationError{
				Field: fmt.Sprintf(
					"Address.Lines[%d]",
					i,
				),
				Message: "address line exceeds 35 characters",
			}
		}
	}

	if utf8.RuneCountInString(a.Name) > 70 {
		return &ValidationError{
			Field:   "Address.Name",
			Message: "name exceeds 70 characters",
		}
	}

	if utf8.RuneCountInString(a.ID) > 35 {
		return &ValidationError{
			Field:   "Address.ID",
			Message: "ID exceeds 35 characters",
		}
	}

	return nil
}

type EDIOrderItem struct {
	LineNumber       int
	BuyerItemCode    string
	SupplierItemCode string
	Quantity         float64
	UnitPrice        float64
	UnitOfMeasure    string
	Description      string
	TaxRate          float64
	Amount           float64
	DeliveryDate     time.Time
}

func (i EDIOrderItem) Validate() error {
	if i.LineNumber <= 0 {
		return &ValidationError{
			Field:   "EDIOrderItem.LineNumber",
			Message: "line number must be positive",
		}
	}

	if strings.TrimSpace(i.BuyerItemCode) == "" {
		return &ValidationError{
			Field:   "EDIOrderItem.BuyerItemCode",
			Message: "buyer item code is required",
		}
	}

	if utf8.RuneCountInString(i.BuyerItemCode) > 35 {
		return &ValidationError{
			Field:   "EDIOrderItem.BuyerItemCode",
			Message: "buyer item code exceeds 35 characters",
		}
	}

	if utf8.RuneCountInString(i.SupplierItemCode) > 35 {
		return &ValidationError{
			Field:   "EDIOrderItem.SupplierItemCode",
			Message: "supplier item code exceeds 35 characters",
		}
	}

	if !finite(i.Quantity) || i.Quantity <= 0 {
		return &ValidationError{
			Field:   "EDIOrderItem.Quantity",
			Message: "quantity must be a finite positive number",
		}
	}

	if !finite(i.UnitPrice) || i.UnitPrice < 0 {
		return &ValidationError{
			Field:   "EDIOrderItem.UnitPrice",
			Message: "unit price must be a finite non-negative number",
		}
	}

	if !finite(i.Amount) || i.Amount < 0 {
		return &ValidationError{
			Field:   "EDIOrderItem.Amount",
			Message: "amount must be a finite non-negative number",
		}
	}

	if !finite(i.TaxRate) || i.TaxRate < 0 {
		return &ValidationError{
			Field:   "EDIOrderItem.TaxRate",
			Message: "tax rate must be a finite non-negative number",
		}
	}

	expectedAmount := i.Quantity * i.UnitPrice

	if !nearlyEqual(
		expectedAmount,
		i.Amount,
		FinancialTolerance,
	) {
		return &ValidationError{
			Field: "EDIOrderItem.Amount",
			Message: fmt.Sprintf(
				"amount %.2f does not match quantity x unit price %.2f",
				i.Amount,
				expectedAmount,
			),
		}
	}

	return nil
}

type EDIOrder struct {
	InterchangeSenderID   string
	InterchangeReceiverID string
	InterchangeControlRef string
	MessageRefNumber      string
	OrderNumber           string
	OrderDate             time.Time
	Currency              string
	CurrencyQualifier     string
	Buyer                 Address
	Seller                Address
	Delivery              Address
	Invoice               Address
	DeliveryDate          time.Time
	DeliveryDateQualifier string
	DeliveryTerms         string
	DeliveryTermsCode     string
	PaymentTerms          string
	PaymentTermsCode      string
	TransportMode         string
	TransportModeCode     string
	Items                 []EDIOrderItem
	TotalAmount           float64
	TotalLines            int
	TotalQuantity         float64
	TestIndicator         int
	MessageVersion        string
	MessageRelease        string
	ResponsibleAgency     string
	AssociationCode       string
	SyntaxIdentifier      string
	SyntaxVersion         string
}

func (o EDIOrder) Validate() error {
	if strings.TrimSpace(o.InterchangeSenderID) == "" {
		return &ValidationError{
			Field:   "EDIOrder.InterchangeSenderID",
			Message: "interchange sender ID is required",
		}
	}

	if utf8.RuneCountInString(o.InterchangeSenderID) > 35 {
		return &ValidationError{
			Field:   "EDIOrder.InterchangeSenderID",
			Message: "interchange sender ID exceeds 35 characters",
		}
	}

	if strings.TrimSpace(o.InterchangeReceiverID) == "" {
		return &ValidationError{
			Field:   "EDIOrder.InterchangeReceiverID",
			Message: "interchange receiver ID is required",
		}
	}

	if utf8.RuneCountInString(o.InterchangeReceiverID) > 35 {
		return &ValidationError{
			Field:   "EDIOrder.InterchangeReceiverID",
			Message: "interchange receiver ID exceeds 35 characters",
		}
	}

	if strings.TrimSpace(o.InterchangeControlRef) == "" {
		return &ValidationError{
			Field:   "EDIOrder.InterchangeControlRef",
			Message: "interchange control reference is required",
		}
	}

	if strings.TrimSpace(o.MessageRefNumber) == "" {
		return &ValidationError{
			Field:   "EDIOrder.MessageRefNumber",
			Message: "message reference number is required",
		}
	}

	if strings.TrimSpace(o.OrderNumber) == "" {
		return &ValidationError{
			Field:   "EDIOrder.OrderNumber",
			Message: "order number is required",
		}
	}

	if utf8.RuneCountInString(o.OrderNumber) > 35 {
		return &ValidationError{
			Field:   "EDIOrder.OrderNumber",
			Message: "order number exceeds 35 characters",
		}
	}

	if o.OrderDate.IsZero() {
		return &ValidationError{
			Field:   "EDIOrder.OrderDate",
			Message: "order date is required",
		}
	}

	if err := o.Buyer.Validate(); err != nil {
		return fmt.Errorf(
			"buyer validation failed: %w",
			err,
		)
	}

	if err := o.Seller.Validate(); err != nil {
		return fmt.Errorf(
			"seller validation failed: %w",
			err,
		)
	}

	if o.Delivery.Name != "" {
		if err := o.Delivery.Validate(); err != nil {
			return fmt.Errorf(
				"delivery validation failed: %w",
				err,
			)
		}
	}

	if o.Invoice.Name != "" {
		if err := o.Invoice.Validate(); err != nil {
			return fmt.Errorf(
				"invoice validation failed: %w",
				err,
			)
		}
	}

	if len(o.Items) == 0 {
		return &ValidationError{
			Field:   "EDIOrder.Items",
			Message: "at least one item is required",
		}
	}

	if len(o.Items) > 999999 {
		return &ValidationError{
			Field:   "EDIOrder.Items",
			Message: "too many items",
		}
	}

	seenLineNumbers := make(map[int]struct{}, len(o.Items))

	var calculatedAmount float64
	var calculatedQuantity float64

	for index, item := range o.Items {
		if err := item.Validate(); err != nil {
			return fmt.Errorf(
				"item at index %d validation failed: %w",
				index,
				err,
			)
		}

		if _, exists := seenLineNumbers[item.LineNumber]; exists {
			return &ValidationError{
				Field: "EDIOrder.Items",
				Message: fmt.Sprintf(
					"duplicate line number %d",
					item.LineNumber,
				),
			}
		}

		seenLineNumbers[item.LineNumber] = struct{}{}

		calculatedAmount += item.Amount
		calculatedQuantity += item.Quantity
	}

	if o.TotalLines != len(o.Items) {
		return &ValidationError{
			Field:   "EDIOrder.TotalLines",
			Message: "total lines does not match number of items",
		}
	}

	if !finite(o.TotalAmount) || o.TotalAmount < 0 {
		return &ValidationError{
			Field:   "EDIOrder.TotalAmount",
			Message: "total amount must be a finite non-negative number",
		}
	}

	if !nearlyEqual(
		o.TotalAmount,
		calculatedAmount,
		FinancialTolerance,
	) {
		return &ValidationError{
			Field: "EDIOrder.TotalAmount",
			Message: fmt.Sprintf(
				"total amount %.2f does not match item total %.2f",
				o.TotalAmount,
				calculatedAmount,
			),
		}
	}

	if !finite(o.TotalQuantity) || o.TotalQuantity < 0 {
		return &ValidationError{
			Field:   "EDIOrder.TotalQuantity",
			Message: "total quantity must be a finite non-negative number",
		}
	}

	if !nearlyEqual(
		o.TotalQuantity,
		calculatedQuantity,
		FinancialTolerance,
	) {
		return &ValidationError{
			Field: "EDIOrder.TotalQuantity",
			Message: fmt.Sprintf(
				"total quantity %.2f does not match item quantity %.2f",
				o.TotalQuantity,
				calculatedQuantity,
			),
		}
	}

	if o.TestIndicator != 0 && o.TestIndicator != 1 {
		return &ValidationError{
			Field:   "EDIOrder.TestIndicator",
			Message: "test indicator must be 0 or 1",
		}
	}

	return nil
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func nearlyEqual(a, b, tolerance float64) bool {
	return math.Abs(a-b) <= tolerance
}

type SegmentBuilder interface {
	BuildUNB(context.Context, EDIOrder) (EDISegment, error)
	BuildUNH(context.Context, EDIOrder) (EDISegment, error)
	BuildBGM(context.Context, EDIOrder) (EDISegment, error)
	BuildDTM(context.Context, time.Time, string) (EDISegment, error)
	BuildCUX(context.Context, EDIOrder) (EDISegment, error)
	BuildNAD(context.Context, string, Address) (EDISegment, error)
	BuildTOD(context.Context, EDIOrder) (EDISegment, error)
	BuildPAT(context.Context, EDIOrder) (EDISegment, error)
	BuildTDT(context.Context, EDIOrder) (EDISegment, error)
	BuildLIN(context.Context, EDIOrderItem) (EDISegment, error)
	BuildIMD(context.Context, EDIOrderItem) (EDISegment, error)
	BuildQTY(context.Context, EDIOrderItem) (EDISegment, error)
	BuildPRI(context.Context, EDIOrderItem) (EDISegment, error)
	BuildMOA(context.Context, EDIOrderItem) (EDISegment, error)
	BuildCNT(context.Context, EDIOrder) (EDISegment, error)
	BuildMOATotal(context.Context, EDIOrder) (EDISegment, error)
	BuildUNT(context.Context, EDIOrder, int) (EDISegment, error)
	BuildUNZ(context.Context, EDIOrder, int) (EDISegment, error)
}

type EDIFACTOrderGenerator struct {
	segmentTerminator  string
	elementSeparator   string
	componentSeparator string
	decimalMark        string
	releaseCharacter   string
	segmentBuilder     SegmentBuilder
	pool               sync.Pool
}

type DefaultSegmentBuilder struct {
	generator *EDIFACTOrderGenerator
}

func NewEDIFACTOrderGenerator() (*EDIFACTOrderGenerator, error) {
	generator := &EDIFACTOrderGenerator{
		segmentTerminator:  "'",
		elementSeparator:   "+",
		componentSeparator: ":",
		decimalMark:        ".",
		releaseCharacter:   "?",
	}

	generator.pool.New = func() any {
		return &strings.Builder{}
	}

	if err := generator.validateSeparators(); err != nil {
		return nil, err
	}

	generator.segmentBuilder = &DefaultSegmentBuilder{
		generator: generator,
	}

	return generator, nil
}

func validateSeparatorCharacter(value string) error {
	if value == "" {
		return ErrInvalidSeparator
	}

	if utf8.RuneCountInString(value) != 1 {
		return ErrInvalidSeparator
	}

	r, _ := utf8.DecodeRuneInString(value)

	if r == utf8.RuneError {
		return ErrInvalidSeparator
	}

	if r == '\r' || r == '\n' || r == 0 {
		return ErrInvalidSeparator
	}

	return nil
}

func validateSeparatorSet(
	terminator,
	element,
	component,
	decimal,
	release string,
) error {
	values := []string{
		terminator,
		element,
		component,
		decimal,
		release,
	}

	seen := make(map[rune]struct{}, len(values))

	for _, value := range values {
		if err := validateSeparatorCharacter(value); err != nil {
			return err
		}

		r, _ := utf8.DecodeRuneInString(value)

		if _, exists := seen[r]; exists {
			return ErrInvalidSeparator
		}

		seen[r] = struct{}{}
	}

	return nil
}

func (g *EDIFACTOrderGenerator) validateSeparators() error {
	return validateSeparatorSet(
		g.segmentTerminator,
		g.elementSeparator,
		g.componentSeparator,
		g.decimalMark,
		g.releaseCharacter,
	)
}

func (g *EDIFACTOrderGenerator) WithCustomSeparators(
	terminator,
	element,
	component,
	decimal,
	release string,
) (*EDIFACTOrderGenerator, error) {
	if err := validateSeparatorSet(
		terminator,
		element,
		component,
		decimal,
		release,
	); err != nil {
		return nil, err
	}

	g.segmentTerminator = terminator
	g.elementSeparator = element
	g.componentSeparator = component
	g.decimalMark = decimal
	g.releaseCharacter = release

	return g, nil
}

func (g *EDIFACTOrderGenerator) WithSegmentBuilder(
	builder SegmentBuilder,
) *EDIFACTOrderGenerator {
	if builder != nil {
		g.segmentBuilder = builder
	}

	return g
}

func (g *EDIFACTOrderGenerator) escapeData(value string) string {
	var builder strings.Builder

	builder.Grow(len(value))

	for _, r := range value {
		character := string(r)

		if character == g.releaseCharacter ||
			character == g.componentSeparator ||
			character == g.elementSeparator ||
			character == g.segmentTerminator {
			builder.WriteString(g.releaseCharacter)
		}

		builder.WriteRune(r)
	}

	return builder.String()
}

func (g *EDIFACTOrderGenerator) formatNumber(
	value float64,
	precision int,
) string {
	formatted := strconv.FormatFloat(
		value,
		'f',
		precision,
		64,
	)

	if g.decimalMark != "." {
		formatted = strings.Replace(
			formatted,
			".",
			g.decimalMark,
			1,
		)
	}

	return formatted
}

func checkContext(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf(
			"%w: %v",
			ErrContextCancelled,
			ctx.Err(),
		)
	default:
		return nil
	}
}

func (g *EDIFACTOrderGenerator) Generate(
	ctx context.Context,
	order EDIOrder,
	writer io.Writer,
) error {
	if err := checkContext(ctx); err != nil {
		return err
	}

	if writer == nil {
		return errors.New("writer cannot be nil")
	}

	if g.segmentBuilder == nil {
		return errors.New("segment builder cannot be nil")
	}

	if err := order.Validate(); err != nil {
		return fmt.Errorf(
			"order validation failed: %w",
			err,
		)
	}

	write := func(
		segment EDISegment,
		description string,
	) error {
		if err := checkContext(ctx); err != nil {
			return err
		}

		if err := g.writeSegment(segment, writer); err != nil {
			return fmt.Errorf(
				"failed to write %s: %w",
				description,
				err,
			)
		}

		return nil
	}

	unb, err := g.segmentBuilder.BuildUNB(ctx, order)
	if err != nil {
		return fmt.Errorf("failed to build UNB: %w", err)
	}

	if err := write(unb, "UNB"); err != nil {
		return err
	}

	unh, err := g.segmentBuilder.BuildUNH(ctx, order)
	if err != nil {
		return fmt.Errorf("failed to build UNH: %w", err)
	}

	if err := write(unh, "UNH"); err != nil {
		return err
	}

	segmentCount := 1

	bgm, err := g.segmentBuilder.BuildBGM(ctx, order)
	if err != nil {
		return fmt.Errorf("failed to build BGM: %w", err)
	}

	if err := write(bgm, "BGM"); err != nil {
		return err
	}

	segmentCount++

	dtm, err := g.segmentBuilder.BuildDTM(
		ctx,
		order.OrderDate,
		QualifierDocumentDate,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to build document DTM: %w",
			err,
		)
	}

	if err := write(dtm, "document DTM"); err != nil {
		return err
	}

	segmentCount++

	if !order.DeliveryDate.IsZero() {
		qualifier := QualifierDeliveryDate

		if order.DeliveryDateQualifier != "" {
			qualifier = order.DeliveryDateQualifier
		}

		deliveryDTM, err := g.segmentBuilder.BuildDTM(
			ctx,
			order.DeliveryDate,
			qualifier,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build delivery DTM: %w",
				err,
			)
		}

		if err := write(
			deliveryDTM,
			"delivery DTM",
		); err != nil {
			return err
		}

		segmentCount++
	}

	if order.Currency != "" {
		cux, err := g.segmentBuilder.BuildCUX(
			ctx,
			order,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build CUX: %w",
				err,
			)
		}

		if err := write(cux, "CUX"); err != nil {
			return err
		}

		segmentCount++
	}

	buyerNAD, err := g.segmentBuilder.BuildNAD(
		ctx,
		PartyBuyer,
		order.Buyer,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to build buyer NAD: %w",
			err,
		)
	}

	if err := write(buyerNAD, "buyer NAD"); err != nil {
		return err
	}

	segmentCount++

	sellerNAD, err := g.segmentBuilder.BuildNAD(
		ctx,
		PartySeller,
		order.Seller,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to build seller NAD: %w",
			err,
		)
	}

	if err := write(sellerNAD, "seller NAD"); err != nil {
		return err
	}

	segmentCount++

	if order.Delivery.Name != "" {
		deliveryNAD, err := g.segmentBuilder.BuildNAD(
			ctx,
			PartyDelivery,
			order.Delivery,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build delivery NAD: %w",
				err,
			)
		}

		if err := write(
			deliveryNAD,
			"delivery NAD",
		); err != nil {
			return err
		}

		segmentCount++
	}

	if order.Invoice.Name != "" {
		invoiceNAD, err := g.segmentBuilder.BuildNAD(
			ctx,
			PartyInvoice,
			order.Invoice,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build invoice NAD: %w",
				err,
			)
		}

		if err := write(
			invoiceNAD,
			"invoice NAD",
		); err != nil {
			return err
		}

		segmentCount++
	}

	if order.DeliveryTerms != "" ||
		order.DeliveryTermsCode != "" {
		tod, err := g.segmentBuilder.BuildTOD(
			ctx,
			order,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build TOD: %w",
				err,
			)
		}

		if err := write(tod, "TOD"); err != nil {
			return err
		}

		segmentCount++
	}

	if order.PaymentTerms != "" ||
		order.PaymentTermsCode != "" {
		pat, err := g.segmentBuilder.BuildPAT(
			ctx,
			order,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build PAT: %w",
				err,
			)
		}

		if err := write(pat, "PAT"); err != nil {
			return err
		}

		segmentCount++
	}

	if order.TransportMode != "" ||
		order.TransportModeCode != "" {
		tdt, err := g.segmentBuilder.BuildTDT(
			ctx,
			order,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build TDT: %w",
				err,
			)
		}

		if err := write(tdt, "TDT"); err != nil {
			return err
		}

		segmentCount++
	}

	for _, item := range order.Items {
		if err := checkContext(ctx); err != nil {
			return err
		}

		lin, err := g.segmentBuilder.BuildLIN(
			ctx,
			item,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build LIN: %w",
				err,
			)
		}

		if err := write(lin, "LIN"); err != nil {
			return err
		}

		segmentCount++

		imd, err := g.segmentBuilder.BuildIMD(
			ctx,
			item,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build IMD: %w",
				err,
			)
		}

		if err := write(imd, "IMD"); err != nil {
			return err
		}

		segmentCount++

		qty, err := g.segmentBuilder.BuildQTY(
			ctx,
			item,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build QTY: %w",
				err,
			)
		}

		if err := write(qty, "QTY"); err != nil {
			return err
		}

		segmentCount++

		pri, err := g.segmentBuilder.BuildPRI(
			ctx,
			item,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build PRI: %w",
				err,
			)
		}

		if err := write(pri, "PRI"); err != nil {
			return err
		}

		segmentCount++

		moa, err := g.segmentBuilder.BuildMOA(
			ctx,
			item,
		)
		if err != nil {
			return fmt.Errorf(
				"failed to build MOA: %w",
				err,
			)
		}

		if err := write(moa, "MOA"); err != nil {
			return err
		}

		segmentCount++

		if !item.DeliveryDate.IsZero() {
			itemDTM, err := g.segmentBuilder.BuildDTM(
				ctx,
				item.DeliveryDate,
				QualifierLineDeliveryDate,
			)
			if err != nil {
				return fmt.Errorf(
					"failed to build item DTM: %w",
					err,
				)
			}

			if err := write(
				itemDTM,
				"item DTM",
			); err != nil {
				return err
			}

			segmentCount++
		}
	}

	uns := EDISegment{
		Tag:      SegmentTagUNS,
		Elements: []string{"S"},
	}

	if err := write(uns, "UNS"); err != nil {
		return err
	}

	segmentCount++

	cnt, err := g.segmentBuilder.BuildCNT(
		ctx,
		order,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to build CNT: %w",
			err,
		)
	}

	if err := write(cnt, "CNT"); err != nil {
		return err
	}

	segmentCount++

	moaTotal, err := g.segmentBuilder.BuildMOATotal(
		ctx,
		order,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to build MOA total: %w",
			err,
		)
	}

	if err := write(
		moaTotal,
		"MOA total",
	); err != nil {
		return err
	}

	segmentCount++

	segmentCount++

	unt, err := g.segmentBuilder.BuildUNT(
		ctx,
		order,
		segmentCount,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to build UNT: %w",
			err,
		)
	}

	if err := write(unt, "UNT"); err != nil {
		return err
	}

	unz, err := g.segmentBuilder.BuildUNZ(
		ctx,
		order,
		1,
	)
	if err != nil {
		return fmt.Errorf(
			"failed to build UNZ: %w",
			err,
		)
	}

	if err := write(unz, "UNZ"); err != nil {
		return err
	}

	return nil
}

func (g *EDIFACTOrderGenerator) writeSegment(
	segment EDISegment,
	writer io.Writer,
) error {
	builder := g.pool.Get().(*strings.Builder)
	builder.Reset()
	defer g.pool.Put(builder)

	value, err := segment.String(
		g.elementSeparator,
		g.segmentTerminator,
	)
	if err != nil {
		return err
	}

	builder.WriteString(value)
	builder.WriteByte('\n')

	_, err = io.WriteString(
		writer,
		builder.String(),
	)

	return err
}

func (b *DefaultSegmentBuilder) BuildUNB(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	syntaxID := "UNOA"
	syntaxVersion := "2"

	if order.SyntaxIdentifier != "" {
		syntaxID = order.SyntaxIdentifier
	}

	if order.SyntaxVersion != "" {
		syntaxVersion = order.SyntaxVersion
	}

	testIndicator := ""

	if order.TestIndicator == 1 {
		testIndicator = "1"
	}

	g := b.generator

	return EDISegment{
		Tag: SegmentTagUNB,
		Elements: []string{
			g.escapeData(syntaxID) +
				g.componentSeparator +
				g.escapeData(syntaxVersion),
			g.escapeData(order.InterchangeSenderID),
			g.escapeData(order.InterchangeReceiverID),
			order.OrderDate.Format(DateFormatYYMMDD),
			order.OrderDate.Format(DateFormatHHMM),
			g.escapeData(order.InterchangeControlRef),
			"",
			"",
			testIndicator,
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildUNH(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	messageVersion := "D"
	messageRelease := "96A"
	responsibleAgency := "UN"
	associationCode := "EAN008"

	if order.MessageVersion != "" {
		messageVersion = order.MessageVersion
	}

	if order.MessageRelease != "" {
		messageRelease = order.MessageRelease
	}

	if order.ResponsibleAgency != "" {
		responsibleAgency = order.ResponsibleAgency
	}

	if order.AssociationCode != "" {
		associationCode = order.AssociationCode
	}

	g := b.generator

	messageIdentifier := strings.Join(
		[]string{
			g.escapeData("ORDERS"),
			g.escapeData(messageVersion),
			g.escapeData(messageRelease),
			g.escapeData(responsibleAgency),
			g.escapeData(associationCode),
		},
		g.componentSeparator,
	)

	return EDISegment{
		Tag: SegmentTagUNH,
		Elements: []string{
			g.escapeData(order.MessageRefNumber),
			messageIdentifier,
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildBGM(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	return EDISegment{
		Tag: SegmentTagBGM,
		Elements: []string{
			CodeOrder,
			g.escapeData(order.OrderNumber),
			CodeOriginal,
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildDTM(
	ctx context.Context,
	date time.Time,
	qualifier string,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	if date.IsZero() {
		return EDISegment{}, errors.New(
			"DTM date cannot be zero",
		)
	}

	g := b.generator

	element := strings.Join(
		[]string{
			g.escapeData(qualifier),
			date.Format(DateFormatCCYYMMDD),
			"102",
		},
		g.componentSeparator,
	)

	return EDISegment{
		Tag:      SegmentTagDTM,
		Elements: []string{element},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildCUX(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	qualifier := CurrencyReference

	if order.CurrencyQualifier != "" {
		qualifier = order.CurrencyQualifier
	}

	g := b.generator

	element := strings.Join(
		[]string{
			g.escapeData(qualifier),
			g.escapeData(order.Currency),
			"9",
		},
		g.componentSeparator,
	)

	return EDISegment{
		Tag:      SegmentTagCUX,
		Elements: []string{element},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildNAD(
	ctx context.Context,
	partyQualifier string,
	address Address,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	elements := []string{
		g.escapeData(partyQualifier),
	}

	idType := IDTypeBuyer

	if address.IDType != "" {
		idType = address.IDType
	}

	if address.ID != "" {
		elements = append(
			elements,
			g.escapeData(address.ID)+
				g.componentSeparator+
				g.componentSeparator+
				g.escapeData(idType),
		)
	} else {
		elements = append(elements, "")
	}

	addressLines := make(
		[]string,
		0,
		len(address.Lines),
	)

	for _, line := range address.Lines {
		addressLines = append(
			addressLines,
			g.escapeData(line),
		)
	}

	elements = append(
		elements,
		strings.Join(
			addressLines,
			g.componentSeparator,
		),
		"",
		g.escapeData(address.Name),
	)

	return EDISegment{
		Tag:      SegmentTagNAD,
		Elements: elements,
	}, nil
}

func (b *DefaultSegmentBuilder) BuildTOD(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	value := order.DeliveryTerms

	if order.DeliveryTermsCode != "" {
		value = order.DeliveryTermsCode
	}

	composite := g.componentSeparator +
		g.componentSeparator +
		g.escapeData(value)

	return EDISegment{
		Tag: SegmentTagTOD,
		Elements: []string{
			"3",
			"",
			composite,
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildPAT(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	value := order.PaymentTerms

	if order.PaymentTermsCode != "" {
		value = order.PaymentTermsCode
	}

	return EDISegment{
		Tag: SegmentTagPAT,
		Elements: []string{
			"1",
			"",
			g.escapeData(value),
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildTDT(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	value := order.TransportMode

	if order.TransportModeCode != "" {
		value = order.TransportModeCode
	}

	return EDISegment{
		Tag: SegmentTagTDT,
		Elements: []string{
			"20",
			"1",
			"",
			g.escapeData(value),
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildLIN(
	ctx context.Context,
	item EDIOrderItem,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	buyerCode := g.escapeData(item.BuyerItemCode) +
		g.componentSeparator +
		"EN"

	supplierCode := ""

	if item.SupplierItemCode != "" {
		supplierCode = g.escapeData(
			item.SupplierItemCode,
		) + g.componentSeparator + "SA"
	}

	return EDISegment{
		Tag: SegmentTagLIN,
		Elements: []string{
			strconv.Itoa(item.LineNumber),
			"",
			buyerCode,
			"",
			supplierCode,
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildIMD(
	ctx context.Context,
	item EDIOrderItem,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	description := g.componentSeparator +
		g.componentSeparator +
		g.componentSeparator +
		g.escapeData(item.Description)

	return EDISegment{
		Tag: SegmentTagIMD,
		Elements: []string{
			"F",
			"",
			"",
			description,
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildQTY(
	ctx context.Context,
	item EDIOrderItem,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	uom := item.UnitOfMeasure

	if uom == "" {
		uom = "PCE"
	}

	element := strings.Join(
		[]string{
			QuantityOrdered,
			g.formatNumber(item.Quantity, 2),
			g.escapeData(uom),
		},
		g.componentSeparator,
	)

	return EDISegment{
		Tag:      SegmentTagQTY,
		Elements: []string{element},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildPRI(
	ctx context.Context,
	item EDIOrderItem,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	element := PriceNet +
		g.componentSeparator +
		g.formatNumber(item.UnitPrice, 2)

	return EDISegment{
		Tag:      SegmentTagPRI,
		Elements: []string{element},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildMOA(
	ctx context.Context,
	item EDIOrderItem,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	element := AmountLine +
		g.componentSeparator +
		g.formatNumber(item.Amount, 2)

	return EDISegment{
		Tag:      SegmentTagMOA,
		Elements: []string{element},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildCNT(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	element := ControlTotalLines +
		g.componentSeparator +
		strconv.Itoa(order.TotalLines)

	return EDISegment{
		Tag:      SegmentTagCNT,
		Elements: []string{element},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildMOATotal(
	ctx context.Context,
	order EDIOrder,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	g := b.generator

	element := AmountTotal +
		g.componentSeparator +
		g.formatNumber(order.TotalAmount, 2)

	return EDISegment{
		Tag:      SegmentTagMOA,
		Elements: []string{element},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildUNT(
	ctx context.Context,
	order EDIOrder,
	segmentCount int,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	return EDISegment{
		Tag: SegmentTagUNT,
		Elements: []string{
			strconv.Itoa(segmentCount),
			b.generator.escapeData(
				order.MessageRefNumber,
			),
		},
	}, nil
}

func (b *DefaultSegmentBuilder) BuildUNZ(
	ctx context.Context,
	order EDIOrder,
	messageCount int,
) (EDISegment, error) {
	if err := checkContext(ctx); err != nil {
		return EDISegment{}, err
	}

	return EDISegment{
		Tag: SegmentTagUNZ,
		Elements: []string{
			strconv.Itoa(messageCount),
			b.generator.escapeData(
				order.InterchangeControlRef,
			),
		},
	}, nil
}

type EDIWriter struct {
	outputDir string
	mu        sync.Mutex
}

func NewEDIWriter(outputDir string) *EDIWriter {
	return &EDIWriter{
		outputDir: outputDir,
	}
}

func (w *EDIWriter) WriteOrder(
	ctx context.Context,
	order EDIOrder,
	content string,
) (string, error) {
	if err := checkContext(ctx); err != nil {
		return "", err
	}

	if strings.TrimSpace(w.outputDir) == "" {
		return "", fmt.Errorf(
			"%w: output directory cannot be empty",
			ErrFileWrite,
		)
	}

	if err := os.MkdirAll(
		w.outputDir,
		DirPerms,
	); err != nil {
		return "", fmt.Errorf(
			"%w: failed to create directory: %v",
			ErrFileWrite,
			err,
		)
	}

	safeOrderNumber := sanitizeFilename(
		order.OrderNumber,
	)

	if safeOrderNumber == "" {
		safeOrderNumber = "ORDER"
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if err := checkContext(ctx); err != nil {
		return "", err
	}

	for attempts := 0; attempts < 100; attempts++ {
		timestamp := time.Now().UTC().Format(
			"20060102_150405.000000000",
		)

		sequence := fileSequence.Add(1)

		filename := filepath.Join(
			w.outputDir,
			fmt.Sprintf(
				"ORDER_%s_%s_%06d.edi",
				safeOrderNumber,
				timestamp,
				sequence%1000000,
			),
		)

		if !isPathSafe(
			w.outputDir,
			filename,
		) {
			return "", fmt.Errorf(
				"%w: path traversal detected",
				ErrFileWrite,
			)
		}

		file, err := os.OpenFile(
			filename,
			os.O_WRONLY|os.O_CREATE|os.O_EXCL,
			FilePerms,
		)

		if errors.Is(err, os.ErrExist) {
			continue
		}

		if err != nil {
			return "", fmt.Errorf(
				"%w: failed to create file: %v",
				ErrFileWrite,
				err,
			)
		}

		writeErr := writeFileContent(
			ctx,
			file,
			content,
		)

		if writeErr != nil {
			_ = file.Close()
			_ = os.Remove(filename)

			return "", writeErr
		}

		if err := file.Sync(); err != nil {
			_ = file.Close()
			_ = os.Remove(filename)

			return "", fmt.Errorf(
				"%w: failed to sync file: %v",
				ErrFileWrite,
				err,
			)
		}

		if err := file.Close(); err != nil {
			_ = os.Remove(filename)

			return "", fmt.Errorf(
				"%w: failed to close file: %v",
				ErrFileWrite,
				err,
			)
		}

		return filename, nil
	}

	return "", fmt.Errorf(
		"%w: unable to allocate unique output filename",
		ErrFileWrite,
	)
}

func writeFileContent(
	ctx context.Context,
	writer io.Writer,
	content string,
) error {
	if err := checkContext(ctx); err != nil {
		return err
	}

	remaining := []byte(content)

	for len(remaining) > 0 {
		if err := checkContext(ctx); err != nil {
			return err
		}

		written, err := writer.Write(remaining)

		if err != nil {
			return fmt.Errorf(
				"%w: failed to write content: %v",
				ErrFileWrite,
				err,
			)
		}

		if written <= 0 {
			return fmt.Errorf(
				"%w: writer made no progress",
				ErrFileWrite,
			)
		}

		remaining = remaining[written:]
	}

	return nil
}

func sanitizeFilename(name string) string {
	var result strings.Builder

	for _, r := range name {
		if (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '-' ||
			r == '_' {
			result.WriteRune(r)
		} else {
			result.WriteRune('_')
		}
	}

	return strings.Trim(
		result.String(),
		"_",
	)
}

func isPathSafe(base, path string) bool {
	absoluteBase, err := filepath.Abs(base)

	if err != nil {
		return false
	}

	absolutePath, err := filepath.Abs(path)

	if err != nil {
		return false
	}

	relativePath, err := filepath.Rel(
		absoluteBase,
		absolutePath,
	)

	if err != nil {
		return false
	}

	if relativePath == "." {
		return true
	}

	return relativePath != ".." &&
		!strings.HasPrefix(
			relativePath,
			".."+string(os.PathSeparator),
		) &&
		!filepath.IsAbs(relativePath)
}

func main() {
	ctx := context.Background()

	generator, err := NewEDIFACTOrderGenerator()
	if err != nil {
		fmt.Printf(
			"Error creating generator: %v\n",
			err,
		)
		return
	}

	writer := NewEDIWriter("./edi_output")

	order := EDIOrder{
		InterchangeSenderID:   "SENDERID",
		InterchangeReceiverID: "RECEIVERID",
		InterchangeControlRef: "12345",
		MessageRefNumber:      "12345",
		OrderNumber:           "PO-2024-001",
		OrderDate:             time.Now(),
		Currency:              "USD",
		CurrencyQualifier:     "2",

		Buyer: Address{
			Name: "Acme Corporation",
			Lines: []string{
				"123 Main St",
				"Suite 100",
				"New York",
				"NY 10001",
			},
			ID:     "BUYER001",
			IDType: "9",
		},

		Seller: Address{
			Name: "Supplier Inc",
			Lines: []string{
				"456 Supply Ave",
				"Industrial Park",
				"Chicago",
				"IL 60601",
			},
			ID:     "SUP001",
			IDType: "9",
		},

		Delivery: Address{
			Name: "Acme Warehouse",
			Lines: []string{
				"789 Distribution Blvd",
				"Warehouse 5",
				"Newark",
				"NJ 07101",
			},
		},

		DeliveryDate:  time.Now().AddDate(0, 0, 7),
		DeliveryTerms: "CFR",
		PaymentTerms:  "Net 30",

		Items: []EDIOrderItem{
			{
				LineNumber:       1,
				BuyerItemCode:    "ITEM001",
				SupplierItemCode: "SUP-001",
				Quantity:         10,
				UnitPrice:        25.50,
				UnitOfMeasure:    "PCE",
				Description:      "Widget Type A",
				TaxRate:          10.0,
				Amount:           255.00,
			},
			{
				LineNumber:       2,
				BuyerItemCode:    "ITEM002",
				SupplierItemCode: "SUP-002",
				Quantity:         5,
				UnitPrice:        99.99,
				UnitOfMeasure:    "PCE",
				Description:      "Gadget Pro",
				TaxRate:          10.0,
				Amount:           499.95,
			},
		},

		TotalAmount:   754.95,
		TotalLines:    2,
		TotalQuantity: 15,
		TestIndicator: 1,

		MessageVersion:    "D",
		MessageRelease:    "96A",
		ResponsibleAgency: "UN",
		AssociationCode:   "EAN008",
		SyntaxIdentifier:  "UNOA",
		SyntaxVersion:     "2",
	}

	var buffer strings.Builder

	if err := generator.Generate(
		ctx,
		order,
		&buffer,
	); err != nil {
		fmt.Printf(
			"Error generating EDIFACT message: %v\n",
			err,
		)
		return
	}

	ediMessage := buffer.String()

	filename, err := writer.WriteOrder(
		ctx,
		order,
		ediMessage,
	)
	if err != nil {
		fmt.Printf(
			"Error writing file: %v\n",
			err,
		)
		return
	}

	fmt.Printf(
		"EDIFACT order generated successfully: %s\n",
		filename,
	)

	fmt.Println()
	fmt.Println("EDIFACT Message Content:")
	fmt.Print(ediMessage)
}
