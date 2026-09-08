// Package api exposes the HTTP surface the frontend talks to: SME
// onboarding kickoff and invoice creation/listing. It deliberately does not
// implement the full KYC document-upload wizard — that's multipart-heavy
// and belongs in its own handler once you wire real document capture; the
// onboarding handler here covers stages 1-2 (create user, provision
// wallet) so you have something end-to-end to build the frontend against.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/example/sme-collection/internal/bmoni"
	"github.com/example/sme-collection/internal/invoice"
	"github.com/example/sme-collection/internal/signer"
	"github.com/example/sme-collection/internal/store"
)

// Server holds every dependency the HTTP handlers need.
type Server struct {
	BMONI              *bmoni.Client
	SMEs               store.SMEStore
	Invoices           store.InvoiceStore
	WithdrawalAccounts store.WithdrawalAccountStore
	Withdrawals        store.WithdrawalStore
	Log                *slog.Logger

	// KeyStore persists exported owner-key hex strings, keyed by BMONI
	// user ID (the id is known before our own SME record is written, and
	// stays stable even if the SME row is ever recreated).
	// This is intentionally a separate, narrow interface from SMEStore:
	// it's the one piece of genuinely sensitive material in this system,
	// and you may want it backed by a KMS/HSM rather than your main
	// database. A trivial in-memory implementation is provided below for
	// local development only.
	Keys KeyStore
}

// KeyStore persists owner-key material. Implement this against a real
// secrets manager (AWS KMS, GCP Secret Manager, Vault, etc.) before
// handling real funds — MemoryKeyStore exists only to make the service
// runnable locally. See internal/keystore for a KMS-backed implementation.
type KeyStore interface {
	Put(ctx context.Context, smeID, hexKey string) error
	Get(ctx context.Context, smeID string) (string, error)
}

// Routes registers every handler on mux.
func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/smes", s.handleOnboardSME)
	mux.HandleFunc("GET /api/smes/{id}", s.handleGetSME)
	mux.HandleFunc("GET /api/smes/{id}/balances", s.handleGetBalances)
	mux.HandleFunc("POST /api/smes/{id}/kyc/nigeria", s.handleSubmitNGNKYC)
	mux.HandleFunc("POST /api/smes/{id}/kyc/documents/identification", s.handleUploadIdentificationDocument)
	mux.HandleFunc("POST /api/smes/{id}/invoices", s.handleCreateInvoice)
	mux.HandleFunc("GET /api/smes/{id}/invoices", s.handleListInvoices)
	mux.HandleFunc("POST /api/smes/{id}/withdrawal-accounts/nigeria/verify", s.handleVerifyNigerianAccount)
	mux.HandleFunc("POST /api/smes/{id}/withdrawal-accounts/nigeria", s.handleRegisterWithdrawalAccount)
	mux.HandleFunc("GET /api/smes/{id}/withdrawal-accounts", s.handleListWithdrawalAccounts)
	mux.HandleFunc("POST /api/smes/{id}/withdrawals", s.handleCreateWithdrawal)
	mux.HandleFunc("GET /api/smes/{id}/withdrawals", s.handleListWithdrawals)
	mux.HandleFunc("GET /api/smes/{id}/withdrawals/{withdrawalId}", s.handleGetWithdrawal)
}

// handleOnboardSME runs BMONI lifecycle stages 1-2: create the BMONI user,
// generate an owner key, request the owner-proof challenge, sign it, and
// provision the smart wallet. Stages 3-6 (KYC, Nigeria rail activation,
// deposit routing) are separate calls you trigger once the SME has
// completed KYC in the frontend — they're not in this handler because they
// depend on document uploads and a BVN, not just a business name/email.
func (s *Server) handleOnboardSME(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BusinessName string `json:"businessName"`
		FirstName    string `json:"firstName"`
		LastName     string `json:"lastName"`
		Email        string `json:"email"`
		PhoneNumber  string `json:"phoneNumber"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.BusinessName == "" || req.FirstName == "" || req.Email == "" || req.PhoneNumber == "" {
		httpError(w, http.StatusBadRequest, "businessName, firstName, email, and phoneNumber are required")
		return
	}

	ctx := r.Context()

	bmoniUserID, err := s.BMONI.CreateUser(ctx, bmoni.CreateUserParams{
		FirstName:   req.FirstName,
		LastName:    req.LastName,
		Email:       req.Email,
		PhoneNumber: req.PhoneNumber,
	})
	if err != nil {
		s.Log.Error("bmoni create user failed", "error", err)
		httpError(w, http.StatusBadGateway, "could not create BMONI user")
		return
	}

	key, err := signer.GenerateOwnerKey()
	if err != nil {
		s.Log.Error("owner key generation failed", "error", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	const ngnCurrency = "CNGN"
	challenge, err := s.BMONI.RequestOwnerProofChallenge(ctx, bmoniUserID, ngnCurrency, key.Address())
	if err != nil {
		s.Log.Error("owner proof challenge failed", "error", err)
		httpError(w, http.StatusBadGateway, "could not start wallet provisioning")
		return
	}

	sig, err := key.SignMessage(challenge.Message)
	if err != nil {
		s.Log.Error("owner proof signing failed", "error", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	wallet, err := s.BMONI.CreateManagedWallet(ctx, bmoniUserID, ngnCurrency, key.Address(), challenge.ChallengeID, sig)
	if err != nil {
		s.Log.Error("create managed wallet failed", "error", err)
		httpError(w, http.StatusBadGateway, "could not provision wallet")
		return
	}

	// Persist the owner key BEFORE the SME record, so a crash never leaves
	// a wallet address on record with no way to sign for it.
	if err := s.Keys.Put(ctx, bmoniUserID, key.Export()); err != nil {
		s.Log.Error("owner key persistence failed", "error", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	sme := &store.SME{
		ID:               newID(),
		BusinessName:     req.BusinessName,
		FirstName:        req.FirstName,
		LastName:         req.LastName,
		Email:            req.Email,
		PhoneNumber:      req.PhoneNumber,
		CreatedAt:        time.Now().UTC(),
		BmoniUserID:      bmoniUserID,
		OwnerAddress:     key.Address(),
		SmartWalletID:    wallet.ID,
		NGNWalletAddress: wallet.Address,
		OnboardingStatus: store.OnboardingStatusPendingKYC,
	}
	if err := s.SMEs.Create(ctx, sme); err != nil {
		s.Log.Error("sme persistence failed", "error", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	writeJSON(w, http.StatusCreated, sme)
}

func (s *Server) handleGetSME(w http.ResponseWriter, r *http.Request) {
	sme, err := s.SMEs.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "sme not found")
		return
	} else if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, sme)
}

// handleGetBalances proxies the SME's live wallet balances from BMONI —
// deliberately not cached or persisted locally, since a stale balance in a
// payments product is worse than a slightly slower read.
func (s *Server) handleGetBalances(w http.ResponseWriter, r *http.Request) {
	sme, err := s.getSMEOr404(w, r)
	if err != nil {
		return
	}
	balances, err := s.BMONI.GetBalances(r.Context(), sme.BmoniUserID)
	if err != nil {
		s.Log.Error("get balances failed", "sme_id", sme.ID, "error", err)
		httpError(w, http.StatusBadGateway, "could not fetch balances")
		return
	}
	writeJSON(w, http.StatusOK, balances)
}

func (s *Server) handleCreateInvoice(w http.ResponseWriter, r *http.Request) {
	smeID := r.PathValue("id")
	if _, err := s.SMEs.Get(r.Context(), smeID); errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "sme not found")
		return
	}

	var req struct {
		CustomerName  string `json:"customerName"`
		CustomerEmail string `json:"customerEmail"`
		AmountNGN     string `json:"amountNgn"`
		Description   string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.AmountNGN == "" {
		httpError(w, http.StatusBadRequest, "amountNgn is required")
		return
	}

	inv, err := invoice.Create(r.Context(), s.Invoices, invoice.CreateParams{
		SMEID:         smeID,
		CustomerName:  req.CustomerName,
		CustomerEmail: req.CustomerEmail,
		AmountNGN:     req.AmountNGN,
		Description:   req.Description,
	})
	if err != nil {
		s.Log.Error("invoice creation failed", "error", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	writeJSON(w, http.StatusCreated, inv)
}

func (s *Server) handleListInvoices(w http.ResponseWriter, r *http.Request) {
	invoices, err := s.Invoices.ListInvoicesBySME(r.Context(), r.PathValue("id"))
	if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, invoices)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}