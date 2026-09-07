package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/example/sme-collection/internal/bmoni"
	"github.com/example/sme-collection/internal/store"
)

// handleSubmitNGNKYC drives the entire stage-3/4 sequence for the Nigeria
// rail in one call: PATCH /kyc → readiness → activate → start-nigeria.
//
// This is intentionally one endpoint rather than one per BMONI call —
// BMONI's KYC submit order is fixed and the frontend has no reason to
// drive it step by step for the NGN path, since (unlike USD) it needs no
// document upload in between. If you later add the USD/EDD path, that one
// genuinely needs separate endpoints for each document upload; see
// handleUploadIdentificationDocument below for the pattern.
func (s *Server) handleSubmitNGNKYC(w http.ResponseWriter, r *http.Request) {
	smeID := r.PathValue("id")
	sme, err := s.SMEs.Get(r.Context(), smeID)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "sme not found")
		return
	} else if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	var req struct {
		BVN         string `json:"bvn"`
		FirstName   string `json:"firstName"`
		LastName    string `json:"lastName"`
		PhoneNumber string `json:"phoneNumber"`
		DateOfBirth string `json:"dateOfBirth"`
		Gender      string `json:"gender"`
		StreetLine1 string `json:"streetLine1"`
		City        string `json:"city"`
		State       string `json:"state"`
		PostalCode  string `json:"postalCode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for field, val := range map[string]string{
		"bvn": req.BVN, "firstName": req.FirstName, "phoneNumber": req.PhoneNumber,
		"dateOfBirth": req.DateOfBirth, "streetLine1": req.StreetLine1,
		"city": req.City, "state": req.State, "postalCode": req.PostalCode,
	} {
		if val == "" {
			httpError(w, http.StatusBadRequest, field+" is required")
			return
		}
	}

	ctx := r.Context()

	err = s.BMONI.NGNOnboard(ctx, sme.BmoniUserID, bmoni.NGNKYCParams{
		BVN:              req.BVN,
		FirstName:        req.FirstName,
		LastName:         req.LastName,
		PhoneNumber:      req.PhoneNumber,
		DateOfBirth:      req.DateOfBirth,
		Gender:           req.Gender,
		StreetLine1:      req.StreetLine1,
		City:             req.City,
		State:            req.State,
		PostalCode:       req.PostalCode,
		NGNWalletAddress: sme.NGNWalletAddress,
		NGNWalletIndex:   0, // single-wallet-per-currency model — see internal/signer's doc comment on owner keys
	})

	var notReady *bmoni.NotReadyError
	switch {
	case err == nil:
		sme.OnboardingStatus = store.OnboardingStatusNGNActive
		if updateErr := s.SMEs.Update(ctx, sme); updateErr != nil {
			s.Log.Error("failed to persist onboarding status", "sme_id", sme.ID, "error", updateErr)
			httpError(w, http.StatusInternalServerError, "internal error")
			return
		}

		// The deposit account number isn't known until the rail is
		// active — fetch and persist it now so the invoice/matching flow
		// (internal/invoice) has somewhere to point customers at.
		account, acctErr := s.BMONI.GetNGNDepositAccount(ctx, sme.BmoniUserID)
		if acctErr != nil {
			// Rail activation itself succeeded — don't fail the request
			// over this, but log loudly: the SME can't collect payments
			// until this is fetched (retry it out of band, or expose a
			// "refresh deposit account" endpoint).
			s.Log.Error("ngn onboarding succeeded but fetching deposit account failed", "sme_id", sme.ID, "error", acctErr)
		} else {
			sme.NGNAccountNumber = account.AccountNumber
			sme.NGNBankName = account.BankName
			if updateErr := s.SMEs.Update(ctx, sme); updateErr != nil {
				s.Log.Error("failed to persist deposit account", "sme_id", sme.ID, "error", updateErr)
			}
		}

		writeJSON(w, http.StatusOK, sme)
		return

	case errors.As(err, &notReady):
		// PatchKYC succeeded but the profile is incomplete — record that
		// much progress and tell the frontend exactly what's missing
		// rather than a generic failure.
		sme.OnboardingStatus = store.OnboardingStatusKYCSubmitted
		_ = s.SMEs.Update(ctx, sme)
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":   "kyc profile incomplete",
			"missing": notReady.Missing,
		})
		return

	default:
		s.Log.Error("ngn kyc onboarding failed", "sme_id", sme.ID, "error", err)
		httpError(w, http.StatusBadGateway, "kyc submission failed")
		return
	}
}

// handleUploadIdentificationDocument proxies a multipart file upload from
// the frontend straight through to BMONI. Not part of the NGN flow (see
// this file's header comment) — wire this in once you add the USD/EDD
// path, alongside equivalent handlers for proof-of-address and biometric
// uploads following the same pattern.
func (s *Server) handleUploadIdentificationDocument(w http.ResponseWriter, r *http.Request) {
	smeID := r.PathValue("id")
	sme, err := s.SMEs.Get(r.Context(), smeID)
	if errors.Is(err, store.ErrNotFound) {
		httpError(w, http.StatusNotFound, "sme not found")
		return
	} else if err != nil {
		httpError(w, http.StatusInternalServerError, "internal error")
		return
	}

	// 10MiB cap on the parsed multipart form (image + form fields) — well
	// above a typical ID photo, low enough to bound memory use per request.
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		httpError(w, http.StatusBadRequest, "invalid multipart form")
		return
	}

	file, header, err := r.FormFile("front")
	if err != nil {
		httpError(w, http.StatusBadRequest, "missing 'front' file field")
		return
	}
	defer file.Close()

	doc := bmoni.IdentificationDocument{
		Type:               r.FormValue("type"),
		DocumentNumber:     r.FormValue("documentNumber"),
		IssuingCountryCode: r.FormValue("issuingCountryCode"),
		ExpirationDate:     r.FormValue("expirationDate"),
		IssueDate:          r.FormValue("issueDate"),
		Front: bmoni.UploadFile{
			FieldName: "front",
			Filename:  header.Filename,
			Content:   file,
		},
	}

	if err := s.BMONI.UploadIdentificationDocument(r.Context(), sme.BmoniUserID, doc); err != nil {
		s.Log.Error("identification document upload failed", "sme_id", sme.ID, "error", err)
		httpError(w, http.StatusBadGateway, "document upload failed")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
