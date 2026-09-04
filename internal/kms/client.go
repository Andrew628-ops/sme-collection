// Package kms is a minimal client for the two AWS KMS operations this
// service needs — Encrypt and Decrypt — built directly on the JSON 1.1
// protocol KMS uses, signed with internal/awssig. See that package's doc
// comment for why this isn't aws-sdk-go-v2.
package kms

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/example/sme-collection/internal/awssig"
)

// Client talks to the KMS Encrypt/Decrypt API in a single AWS region.
type Client struct {
	region string
	creds  awssig.Credentials
	http   *http.Client
}

// New builds a KMS client. region is a standard AWS region code, e.g.
// "us-east-1" or "eu-west-1" — use the region your KMS key actually lives
// in, not necessarily where the rest of your infrastructure runs.
func New(region string, creds awssig.Credentials) *Client {
	return &Client{
		region: region,
		creds:  creds,
		http:   &http.Client{Timeout: 10 * time.Second},
	}
}

// kmsError is KMS's JSON error shape, e.g.
// {"__type":"NotFoundException","message":"..."}
type kmsError struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
}

func (e *kmsError) Error() string {
	return fmt.Sprintf("kms: %s: %s", e.Type, e.Message)
}

func (c *Client) call(ctx context.Context, target string, reqBody, respBody any) error {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("marshal kms request: %w", err)
	}

	endpoint := fmt.Sprintf("https://kms.%s.amazonaws.com/", c.region)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build kms request: %w", err)
	}

	if err := awssig.SignJSON(httpReq, payload, "kms", c.region, c.creds, target); err != nil {
		return fmt.Errorf("sign kms request: %w", err)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return fmt.Errorf("kms request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read kms response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		var kerr kmsError
		if jsonErr := json.Unmarshal(respBytes, &kerr); jsonErr == nil && kerr.Type != "" {
			return &kerr
		}
		return fmt.Errorf("kms: unexpected status %d: %s", resp.StatusCode, respBytes)
	}

	if respBody != nil {
		if err := json.Unmarshal(respBytes, respBody); err != nil {
			return fmt.Errorf("decode kms response: %w", err)
		}
	}
	return nil
}

// Encrypt encrypts plaintext under the given KMS key (a key id, alias, or
// ARN). KMS itself caps direct Encrypt/Decrypt payloads at 4KB, which is
// far more than a single secp256k1 private key (32 bytes) needs — this is
// the right KMS API for sealing small secrets like owner keys, as opposed
// to GenerateDataKey, which is for envelope-encrypting large payloads.
func (c *Client) Encrypt(ctx context.Context, keyID string, plaintext []byte) (ciphertext []byte, err error) {
	req := map[string]string{
		"KeyId":     keyID,
		"Plaintext": base64.StdEncoding.EncodeToString(plaintext),
	}
	var resp struct {
		CiphertextBlob string `json:"CiphertextBlob"`
	}
	if err := c.call(ctx, "TrentService.Encrypt", req, &resp); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(resp.CiphertextBlob)
}

// Decrypt reverses Encrypt. KMS identifies the key from the ciphertext
// blob itself, so keyID is not required here — but callers should still
// verify the returned KeyId matches what they expect (see keystore's use
// of this) to guard against a ciphertext being decryptable by a different
// key than intended, e.g. after a key rotation policy change.
func (c *Client) Decrypt(ctx context.Context, ciphertext []byte) (plaintext []byte, keyID string, err error) {
	req := map[string]string{
		"CiphertextBlob": base64.StdEncoding.EncodeToString(ciphertext),
	}
	var resp struct {
		Plaintext string `json:"Plaintext"`
		KeyId     string `json:"KeyId"`
	}
	if err := c.call(ctx, "TrentService.Decrypt", req, &resp); err != nil {
		return nil, "", err
	}
	pt, err := base64.StdEncoding.DecodeString(resp.Plaintext)
	if err != nil {
		return nil, "", fmt.Errorf("decode plaintext: %w", err)
	}
	return pt, resp.KeyId, nil
}
