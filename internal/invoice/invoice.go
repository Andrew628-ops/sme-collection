// Package invoice contains the product logic BMONI doesn't provide: turning
// a single shared NGN collection account (one VBA per SME, not per
// invoice — see the lifecycle docs) into per-invoice payment tracking.
package invoice

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"time"

	"github.com/example/sme-collection/internal/store"
)

// referenceAlphabet avoids visually-ambiguous characters (0/O, 1/I/L) since
// customers may need to type this into a bank transfer narration field.
const referenceAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

// NewReference generates a short, human-typeable invoice code such as
// "INV-7K4QF2". Collision probability is low enough for per-SME uniqueness
// at small-business volumes; enforce a DB-level unique constraint on
// (sme_id, reference) once you're on Postgres.
func NewReference() (string, error) {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate reference: %w", err)
	}
	enc := base32.NewEncoding(referenceAlphabet).WithPadding(base32.NoPadding)
	return "INV-" + enc.EncodeToString(buf)[:6], nil
}

// CreateParams are the caller-supplied fields for a new invoice.
type CreateParams struct {
	SMEID         string
	CustomerName  string
	CustomerEmail string
	AmountNGN     string // decimal string — validate upstream that it parses and has <=2 dp
	Description   string
}

// Create builds and persists a new open invoice with a fresh reference
// code.
func Create(ctx context.Context, invoices store.InvoiceStore, p CreateParams) (*store.Invoice, error) {
	ref, err := NewReference()
	if err != nil {
		return nil, err
	}
	inv := &store.Invoice{
		ID:            newID(),
		SMEID:         p.SMEID,
		Reference:     ref,
		CustomerName:  p.CustomerName,
		CustomerEmail: p.CustomerEmail,
		AmountNGN:     p.AmountNGN,
		Description:   p.Description,
		Status:        store.InvoiceStatusOpen,
		CreatedAt:     time.Now().UTC(),
	}
	if err := invoices.CreateInvoice(ctx, inv); err != nil {
		return nil, fmt.Errorf("persist invoice: %w", err)
	}
	return inv, nil
}

// newID is a tiny dependency-free unique-id generator (not a real UUID —
// swap for google/uuid or Postgres's gen_random_uuid() when you add a real
// datastore).
func newID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("%x", buf)
}
