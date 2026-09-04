// Package webhook receives BMONI's employee.* event deliveries, verifies
// their signature, and hands deposit events to the invoice matcher.
package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/example/sme-collection/internal/invoice"
	"github.com/example/sme-collection/internal/store"
)

// SignatureHeader is the header BMONI signs deliveries with. Confirm this
// name and the exact signing scheme (this implementation assumes
// hex(HMAC-SHA256(rawBody, secret)), the common convention) against a real
// sandbox delivery before going live — adjust verify() if BMONI's docs
// specify something else (e.g. a timestamp+body construction, or base64
// instead of hex).
const SignatureHeader = "X-Webhook-Signature"

// event is the subset of BMONI's webhook envelope this handler cares about.
// BMONI wraps every delivery in this shape regardless of event type; Data
// is re-parsed per event below.
type event struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

// depositCompletedPayload is the employee.deposit.completed event body.
// Field names are best-effort from BMONI's docs — verify against a real
// sandbox delivery and adjust; unknown fields are ignored by
// encoding/json, so extra fields BMONI adds later won't break this.
type depositCompletedPayload struct {
	UserID     string `json:"userId"`
	Amount     string `json:"amount"`
	Currency   string `json:"currency"`
	Narration  string `json:"narration"`
	DepositRef string `json:"depositRef"`
}

// Handler processes inbound BMONI webhook deliveries.
type Handler struct {
	secret   string
	smes     store.SMEStore
	invoices store.InvoiceStore
	log      *slog.Logger
}

// New builds a webhook Handler. secret is the value BMONI returned from
// POST /v1/webhooks/config — load it from your secrets manager, never a
// plain env var, in production.
func New(secret string, smes store.SMEStore, invoices store.InvoiceStore, log *slog.Logger) *Handler {
	if log == nil {
		log = slog.Default()
	}
	return &Handler{secret: secret, smes: smes, invoices: invoices, log: log}
}

// ServeHTTP implements http.Handler.
//
// It always responds quickly (2xx for anything successfully processed or
// safely ignorable, so BMONI doesn't retry-storm) and does the actual
// matching synchronously, since invoice matching is fast and has no
// external side effects beyond a store write. Move this to a queue if you
// later add slow downstream work (e.g. sending a receipt email) — don't do
// that work inline here.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20)) // 1MiB cap, plenty for a webhook body
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	if !h.verify(r.Header.Get(SignatureHeader), body) {
		h.log.Warn("webhook signature verification failed")
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}

	var evt event
	if err := json.Unmarshal(body, &evt); err != nil {
		http.Error(w, "malformed payload", http.StatusBadRequest)
		return
	}

	switch evt.Event {
	case "employee.deposit.completed":
		h.handleDeposit(r.Context(), evt.Data)
	default:
		h.log.Info("ignoring unhandled webhook event", "event", evt.Event)
	}

	// Acknowledge receipt regardless of match outcome — a no-match or
	// ambiguous-match is a business condition to surface in the dashboard,
	// not a delivery failure BMONI should retry.
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) handleDeposit(ctx context.Context, raw json.RawMessage) {
	var p depositCompletedPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		h.log.Error("malformed deposit payload", "error", err)
		return
	}

	d := invoice.Deposit{
		BmoniUserID: p.UserID,
		AmountNGN:   p.Amount,
		Narration:   p.Narration,
		DepositRef:  p.DepositRef,
		ReceivedAt:  time.Now().UTC(),
	}

	matched, err := invoice.Match(ctx, h.smes, h.invoices, d)
	switch {
	case err == nil:
		if err := invoice.MarkMatched(ctx, h.invoices, matched, d); err != nil {
			h.log.Error("failed to persist invoice match", "invoice_id", matched.ID, "error", err)
			return
		}
		h.log.Info("matched deposit to invoice",
			"invoice_id", matched.ID, "reference", matched.Reference, "deposit_ref", p.DepositRef)

	case errors.Is(err, invoice.ErrNoMatch):
		// Expected on webhook redelivery for an already-matched invoice, and
		// on genuine unallocated payments. Surface the latter in the
		// dashboard as "unmatched deposits" — do not silently drop the money.
		h.log.Warn("deposit did not match any open invoice",
			"bmoni_user_id", p.UserID, "amount", p.Amount, "deposit_ref", p.DepositRef)

	case errors.Is(err, invoice.ErrAmbiguousMatch):
		h.log.Warn("deposit matched multiple open invoices, needs manual reconciliation",
			"bmoni_user_id", p.UserID, "amount", p.Amount, "deposit_ref", p.DepositRef)

	default:
		h.log.Error("invoice matching failed", "error", err)
	}
}

// verify checks the HMAC-SHA256 hex signature of body against h.secret,
// using a constant-time comparison to avoid timing side-channels.
func (h *Handler) verify(signature string, body []byte) bool {
	if signature == "" || h.secret == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(h.secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(signature), []byte(expected)) == 1
}