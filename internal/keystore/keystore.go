// Package keystore provides envelope-encrypted storage for BMONI owner
// keys — the one piece of key material in this system that can move money
// if leaked (see internal/signer's doc comment).
//
// Sealer is a small interface so the encryption backend is swappable
// (KMS, Vault transit, GCP KMS, etc.) without touching the storage code.
package keystore

import "context"

// Sealer encrypts and decrypts small secrets (here: ~32-byte secp256k1
// private keys). Implementations should treat plaintext as sensitive for
// as short a time as possible — callers zero it after use where
// practical, but Go's garbage collector makes true zeroing best-effort,
// not a guarantee.
type Sealer interface {
	Seal(ctx context.Context, plaintext []byte) (ciphertext []byte, err error)
	Unseal(ctx context.Context, ciphertext []byte) (plaintext []byte, err error)
}
