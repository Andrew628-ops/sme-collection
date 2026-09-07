package signer

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
)

func TestSignDigestRecoversToOwnerAddress(t *testing.T) {
	key, err := GenerateOwnerKey()
	if err != nil {
		t.Fatalf("generate owner key: %v", err)
	}

	digest := sha256.Sum256([]byte("a 32-byte-ish test digest, hashed for length"))
	hexDigest := "0x" + hex.EncodeToString(digest[:])

	sigHex, err := key.SignDigest(hexDigest)
	if err != nil {
		t.Fatalf("sign digest: %v", err)
	}

	sig, err := hex.DecodeString(sigHex[2:])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	if len(sig) != 65 {
		t.Fatalf("expected 65-byte signature, got %d", len(sig))
	}
	if sig[64] != 27 && sig[64] != 28 {
		t.Fatalf("expected V normalized to 27/28, got %d", sig[64])
	}

	// crypto.Ecrecover / SigToPub expect V as 0/1, not 27/28 — undo the
	// normalization SignDigest applies, matching what an on-chain
	// verifier (or BMONI itself) does when checking the signature.
	recoverSig := append([]byte{}, sig...)
	recoverSig[64] -= 27

	pubKey, err := crypto.SigToPub(digest[:], recoverSig)
	if err != nil {
		t.Fatalf("recover public key: %v", err)
	}
	recoveredAddr := crypto.PubkeyToAddress(*pubKey).Hex()

	if recoveredAddr != key.Address() {
		t.Fatalf("signature recovers to %s, want %s", recoveredAddr, key.Address())
	}
}

func TestSignMessageRecoversToOwnerAddress(t *testing.T) {
	key, err := GenerateOwnerKey()
	if err != nil {
		t.Fatalf("generate owner key: %v", err)
	}

	message := "bmoni-owner-proof-challenge:test-challenge-id"
	sigHex, err := key.SignMessage(message)
	if err != nil {
		t.Fatalf("sign message: %v", err)
	}

	sig, err := hex.DecodeString(sigHex[2:])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	recoverSig := append([]byte{}, sig...)
	recoverSig[64] -= 27

	// Reproduce the EIP-191 hash independently (rather than reusing
	// accounts_TextHash) so this test would actually catch a bug in that
	// helper, not just confirm it agrees with itself.
	prefixed := []byte("\x19Ethereum Signed Message:\n" + itoa(len(message)) + message)
	hash := crypto.Keccak256(prefixed)

	pubKey, err := crypto.SigToPub(hash, recoverSig)
	if err != nil {
		t.Fatalf("recover public key: %v", err)
	}
	recoveredAddr := crypto.PubkeyToAddress(*pubKey).Hex()

	if recoveredAddr != key.Address() {
		t.Fatalf("signature recovers to %s, want %s", recoveredAddr, key.Address())
	}
}

func TestExportLoadRoundTrip(t *testing.T) {
	key, err := GenerateOwnerKey()
	if err != nil {
		t.Fatalf("generate owner key: %v", err)
	}
	loaded, err := LoadOwnerKey(key.Export())
	if err != nil {
		t.Fatalf("load exported key: %v", err)
	}
	if loaded.Address() != key.Address() {
		t.Fatalf("round-tripped key has address %s, want %s", loaded.Address(), key.Address())
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}