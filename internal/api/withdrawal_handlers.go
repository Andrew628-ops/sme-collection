// This file implements stage 6 (move money) for the Nigeria rail: verify
// → register → offramp → sign → submit, per
// https://bkey.mintlify.app/api-reference/ngn-rails.
//
// This is the one place in the whole codebase that actually moves money,
// so it's worth reading start to finish rather than skimming: every
// handler here either reads BMONI state or, in handleCreateWithdrawal,
// signs a transfer with the SME's owner key.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/example/sme-collection/internal/signer"
	"github.com/example/sme-collection/internal/store"
)

func (s *Server) handleVerifyNigerianAccount(w http.ResponseWriter, r *http.Request) {
	sme, err := s.getSMEOr404(w, r)
	if err != nil {
		return
	}

	var req struct {
		AccountNumber string `json:"accountNumber"`
		BankCode      string `json:"bankCode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.AccountNumber == "" || req.BankCode == "" {
		httpError(w, http.StatusBadRequest, "accountNumber and bankCode are required")
		return
	}

	holderName, err := s.BMONI.VerifyNigerianAccount(r.Context(), sme.BmoniUserID, req.AccountNumber, req.BankCode)
	if err != nil {
		// A 404-shaped APIError here typically just means "no account
		// found for that number/bank pair" — let the SME correct the
		// input rather than treating it as a server error.
		s.Log.Warn("account verification failed", "sme_id", sme.ID, "error", err)
		httpError(w, http.StatusUnprocessableEntity, "could not verify that account number and bank")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"accountHolderName": holderName})
}

func (s *Server) handleRegisterWithdrawalAccount(w http.ResponseWriter, r *http.Request) {
	sme, err := s.getSMEOr404(w, r)
	if err != nil {
		return
	}

	var req struct {
		AccountNumber     string `json:"accountNumber"`
		BankCode          string `json:"bankCode"`
		BankName          string `json:"bankName"`
		AccountHolderName string `json:"accountHolderName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for field, val := range map[string]string{
		"accountNumber": req.AccountNumber, "bankCode": req.BankCode,
		"bankName": req.BankName, "accountHolderName": req.AccountHolderName,
	} {
		if val == "" {
			httpError(w, http.StatusBadRequest, field+" is required — call verify first to obtain accountHolderName")
			return
		}
	}

	ctx := r.Context()
	bmoniID, err := s.BMONI.RegisterWithdrawalAccount(ctx, sme.BmoniUserID, req.AccountNumber, req.BankCode, req.BankName, req.AccountHolderName)
	if err != nil {
		s.Log.Error("withdrawal account registration failed", "sme_id", sme.ID, "error", err)
		httpError(w, http.StatusBadGateway, "could not register withdrawal account")
		return
	}

	wa := &store.WithdrawalAccount{
		ID:                 newID(),
		SMEID:              sme.ID,
		BmoniBankAccountID: bmoniID,
		AccountNumber:      req.AccountNumber,
		BankCode:           req.BankCode,
		BankName:           req.BankName,
		AccountHolderName:  req.AccountHolderName,
		CreatedAt:          time.Now().UTC(),
	}
	if err := s.WithdrawalAccounts.CreateWithdrawalAccount(ctx, wa); err != nil {
		s.Log.Error("withdrawal account persistence failed", "sme_id", sme.ID, "error", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	writeJSON(w, http.StatusCreated, wa)
}

func (s *Server) handleListWithdrawalAccounts(w http.ResponseWriter, r *http.Request) {
	sme, err := s.getSMEOr404(w, r)
	if err != nil {
		return
	}
	accounts, err := s.WithdrawalAccounts.ListWithdrawalAccountsBySME(r.Context(), sme.ID)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, accounts)
}

// handleCreateWithdrawal runs the full offramp: create the BMONI proposal,
// fetch its sign payload, sign the digest with the SME's owner key, and
// submit the signature. It persists a local Withdrawal record before
// attempting to sign, so a crash mid-flow leaves an auditable
// "pending_signature" row rather than silent, unrecorded money movement.
func (s *Server) handleCreateWithdrawal(w http.ResponseWriter, r *http.Request) {
	sme, err := s.getSMEOr404(w, r)
	if err != nil {
		return
	}

	var req struct {
		WithdrawalAccountID string `json:"withdrawalAccountId"`
		AmountNGN           string `json:"amountNgn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.WithdrawalAccountID == "" || req.AmountNGN == "" {
		httpError(w, http.StatusBadRequest, "withdrawalAccountId and amountNgn are required")
		return
	}

	ctx := r.Context()

	wa, err := s.WithdrawalAccounts.GetWithdrawalAccount(ctx, req.WithdrawalAccountID)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "withdrawal account not found")
		return
	} else if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if wa.SMEID != sme.ID {
		// Don't distinguish this from a plain 404 — confirming that a
		// withdrawal-account id exists but belongs to someone else is an
		// information leak.
		httpError(w, http.StatusNotFound, "withdrawal account not found")
		return
	}

	withdrawal := &store.Withdrawal{
		ID:                  newID(),
		SMEID:               sme.ID,
		WithdrawalAccountID: wa.ID,
		AmountNGN:           req.AmountNGN,
		Status:              store.WithdrawalStatusPendingSignature,
		CreatedAt:           time.Now().UTC(),
		UpdatedAt:           time.Now().UTC(),
	}
	if err := s.Withdrawals.CreateWithdrawal(ctx, withdrawal); err != nil {
		s.Log.Error("withdrawal persistence failed", "sme_id", sme.ID, "error", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	proposal, err := s.BMONI.CreateNigeriaOfframp(ctx, sme.BmoniUserID, sme.SmartWalletID, wa.BmoniBankAccountID, req.AmountNGN)
	if err != nil {
		s.failWithdrawal(ctx, withdrawal, "create offramp proposal", err)
		httpError(w, http.StatusBadGateway, "could not create withdrawal proposal")
		return
	}
	withdrawal.BmoniProposalID = proposal.ProposalID

	payload, err := s.BMONI.GetSignPayload(ctx, sme.BmoniUserID, proposal.ProposalID)
	if err != nil {
		s.failWithdrawal(ctx, withdrawal, "fetch sign payload", err)
		httpError(w, http.StatusBadGateway, "could not fetch signing payload")
		return
	}

	hexKey, err := s.Keys.Get(ctx, sme.BmoniUserID)
	if err != nil {
		s.failWithdrawal(ctx, withdrawal, "load owner key", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}
	ownerKey, err := signer.LoadOwnerKey(hexKey)
	if err != nil {
		s.failWithdrawal(ctx, withdrawal, "parse owner key", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}
	// Defense in depth: confirm the key we loaded actually owns this
	// SME's smart wallet before using it to sign anything. A mismatch
	// here means a KeyStore bug or data corruption, not a BMONI error —
	// worth treating as a hard stop rather than signing anyway.
	if ownerKey.Address() != sme.OwnerAddress {
		s.failWithdrawal(ctx, withdrawal, "owner key mismatch",
			errors.New("loaded key address does not match sme.OwnerAddress"))
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	signature, err := ownerKey.SignDigest(payload.HashToSign)
	if err != nil {
		s.failWithdrawal(ctx, withdrawal, "sign digest", err)
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	updatedProposal, err := s.BMONI.SubmitSignature(ctx, sme.BmoniUserID, proposal.ProposalID, signature)
	if err != nil {
		s.failWithdrawal(ctx, withdrawal, "submit signature", err)
		httpError(w, http.StatusBadGateway, "could not submit withdrawal signature")
		return
	}

	withdrawal.Status = store.WithdrawalStatusSubmitted
	withdrawal.UpdatedAt = time.Now().UTC()
	if err := s.Withdrawals.UpdateWithdrawal(ctx, withdrawal); err != nil {
		s.Log.Error("failed to persist withdrawal completion", "withdrawal_id", withdrawal.ID, "error", err)
	}

	s.Log.Info("withdrawal signed and submitted",
		"withdrawal_id", withdrawal.ID, "sme_id", sme.ID, "proposal_id", proposal.ProposalID, "bmoni_status", updatedProposal.Status)

	writeJSON(w, http.StatusOK, withdrawal)
}

// failWithdrawal records a failed withdrawal attempt rather than leaving
// its status stuck at "pending_signature" indefinitely.
func (s *Server) failWithdrawal(ctx context.Context, withdrawal *store.Withdrawal, step string, cause error) {
	s.Log.Error("withdrawal failed", "withdrawal_id", withdrawal.ID, "step", step, "error", cause)
	withdrawal.Status = store.WithdrawalStatusFailed
	withdrawal.UpdatedAt = time.Now().UTC()
	if err := s.Withdrawals.UpdateWithdrawal(ctx, withdrawal); err != nil {
		s.Log.Error("failed to persist withdrawal failure", "withdrawal_id", withdrawal.ID, "error", err)
	}
}

// handleGetWithdrawal returns the local withdrawal record, refreshed
// against BMONI's current proposal status when one has been submitted —
// BMONI's proposal state can advance (e.g. PENDING_SIGNATURES →
// COMPLETED) after this service's own submission call returns.
func (s *Server) handleGetWithdrawal(w http.ResponseWriter, r *http.Request) {
	sme, err := s.getSMEOr404(w, r)
	if err != nil {
		return
	}

	ctx := r.Context()
	withdrawal, err := s.Withdrawals.GetWithdrawal(ctx, r.PathValue("withdrawalId"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && withdrawal.SMEID != sme.ID) {
		httpError(w, http.StatusNotFound, "withdrawal not found")
		return
	} else if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if withdrawal.BmoniProposalID != "" && withdrawal.Status == store.WithdrawalStatusSubmitted {
		if proposal, err := s.BMONI.GetProposal(ctx, sme.BmoniUserID, withdrawal.BmoniProposalID); err == nil {
			if proposal.Status != withdrawal.Status {
				withdrawal.Status = proposal.Status
				withdrawal.UpdatedAt = time.Now().UTC()
				_ = s.Withdrawals.UpdateWithdrawal(ctx, withdrawal)
			}
		} else {
			s.Log.Warn("could not refresh proposal status", "withdrawal_id", withdrawal.ID, "error", err)
		}
	}

	writeJSON(w, http.StatusOK, withdrawal)
}

// handleListWithdrawals returns local withdrawal history as recorded —
// unlike handleGetWithdrawal, it does not re-poll BMONI per row (that
// would be one BMONI call per withdrawal on every list view); use
// GET .../withdrawals/{id} to refresh a specific one.
func (s *Server) handleListWithdrawals(w http.ResponseWriter, r *http.Request) {
	sme, err := s.getSMEOr404(w, r)
	if err != nil {
		return
	}
	withdrawals, err := s.Withdrawals.ListWithdrawalsBySME(r.Context(), sme.ID)
	if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, withdrawals)
}

// getSMEOr404 loads the SME identified by the {id} path value, writing a
// 404/500 response itself and returning a non-nil error if that failed —
// callers should return immediately when err != nil.
func (s *Server) getSMEOr404(w http.ResponseWriter, r *http.Request) (*store.SME, error) {
	sme, err := s.SMEs.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "sme not found")
		return nil, err
	} else if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return nil, err
	}
	return sme, nil
}