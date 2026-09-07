// Package bmoni is a thin, typed client over the BMONI Embedded REST API
// (https://bkey.mintlify.app/api-reference/introduction).
//
// It only wraps the calls the SME-collection flow needs: create user,
// provision a smart wallet, run enough of the KYC wizard to activate the
// Nigeria rail, read/register the NGN virtual account, read balances, create
// and sign withdrawal proposals, and configure webhooks. Other rails (USD,
// EUR, MXN) follow the same shapes — add them the same way if you need them.
package bmoni

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"time"
)

// Client talks to a single BMONI environment (sandbox or production).
type Client struct {
	// baseURL is origin-only — no trailing /v1. Every path below already
	// starts with /v1/... themselves, per BMONI's documented gotcha.
	baseURL string
	apiKey  string
	http    *http.Client
}

// New builds a Client. baseURL example: https://embedded-dev.bmoni.com
func New(baseURL, apiKey string) *Client {
	return &Client{
		baseURL: baseURL,
		apiKey:  apiKey,
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

// APIError is returned for any non-2xx BMONI response. Body is the raw
// response so callers can inspect BMONI's error payload without this
// package needing to model every error shape.
type APIError struct {
	StatusCode int
	Body       []byte
}

func (e *APIError) Error() string {
	return fmt.Sprintf("bmoni: unexpected status %d: %s", e.StatusCode, e.Body)
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
		reader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("x-api-key", c.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	return c.doRequest(req, out)
}

// UploadFile is a single file to attach to a multipart KYC document upload.
// Filename is only used to populate the multipart part's filename — BMONI
// determines the actual document type from the accompanying form Fields
// (e.g. "type": "passport"), not from the filename or extension.
type UploadFile struct {
	FieldName string // multipart field name BMONI expects for the file itself, e.g. "front"
	Filename  string
	Content   io.Reader
}

// doMultipart POSTs a multipart/form-data request — used only by the KYC
// document-upload endpoints. fields are plain form values (document type,
// document number, issuing country, etc.); files are one or more file
// parts (BMONI's identification upload accepts "front" and, optionally,
// "additional").
func (c *Client) doMultipart(ctx context.Context, path string, fields map[string]string, files []UploadFile, out any) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	for key, val := range fields {
		if err := mw.WriteField(key, val); err != nil {
			return fmt.Errorf("write field %s: %w", key, err)
		}
	}
	for _, f := range files {
		part, err := mw.CreateFormFile(f.FieldName, f.Filename)
		if err != nil {
			return fmt.Errorf("create form file %s: %w", f.FieldName, err)
		}
		if _, err := io.Copy(part, f.Content); err != nil {
			return fmt.Errorf("copy file content for %s: %w", f.FieldName, err)
		}
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("close multipart writer: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, &buf)
	if err != nil {
		return fmt.Errorf("build multipart request: %w", err)
	}
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	return c.doRequest(req, out)
}

// doRequest executes an already-built request and decodes a JSON response,
// shared by the JSON (do) and multipart (doMultipart) paths.
func (c *Client) doRequest(req *http.Request, out any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("bmoni request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{StatusCode: resp.StatusCode, Body: respBody}
	}

	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decode response: %w (body: %s)", err, respBody)
		}
	}
	return nil
}

// ---- Stage 1: create user ----

type CreateUserResponse struct {
	Success bool `json:"success"`
	Data    struct {
		BmoniUserID string `json:"bmoniUserId"`
	} `json:"data"`
}

// CreateUser registers a new BMONI user (in this product: one per onboarding
// SME) and returns the id that scopes every later call. Persist it —
// re-creating the user on a retry forks the wallet history.
func (c *Client) CreateUser(ctx context.Context) (string, error) {
	var out CreateUserResponse
	if err := c.do(ctx, http.MethodPost, "/v1/users", nil, &out); err != nil {
		return "", err
	}
	return out.Data.BmoniUserID, nil
}

// ---- Stage 2: provision the smart wallet ----

type OwnerProofChallenge struct {
	ChallengeID string `json:"challengeId"`
	Message     string `json:"message"`
}

type ownerProofChallengeResponse struct {
	Success bool                `json:"success"`
	Data    OwnerProofChallenge `json:"data"`
}

// RequestOwnerProofChallenge asks BMONI for the EIP-191 message the owner
// key must sign to prove it controls userOwnerAddress. currency is the
// stablecoin code (e.g. "CNGN"), not the fiat one.
func (c *Client) RequestOwnerProofChallenge(ctx context.Context, userID, currency, ownerAddress string) (*OwnerProofChallenge, error) {
	path := fmt.Sprintf("/v1/users/%s/smart-wallets/owner-proof-challenges", userID)
	body := map[string]string{
		"currency":         currency,
		"userOwnerAddress": ownerAddress,
	}
	var out ownerProofChallengeResponse
	if err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

type SmartWallet struct {
	ID       string `json:"id"`
	Address  string `json:"address"`
	Chain    string `json:"chain"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
}

type createManagedWalletResponse struct {
	Success bool        `json:"success"`
	Data    SmartWallet `json:"data"`
}

// CreateManagedWallet deploys the smart wallet server-side once the owner
// key has signed the challenge from RequestOwnerProofChallenge.
func (c *Client) CreateManagedWallet(ctx context.Context, userID, currency, ownerAddress, challengeID, signature string) (*SmartWallet, error) {
	path := fmt.Sprintf("/v1/users/%s/smart-wallets/create-managed", userID)
	body := map[string]string{
		"currency":              currency,
		"userOwnerAddress":      ownerAddress,
		"ownerProofChallengeId": challengeID,
		"ownerProofSignature":   signature,
	}
	var out createManagedWalletResponse
	if err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// ---- Stage 3/4: KYC + Nigeria rail activation ----
// The full KYC wizard (document uploads, PATCH /kyc, readiness) is
// multipart-heavy and best kept in its own file once you wire real document
// capture in the frontend. StartNigeria below assumes KYC has already been
// activated via POST /kyc/activate.

type OnboardingStatus struct {
	Currencies map[string]string `json:"currencies"` // e.g. {"NGN": "active"}
}

// GetOnboardingStatus checks which currencies are active for a user, so you
// can skip onboarding steps already completed.
func (c *Client) GetOnboardingStatus(ctx context.Context, userID string) (*OnboardingStatus, error) {
	path := fmt.Sprintf("/v1/users/%s/onboarding/status", userID)
	var out struct {
		Success bool             `json:"success"`
		Data    OnboardingStatus `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// StartNigeria activates the NGN rail: issues the smart wallet's virtual
// account and requires the user's BVN. Must follow POST /kyc/activate.
func (c *Client) StartNigeria(ctx context.Context, userID, bvn, ngnWalletAddress string, ngnWalletIndex int) error {
	path := fmt.Sprintf("/v1/users/%s/onboarding/start-nigeria", userID)
	body := map[string]any{
		"bvn":              bvn,
		"ngnWalletAddress": ngnWalletAddress,
		"ngnWalletIndex":   ngnWalletIndex,
	}
	return c.do(ctx, http.MethodPost, path, body, nil)
}

// ---- Stage 5: fund the wallet (collection) ----

// PointDepositsAtWallet routes the NGN virtual account's deposits to the
// given smart wallet — this is what turns the VBA into a live collection
// account.
func (c *Client) PointDepositsAtWallet(ctx context.Context, userID, smartWalletID string) error {
	path := fmt.Sprintf("/v1/users/%s/smart-wallets/%s/onramp/vba/nigeria", userID, smartWalletID)
	return c.do(ctx, http.MethodPost, path, nil, nil)
}

type NGNDepositAccount struct {
	AccountNumber string `json:"accountNumber"`
	BankName      string `json:"bankName"`
	AccountName   string `json:"accountName"`
}

// GetNGNDepositAccount returns the account number the SME's customers
// actually transfer to.
func (c *Client) GetNGNDepositAccount(ctx context.Context, userID string) (*NGNDepositAccount, error) {
	path := fmt.Sprintf("/v1/users/%s/bank-accounts/deposit-accounts/NGN", userID)
	var out struct {
		Success bool              `json:"success"`
		Data    NGNDepositAccount `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

type Balance struct {
	Currency string `json:"currency"`
	Amount   string `json:"amount"`
}

// GetBalances lists every wallet balance for the user.
func (c *Client) GetBalances(ctx context.Context, userID string) ([]Balance, error) {
	path := fmt.Sprintf("/v1/users/%s/smart-wallets/account/balances", userID)
	var out struct {
		Success bool      `json:"success"`
		Data    []Balance `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// ---- Stage 6: move money (withdraw collected funds) ----

// VerifyNigerianAccount resolves an account number + bank code to the
// registered account holder name. A 404 (surfaced as *APIError) means no
// match — let the SME correct the number rather than retrying blindly.
func (c *Client) VerifyNigerianAccount(ctx context.Context, userID, accountNumber, bankCode string) (accountHolderName string, err error) {
	path := fmt.Sprintf("/v1/users/%s/bank-accounts/verify-nigerian-account", userID)
	body := map[string]string{"accountNumber": accountNumber, "bankCode": bankCode}
	var out struct {
		Success bool `json:"success"`
		Data    struct {
			AccountHolderName string `json:"accountHolderName"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return "", err
	}
	return out.Data.AccountHolderName, nil
}

// RegisterWithdrawalAccount registers (or fetches the existing record for)
// a Nigerian bank account as a withdrawal destination.
func (c *Client) RegisterWithdrawalAccount(ctx context.Context, userID, accountNumber, bankCode, bankName, accountHolderName string) (bankAccountID string, err error) {
	path := fmt.Sprintf("/v1/users/%s/bank-accounts/withdrawal-accounts/nigeria", userID)
	body := map[string]string{
		"accountNumber":     accountNumber,
		"bankCode":          bankCode,
		"bankName":          bankName,
		"accountHolderName": accountHolderName,
	}
	var out struct {
		Success bool `json:"success"`
		Data    struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return "", err
	}
	return out.Data.ID, nil
}

// Proposal mirrors the shape returned by every proposal-creating endpoint
// (offramp, transfer, swap). status starts at PENDING_APPROVALS or
// PENDING_SIGNATURES and moves to COMPLETED once every required signature
// is submitted and on-chain execution settles.
type Proposal struct {
	ProposalID string `json:"proposalId"`
	Status     string `json:"status"`
}

// CreateNigeriaOfframp starts a withdrawal from the smart wallet to a
// registered Nigerian bank account. fromAmount is a decimal string, e.g.
// "100.00". Returns a proposal that still needs signing — see
// GetSignPayload / SubmitSignature.
func (c *Client) CreateNigeriaOfframp(ctx context.Context, userID, smartWalletID, bankAccountID, fromAmount string) (*Proposal, error) {
	path := fmt.Sprintf("/v1/users/%s/smart-wallets/%s/offramp/nigeria", userID, smartWalletID)
	body := map[string]string{"bankAccountId": bankAccountID, "fromAmount": fromAmount}
	var out struct {
		Success bool     `json:"success"`
		Data    Proposal `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// SignPayload is what the owner key must sign — see internal/signer.
// Exactly one of UserOpHash / SafeTxHash is set; either way, sign
// HashToSign with SignDigest (no EIP-191 prefix).
type SignPayload struct {
	HashToSign string `json:"hashToSign"`
	Deadline   string `json:"deadline"`
	UserOpHash string `json:"userOpHash"`
	SafeTxHash string `json:"safeTxHash"`
}

// GetSignPayload fetches the digest to sign for a pending proposal. Fetch
// this immediately before signing — deadlines are short and payloads must
// not be cached across a session.
func (c *Client) GetSignPayload(ctx context.Context, userID, proposalID string) (*SignPayload, error) {
	path := fmt.Sprintf("/v1/users/%s/smart-wallets/proposals/%s/sign-payload", userID, proposalID)
	var out struct {
		Success bool        `json:"success"`
		Data    SignPayload `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// SubmitSignature submits the owner key's signature over a proposal's
// hashToSign. Poll GetProposal for the terminal status afterwards.
func (c *Client) SubmitSignature(ctx context.Context, userID, proposalID, signature string) (*Proposal, error) {
	path := fmt.Sprintf("/v1/users/%s/smart-wallets/proposals/%s/sign", userID, proposalID)
	body := map[string]string{"signature": signature}
	var out struct {
		Success bool     `json:"success"`
		Data    Proposal `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// GetProposal polls a proposal's current status.
func (c *Client) GetProposal(ctx context.Context, userID, proposalID string) (*Proposal, error) {
	path := fmt.Sprintf("/v1/users/%s/smart-wallets/proposals/%s", userID, proposalID)
	var out struct {
		Success bool     `json:"success"`
		Data    Proposal `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// ---- Webhooks ----

// ConfigureWebhook registers (or, on 409, tells you to PATCH) the
// partner-scoped subscription that receives employee.* events. Store the
// returned secretKey in a secrets manager immediately — it signs every
// delivery and is shown to you exactly once.
func (c *Client) ConfigureWebhook(ctx context.Context, callbackURL, partnerID string, events []string) (secretKey string, err error) {
	body := map[string]any{
		"callbackUrl": callbackURL,
		"events":      events,
		"partnerId":   partnerID,
		"active":      true,
	}
	var out struct {
		SecretKey string `json:"secretKey"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/webhooks/config", body, &out); err != nil {
		return "", err
	}
	return out.SecretKey, nil
}