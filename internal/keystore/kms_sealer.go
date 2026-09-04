package keystore

import (
	"context"
	"fmt"
	"strings"

	"github.com/example/sme-collection/internal/kms"
)

// KMSSealer implements Sealer using a single AWS KMS key directly via
// Encrypt/Decrypt (not GenerateDataKey — see internal/kms's doc comment on
// why direct encryption is the right call for secrets this small).
type KMSSealer struct {
	client *kms.Client
	keyID  string
}

// NewKMSSealer builds a Sealer backed by the given KMS key. keyID may be a
// key ID, key ARN, alias name, or alias ARN — whichever your IAM policy
// grants kms:Encrypt/kms:Decrypt on. Prefer a key ARN or alias ARN in
// production so there's no ambiguity about which account/region the key
// belongs to.
func NewKMSSealer(client *kms.Client, keyID string) *KMSSealer {
	return &KMSSealer{client: client, keyID: keyID}
}

func (s *KMSSealer) Seal(ctx context.Context, plaintext []byte) ([]byte, error) {
	ct, err := s.client.Encrypt(ctx, s.keyID, plaintext)
	if err != nil {
		return nil, fmt.Errorf("kms seal: %w", err)
	}
	return ct, nil
}

func (s *KMSSealer) Unseal(ctx context.Context, ciphertext []byte) ([]byte, error) {
	pt, returnedKeyID, err := s.client.Decrypt(ctx, ciphertext)
	if err != nil {
		return nil, fmt.Errorf("kms unseal: %w", err)
	}

	// Defense in depth: confirm the ciphertext was actually encrypted
	// under the key we expect, not some other key we also happen to have
	// decrypt access to. KMS returns the full key ARN in KeyId regardless
	// of what form was passed to Encrypt (alias, short id, etc.), so this
	// is a substring check rather than an exact match.
	if s.keyID != "" && !strings.Contains(returnedKeyID, lastPathSegment(s.keyID)) {
		return nil, fmt.Errorf("kms unseal: ciphertext was encrypted under %q, expected key related to %q", returnedKeyID, s.keyID)
	}

	return pt, nil
}

// lastPathSegment extracts the trailing id/alias-name segment from a KMS
// ARN or alias so it can be substring-matched against another ARN, e.g.
// "arn:aws:kms:us-east-1:123456789012:key/abcd-1234" -> "abcd-1234", or
// returns the input unchanged if it isn't ARN-shaped.
func lastPathSegment(s string) string {
	if i := strings.LastIndex(s, "/"); i != -1 {
		return s[i+1:]
	}
	return s
}
