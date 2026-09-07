package bmoni

import (
	"context"
	"fmt"
)

// NGNKYCParams are the fields the Nigeria KYC path needs — see
// kyc-nga-requirements.md. No document upload is required for this rail;
// identity is verified through the BVN.
type NGNKYCParams struct {
	BVN         string // 11 digits. Sandbox test value: "22222222222"
	FirstName   string
	LastName    string
	PhoneNumber string
	DateOfBirth string // YYYY-MM-DD
	Gender      string // optional

	StreetLine1 string
	City        string
	State       string // must be a valid Nigerian state name
	PostalCode  string // 6 digits

	NGNWalletAddress string // the smart wallet's on-chain address (stage 2 output)
	NGNWalletIndex   int
}

// NGNOnboard runs the fixed-order sequence for the Nigeria rail: submit
// the KYC profile, wait for readiness, activate (no sumsubLevelName for
// NGN), then start the Nigeria rail itself. It assumes stage 2 (smart
// wallet creation) is already done — pass its output in params.
//
// This makes one or more calls that can each independently fail partway;
// callers should persist sme.OnboardingStatus after each stage (see
// internal/api's KYC handlers) so a retry can resume rather than restart.
func (c *Client) NGNOnboard(ctx context.Context, userID string, p NGNKYCParams) error {
	profile := KYCProfile{
		FirstName:   strPtr(p.FirstName),
		LastName:    strPtr(p.LastName),
		PhoneNumber: strPtr(p.PhoneNumber),
		DateOfBirth: strPtr(p.DateOfBirth),
		Address: &KYCAddress{
			StreetLine1: p.StreetLine1,
			City:        p.City,
			State:       p.State,
			PostalCode:  p.PostalCode,
			CountryCode: "NGA",
		},
		IdentificationNumbers: []KYCIdentificationNumber{
			{Type: "bvn", Value: p.BVN},
		},
	}
	if p.Gender != "" {
		profile.Gender = strPtr(p.Gender)
	}

	if err := c.PatchKYC(ctx, userID, profile); err != nil {
		return fmt.Errorf("patch kyc: %w", err)
	}

	readiness, err := c.GetKYCReadiness(ctx, userID)
	if err != nil {
		return fmt.Errorf("check kyc readiness: %w", err)
	}
	if !readiness.Ready {
		return &NotReadyError{Missing: readiness.Missing}
	}

	// NGN omits sumsubLevelName — passing one here is a documented gotcha,
	// not a harmless extra field.
	if err := c.ActivateKYC(ctx, userID, ""); err != nil {
		return fmt.Errorf("activate kyc: %w", err)
	}

	if err := c.StartNigeria(ctx, userID, p.BVN, p.NGNWalletAddress, p.NGNWalletIndex); err != nil {
		return fmt.Errorf("start nigeria onboarding: %w", err)
	}

	return nil
}

// NotReadyError means the KYC profile is incomplete — surface Missing to
// the frontend so it can prompt for exactly what's absent, rather than
// re-showing the whole form.
type NotReadyError struct {
	Missing []string
}

func (e *NotReadyError) Error() string {
	return fmt.Sprintf("kyc profile incomplete, missing: %v", e.Missing)
}

func strPtr(s string) *string { return &s }