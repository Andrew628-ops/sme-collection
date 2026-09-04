// Package store defines the persistence interfaces the rest of the service
// codes against, plus an in-memory implementation for local development.
//
// Everything else in this codebase (api handlers, webhook handler, invoice
// matcher) depends only on the interfaces below — swap MemoryStore for a
// Postgres-backed implementation later without touching them.
package store

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is returned by any Get/lookup method that finds nothing.
var ErrNotFound = errors.New("store: not found")

// SME is one onboarded small business — the tenant of this product.
type SME struct {
	ID           string // our own primary key (uuid)
	BusinessName string
	Email        string
	CreatedAt    time.Time

	// BMONI linkage
	BmoniUserID      string
	OwnerAddress     string // 0x... — public, safe to store in the clear
	SmartWalletID    string
	NGNWalletAddress string
	OnboardingStatus string // e.g. "pending_kyc", "ngn_active"

	// NGN collection account, once provisioned
	NGNAccountNumber string
	NGNBankName      string
}

// Invoice is a single payment request an SME has issued to one of their
// customers.
type Invoice struct {
	ID        string
	SMEID     string
	Reference string // short human-facing code, e.g. "INV-A3F9" — ask customers to
	// include this in the transfer narration when their bank supports it
	CustomerName      string
	CustomerEmail     string
	AmountNGN         string // decimal string, e.g. "15000.00" — never a float
	Description       string
	Status            InvoiceStatus
	CreatedAt         time.Time
	MatchedAt         *time.Time
	MatchedDepositRef string // BMONI's identifier for the deposit that paid this, once matched
}

// InvoiceStatus is a small closed set — keep matching logic exhaustive over
// this rather than stringly-typed comparisons elsewhere.
type InvoiceStatus string

const (
	InvoiceStatusOpen    InvoiceStatus = "open"
	InvoiceStatusMatched InvoiceStatus = "matched" // a deposit was matched to it
	InvoiceStatusPaid    InvoiceStatus = "paid"    // matched AND funds confirmed settled
	InvoiceStatusExpired InvoiceStatus = "expired"
	InvoiceStatusVoid    InvoiceStatus = "void"
)

// SMEStore persists SME records.
type SMEStore interface {
	Create(ctx context.Context, s *SME) error
	Get(ctx context.Context, id string) (*SME, error)
	GetByBmoniUserID(ctx context.Context, bmoniUserID string) (*SME, error)
	Update(ctx context.Context, s *SME) error
}

// InvoiceStore persists invoices and supports the lookups the deposit
// matcher needs: every currently-open invoice for a given SME, so an
// incoming webhook can be matched by amount (and reference, when present).
//
// Methods are named CreateInvoice/GetInvoice/etc rather than the shorter
// Create/Get so that a single concrete type (see MemoryStore) can implement
// both SMEStore and InvoiceStore without a method-signature collision.
type InvoiceStore interface {
	CreateInvoice(ctx context.Context, inv *Invoice) error
	GetInvoice(ctx context.Context, id string) (*Invoice, error)
	ListInvoicesBySME(ctx context.Context, smeID string) ([]*Invoice, error)
	ListOpenInvoicesBySME(ctx context.Context, smeID string) ([]*Invoice, error)
	UpdateInvoice(ctx context.Context, inv *Invoice) error
}