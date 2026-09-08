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
	FirstName    string // the business owner's name — required by BMONI at user creation
	LastName     string
	Email        string
	PhoneNumber  string
	CreatedAt    time.Time

	// BMONI linkage
	BmoniUserID      string
	OwnerAddress     string // 0x... — public, safe to store in the clear
	SmartWalletID    string
	NGNWalletAddress string
	OnboardingStatus string // see OnboardingStatus* constants below

	// NGN collection account, once provisioned
	NGNAccountNumber string
	NGNBankName      string
}

// Onboarding status values, set by internal/api's handlers as the SME
// moves through the BMONI lifecycle. Stored as a plain string (not its own
// column-backed enum type) so adding a new stage doesn't require a schema
// migration — just a new constant here.
const (
	OnboardingStatusPendingKYC   = "pending_kyc"   // wallet provisioned, KYC not yet submitted
	OnboardingStatusKYCSubmitted = "kyc_submitted" // PatchKYC succeeded, not yet activated
	OnboardingStatusKYCActivated = "kyc_activated" // ActivateKYC succeeded, rail not yet started
	OnboardingStatusNGNActive    = "ngn_active"    // StartNigeria succeeded — SME can collect payments
)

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

// WithdrawalAccount is a Nigerian bank account an SME has registered with
// BMONI as a withdrawal destination (see bank-accounts/withdrawal-accounts
// in the bmoni client). Registering is a one-time step per bank account —
// BmoniBankAccountID is what subsequent offramp calls reference.
type WithdrawalAccount struct {
	ID                 string
	SMEID              string
	BmoniBankAccountID string
	AccountNumber      string
	BankCode           string
	BankName           string
	AccountHolderName  string
	CreatedAt          time.Time
}

// Withdrawal is one attempt to move money out of an SME's smart wallet to
// a registered bank account — an audit trail for real money movement, kept
// independent of BMONI's own proposal record so this system still has a
// history even if a BMONI proposal expires or is queried long after the
// fact.
type Withdrawal struct {
	ID                  string
	SMEID               string
	WithdrawalAccountID string
	AmountNGN           string // decimal string — never float64, see Invoice.AmountNGN
	BmoniProposalID     string
	Status              string // mirrors the BMONI proposal status — see WithdrawalStatus* below
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// Withdrawal status values mirror whatever BMONI's proposal status field
// reports (PENDING_APPROVALS, PENDING_SIGNATURES, COMPLETED, FAILED, etc.)
// — kept as a plain string rather than a closed enum here because this
// system doesn't originate the status, BMONI does, and constraining it
// risks silently dropping a legitimate BMONI status this code doesn't
// know about yet.
const (
	WithdrawalStatusPendingSignature = "pending_signature" // set locally, before SubmitSignature succeeds
	WithdrawalStatusSubmitted        = "submitted"         // signature submitted, awaiting BMONI settlement
	WithdrawalStatusFailed           = "failed"
)

// WithdrawalAccountStore persists registered withdrawal destinations.
type WithdrawalAccountStore interface {
	CreateWithdrawalAccount(ctx context.Context, wa *WithdrawalAccount) error
	GetWithdrawalAccount(ctx context.Context, id string) (*WithdrawalAccount, error)
	ListWithdrawalAccountsBySME(ctx context.Context, smeID string) ([]*WithdrawalAccount, error)
}

// WithdrawalStore persists withdrawal attempts.
type WithdrawalStore interface {
	CreateWithdrawal(ctx context.Context, w *Withdrawal) error
	GetWithdrawal(ctx context.Context, id string) (*Withdrawal, error)
	ListWithdrawalsBySME(ctx context.Context, smeID string) ([]*Withdrawal, error)
	UpdateWithdrawal(ctx context.Context, w *Withdrawal) error
}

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