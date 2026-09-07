package bmoni

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// This file covers stage 3 of the lifecycle (verify identity). The submit
// order is fixed by BMONI and must not be reordered:
//
//  1. GetKYCOptions / GetOccupations       — populate form dropdowns
//  2. UploadIdentificationDocument         ┐
//  3. UploadProofOfAddressDocument         ├─ NOT required for NGN/CAD — see below
//  4. UploadBiometricDocument              ┘
//  5. PatchKYC                             — personal + address + employment + bvn
//  6. GetKYCReadiness                      — gate before activating
//  7. ActivateKYC                          — sumsubLevelName for USD/EUR, omitted for NGN/CAD
//
// For the Nigeria rail specifically (this product's primary target), steps
// 2-4 are not required: identity is verified via BVN inside PatchKYC/
// StartNigeria, not document upload. Document upload only becomes
// necessary if an SME later adds a USD wallet (Enhanced Due Diligence for
// Nigerian residents — see kyc-usd-requirements). The document-upload
// methods below exist for that path; NGNOnboard in onboarding.go skips
// straight from wallet creation to PatchKYC.

// KYCOptions holds the option lists BMONI returns for populating dropdowns
// (countries, genders, employment statuses, document types, etc.).
// BMONI's docs don't pin down the exact response shape, so this is kept as
// raw JSON — inspect a real sandbox response and add typed fields once you
// know the exact keys your frontend needs.
type KYCOptions json.RawMessage

// GetKYCOptions fetches the option lists for the KYC form.
func (c *Client) GetKYCOptions(ctx context.Context, userID string) (KYCOptions, error) {
	path := fmt.Sprintf("/v1/users/%s/kyc/options", userID)
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	return KYCOptions(raw), nil
}

// GetOccupations searches the occupation autocomplete list — needed for
// employment.occupationCode on the USD/EDD path, not for NGN-only signup.
func (c *Client) GetOccupations(ctx context.Context, userID, search string) (json.RawMessage, error) {
	path := fmt.Sprintf("/v1/users/%s/kyc/occupations?search=%s", userID, url.QueryEscape(search))
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// IdentificationDocument describes the fields BMONI expects alongside the
// uploaded ID image.
type IdentificationDocument struct {
	// Type must be one of: passport, drivers_license, national_id, government_id
	Type               string
	DocumentNumber     string
	IssuingCountryCode string // ISO 3166-1 alpha-3, e.g. "NGA"
	ExpirationDate     string // optional, YYYY-MM-DD
	IssueDate          string // optional, YYYY-MM-DD

	// Front is required. Additional is optional (e.g. the back of a
	// driver's license) — pass a nil Content to omit it.
	Front      UploadFile
	Additional *UploadFile
}

// UploadIdentificationDocument submits a government ID document. Only
// needed for the USD/EDD path — see this file's header comment.
func (c *Client) UploadIdentificationDocument(ctx context.Context, userID string, doc IdentificationDocument) error {
	path := fmt.Sprintf("/v1/users/%s/kyc/documents/identification", userID)
	fields := map[string]string{
		"type":           doc.Type,
		"documentNumber": doc.DocumentNumber,
		"issuingCountry": doc.IssuingCountryCode,
	}
	if doc.ExpirationDate != "" {
		fields["expirationDate"] = doc.ExpirationDate
	}
	if doc.IssueDate != "" {
		fields["issueDate"] = doc.IssueDate
	}

	files := []UploadFile{doc.Front}
	if doc.Additional != nil {
		files = append(files, *doc.Additional)
	}

	return c.doMultipart(ctx, path, fields, files, nil)
}

// UploadProofOfAddressDocument submits a proof-of-address document (e.g. a
// utility bill). Only needed for the USD/EDD Global KYC path.
func (c *Client) UploadProofOfAddressDocument(ctx context.Context, userID, docType string, file UploadFile) error {
	path := fmt.Sprintf("/v1/users/%s/kyc/documents/proof-of-address", userID)
	fields := map[string]string{"type": docType}
	return c.doMultipart(ctx, path, fields, []UploadFile{file}, nil)
}

// UploadBiometricDocument submits a selfie for liveness verification.
// Required on the Global KYC path (USD/EUR/MXN); not needed for NGN/CAD.
func (c *Client) UploadBiometricDocument(ctx context.Context, userID string, file UploadFile) error {
	path := fmt.Sprintf("/v1/users/%s/kyc/documents/biometric", userID)
	return c.doMultipart(ctx, path, nil, []UploadFile{file}, nil)
}

// KYCProfile is the JSON body for PATCH /kyc. Fields are pointers so a
// partial update only sends what's actually being set — BMONI's docs
// describe this as a progressive, partial-update endpoint, called
// possibly more than once as a form wizard collects more fields.
//
// Field names follow the currency-specific requirement docs
// (kyc-nga-requirements.md, kyc-usd-requirements.md); include only what
// your onboarding flow actually collects.
type KYCProfile struct {
	FirstName   *string `json:"firstName,omitempty"`
	LastName    *string `json:"lastName,omitempty"`
	MiddleName  *string `json:"middleName,omitempty"`
	PhoneNumber *string `json:"phoneNumber,omitempty"`
	DateOfBirth *string `json:"dateOfBirth,omitempty"` // YYYY-MM-DD
	Gender      *string `json:"gender,omitempty"`

	Address *KYCAddress `json:"address,omitempty"`

	// IdentificationNumbers carries non-uploaded ID numbers, e.g. BVN for
	// Nigeria: {"type": "bvn", "value": "..."}
	IdentificationNumbers []KYCIdentificationNumber `json:"identificationNumbers,omitempty"`

	Employment *KYCEmployment `json:"employment,omitempty"`

	SourceOfFunds          *string `json:"sourceOfFunds,omitempty"`
	EstimatedMonthlyVolume *string `json:"estimatedMonthlyVolume,omitempty"`
	AccountPurpose         *string `json:"accountPurpose,omitempty"`
	ActingAsIntermediary   *bool   `json:"actingAsIntermediary,omitempty"`
}

type KYCAddress struct {
	StreetLine1 string `json:"streetLine1"`
	City        string `json:"city"`
	State       string `json:"state"`
	PostalCode  string `json:"postalCode"`
	CountryCode string `json:"countryCode"` // ISO 3166-1 alpha-3
}

type KYCIdentificationNumber struct {
	Type               string `json:"type"` // "bvn", "ssn", "nino", etc.
	Value              string `json:"value"`
	IssuingCountryCode string `json:"issuingCountryCode,omitempty"`
}

type KYCEmployment struct {
	EmploymentStatus string `json:"employmentStatus"`
	OccupationCode   string `json:"occupationCode,omitempty"`
	EmployerName     string `json:"employerName,omitempty"`
}

// PatchKYC submits (part of) the KYC profile. Call it as many times as
// your form wizard needs — BMONI merges partial updates.
func (c *Client) PatchKYC(ctx context.Context, userID string, profile KYCProfile) error {
	path := fmt.Sprintf("/v1/users/%s/kyc", userID)
	return c.do(ctx, http.MethodPatch, path, profile, nil)
}

// KYCReadiness is the gate to check before calling ActivateKYC.
type KYCReadiness struct {
	Ready   bool     `json:"ready"`
	Missing []string `json:"missing"`
}

// GetKYCReadiness reports whether enough of the KYC profile has been
// submitted to proceed to activation, and if not, what's still missing.
func (c *Client) GetKYCReadiness(ctx context.Context, userID string) (*KYCReadiness, error) {
	path := fmt.Sprintf("/v1/users/%s/kyc/readiness", userID)
	var out struct {
		Success bool         `json:"success"`
		Data    KYCReadiness `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// ActivateKYC starts identity verification. sumsubLevelName is required
// for USD/EUR (e.g. "id-and-liveness") and MUST be omitted (pass "") for
// NGN/CAD — sending it for those rails is a documented gotcha, not just an
// unnecessary field.
func (c *Client) ActivateKYC(ctx context.Context, userID, sumsubLevelName string) error {
	path := fmt.Sprintf("/v1/users/%s/kyc/activate", userID)
	if sumsubLevelName == "" {
		return c.do(ctx, http.MethodPost, path, nil, nil)
	}
	body := map[string]string{"sumsubLevelName": sumsubLevelName}
	return c.do(ctx, http.MethodPost, path, body, nil)
}