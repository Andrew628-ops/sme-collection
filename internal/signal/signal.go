// Package signer manages the secp256k1 owner key BMONI registers as a smart
// wallet's `userOwnerAddress`, and produces the two distinct signature types
// BMONI's API expects.
//
// BMONI's own docs confirm this key never has to live on a mobile device:
// the "Sign a proposal" reference page signs with plain ethers/viem/web3.py
// against a server-held key. This package is the Go equivalent.
//
// There are two, easily-confused signing modes:
//
//  1. Owner-proof challenge (wallet creation): sign the challenge TEXT with
//     the EIP-191 personal-message prefix. Use SignMessage.
//  2. Proposal signing (transfers, withdrawals, swaps): sign the raw 32-byte
//     `hashToSign` digest with NO prefix. Use SignDigest.
//
// Using the wrong one produces a structurally valid signature that silently
// recovers to the wrong address and is rejected by BMONI.
package signer

import (
	"crypto/ecdsa"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/crypto"
)

// OwnerKey wraps a single secp256k1 keypair — the BMONI smart wallet owner.
type OwnerKey struct {
	private *ecdsa.PrivateKey
}

// GenerateOwnerKey creates a brand-new owner key. Call this exactly once per
// SME, at wallet-creation time, and persist the result via Export.
func GenerateOwnerKey() (*OwnerKey, error) {
	pk, err := crypto.GenerateKey()
	if err != nil {
		return nil, fmt.Errorf("generate owner key: %w", err)
	}
	return &OwnerKey{private: pk}, nil
}

// LoadOwnerKey restores a key previously produced by Export. hexKey may
// optionally be "0x"-prefixed.
func LoadOwnerKey(hexKey string) (*OwnerKey, error) {
	pk, err := crypto.HexToECDSA(strings.TrimPrefix(hexKey, "0x"))
	if err != nil {
		return nil, fmt.Errorf("load owner key: %w", err)
	}
	return &OwnerKey{private: pk}, nil
}

// Export returns the private key as a hex string, WITHOUT a "0x" prefix.
//
// This is the value you must store in a secrets manager / KMS, keyed by the
// SME's bmoniUserId. Never log it, never put it in the database in plain
// text, and never return it from an HTTP handler.
func (k *OwnerKey) Export() string {
	return hex.EncodeToString(crypto.FromECDSA(k.private))
}

// Address returns the 0x-prefixed checksummed Ethereum address — this is the
// `userOwnerAddress` you send to BMONI at every stage.
func (k *OwnerKey) Address() string {
	return crypto.PubkeyToAddress(k.private.PublicKey).Hex()
}

// SignMessage signs arbitrary text with the EIP-191 personal-message prefix
// ("\x19Ethereum Signed Message:\n<len>" + message), matching what
// bmoni_embedded_sdk's signMessage does on-device.
//
// Use this ONLY for the owner-proof challenge returned by
// POST /smart-wallets/owner-proof-challenges. Do not use it for proposal
// signing — see SignDigest.
func (k *OwnerKey) SignMessage(message string) (string, error) {
	hash := accounts_TextHash([]byte(message))
	return k.signHashNormalized(hash)
}

// SignDigest signs a raw 32-byte digest with NO prefix — the method BMONI's
// docs call "signingKey.sign(hash)" in ethers, or `sign({hash, ...})` in
// viem, or `unsafe_sign_hash` in eth-account.
//
// hexDigest is the `hashToSign` field from
// GET /smart-wallets/proposals/{proposalId}/sign-payload, 0x-prefixed.
//
// This step moves money once submitted. Never sign a digest you did not
// fetch immediately beforehand — the deadline is short and BMONI rejects
// stale payloads.
func (k *OwnerKey) SignDigest(hexDigest string) (string, error) {
	digest, err := decodeHash(hexDigest)
	if err != nil {
		return "", fmt.Errorf("decode hashToSign: %w", err)
	}
	return k.signHashNormalized(digest)
}

// signHashNormalized signs a 32-byte hash with crypto.Sign (which returns a
// 65-byte [R || S || V] signature with V as 0/1) and normalizes V to the
// Ethereum convention of 27/28 that BMONI requires.
func (k *OwnerKey) signHashNormalized(hash []byte) (string, error) {
	sig, err := crypto.Sign(hash, k.private)
	if err != nil {
		return "", fmt.Errorf("sign: %w", err)
	}
	if len(sig) != 65 {
		return "", fmt.Errorf("unexpected signature length %d", len(sig))
	}
	// crypto.Sign returns v in {0,1}; BMONI expects {27,28}.
	sig[64] += 27
	return "0x" + hex.EncodeToString(sig), nil
}

func decodeHash(hexDigest string) ([]byte, error) {
	b, err := hex.DecodeString(strings.TrimPrefix(hexDigest, "0x"))
	if err != nil {
		return nil, err
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("expected 32 bytes, got %d", len(b))
	}
	return b, nil
}

// accounts_TextHash reproduces go-ethereum's accounts.TextHash without
// pulling in the accounts package, to keep this module's dependency surface
// small: keccak256("\x19Ethereum Signed Message:\n" + len(msg) + msg).
func accounts_TextHash(data []byte) []byte {
	msg := fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(data), data)
	return crypto.Keccak256([]byte(msg))
}