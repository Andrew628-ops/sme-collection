package invoice

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/example/sme-collection/internal/store"
)

// Deposit is a normalized view of a BMONI employee.deposit.completed event —
// map the raw webhook payload onto this in the webhook handler, so matching
// logic here doesn't depend on BMONI's wire format.
type Deposit struct {
	BmoniUserID string
	AmountNGN   string // decimal string, exactly as BMONI reports it
	// Narration is the bank transfer's free-text memo, when the underlying
	// rail preserves one. BMONI's documented webhook payload does not
	// currently guarantee this field — verify against a real sandbox
	// delivery before relying on it; the amount-based fallback below works
	// either way.
	Narration  string
	DepositRef string // BMONI's identifier for this specific deposit, for idempotency
	ReceivedAt time.Time
}

// ErrNoMatch means no open invoice matched this deposit at all — surface it
// to the SME as an unmatched/unallocated payment for manual reconciliation.
// Do not discard the deposit.
var ErrNoMatch = errors.New("invoice: no open invoice matches this deposit")

// ErrAmbiguousMatch means more than one open invoice matches equally well
// (typically: two open invoices for the same SME share the same amount,
// and neither could be distinguished by reference). Resolving this
// automatically risks crediting the wrong customer's invoice — surface it
// for manual matching instead.
var ErrAmbiguousMatch = errors.New("invoice: more than one open invoice matches this deposit")

var referencePattern = regexp.MustCompile(`INV-[A-Z0-9]{6}`)

// Match finds the single open invoice a deposit should settle, using two
// strategies in order:
//
//  1. Reference match: if the deposit's narration contains an invoice
//     reference code (e.g. a customer typed "INV-7K4QF2" into their bank
//     transfer memo), match on that directly — this is unambiguous even if
//     amounts collide.
//  2. Amount match: among the SME's open invoices, find those whose
//     AmountNGN equals the deposit's amount exactly. Exactly one match
//     settles the invoice; zero is ErrNoMatch; more than one is
//     ErrAmbiguousMatch.
//
// Match does not mutate anything — call MarkMatched with the result to
// actually update the invoice.
func Match(ctx context.Context, smes store.SMEStore, invoices store.InvoiceStore, d Deposit) (*store.Invoice, error) {
	sme, err := smes.GetByBmoniUserID(ctx, d.BmoniUserID)
	if err != nil {
		return nil, fmt.Errorf("resolve sme for bmoni user %s: %w", d.BmoniUserID, err)
	}

	open, err := invoices.ListOpenInvoicesBySME(ctx, sme.ID)
	if err != nil {
		return nil, fmt.Errorf("list open invoices for sme %s: %w", sme.ID, err)
	}
	if len(open) == 0 {
		return nil, ErrNoMatch
	}

	if ref := extractReference(d.Narration); ref != "" {
		for _, inv := range open {
			if inv.Reference == ref {
				return inv, nil
			}
		}
		// A reference was present but didn't match any open invoice — fall
		// through to amount matching rather than failing outright, in case
		// the invoice was already matched/paid and this is a duplicate or
		// correction.
	}

	var candidates []*store.Invoice
	for _, inv := range open {
		if inv.AmountNGN == d.AmountNGN {
			candidates = append(candidates, inv)
		}
	}

	switch len(candidates) {
	case 0:
		return nil, ErrNoMatch
	case 1:
		return candidates[0], nil
	default:
		return nil, ErrAmbiguousMatch
	}
}

// MarkMatched transitions an invoice from open to matched and records which
// deposit paid it. Call this from the webhook handler once Match succeeds.
//
// This sets status to "matched", not "paid" — treat "matched" as
// provisionally settled and promote to "paid" only after any settlement
// delay your BMONI environment applies has elapsed, if applicable to your
// rail. For NGN deposits this is typically immediate; adjust if you observe
// otherwise in sandbox.
func MarkMatched(ctx context.Context, invoices store.InvoiceStore, inv *store.Invoice, d Deposit) error {
	now := time.Now().UTC()
	inv.Status = store.InvoiceStatusMatched
	inv.MatchedAt = &now
	inv.MatchedDepositRef = d.DepositRef
	return invoices.UpdateInvoice(ctx, inv)
}

func extractReference(narration string) string {
	return referencePattern.FindString(strings.ToUpper(narration))
}