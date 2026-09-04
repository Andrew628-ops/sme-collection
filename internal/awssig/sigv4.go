// Package awssig implements just enough of AWS Signature Version 4 to sign
// a JSON POST request — the AWS KMS Encrypt/Decrypt API and little else.
//
// This exists instead of pulling in aws-sdk-go-v2 to keep this module's
// dependency graph small and auditable: the full SDK drags in many
// submodules and, transitively, several golang.org/x/* packages, which in
// network environments that only allow direct github.com fetches (no
// module proxy, no golang.org vanity-import resolution) fail to resolve —
// the same class of problem this project hit with a newer go-ethereum.
// SigV4 itself is a stable, fully-documented algorithm; implementing the
// slice of it needed here is less risk than fighting dependency resolution.
//
// Reference: https://docs.aws.amazon.com/general/latest/gr/sigv4-signing-process.html
package awssig

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Credentials are the AWS credentials used to sign a request. SessionToken
// is optional — set it when using temporary credentials (e.g. an IAM role
// assumed via STS, or an ECS/EKS task role), and leave it empty for a
// long-lived IAM user access key.
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// SignJSON signs an HTTP request carrying a JSON body for the given AWS
// service and region, and sets the resulting Authorization, X-Amz-Date,
// (and X-Amz-Security-Token, if applicable) headers on req directly.
//
// req must already have its body set as a fixed byte slice available via
// bodyBytes (SigV4 signs a hash of the exact bytes sent, so callers must
// know the body up front rather than streaming it).
func SignJSON(req *http.Request, bodyBytes []byte, service, region string, creds Credentials, target string) error {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", target)
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}
	req.Header.Set("Host", req.URL.Host)

	// ---- Canonical request ----
	// Only the headers actually required to be signed are included here
	// (host, the two/three x-amz-* headers, content-type) — KMS does not
	// require signing every header, and keeping this list narrow keeps the
	// canonical request deterministic and easy to verify by hand.
	// SigV4 requires signed headers listed in strict alphabetical order —
	// this list is written pre-sorted (content-type, host, x-amz-date,
	// x-amz-security-token, x-amz-target) rather than sorted at runtime,
	// since the header set here never varies except for the optional
	// session-token line.
	signedHeaderNames := []string{"content-type", "host", "x-amz-date"}
	if creds.SessionToken != "" {
		signedHeaderNames = append(signedHeaderNames, "x-amz-security-token")
	}
	signedHeaderNames = append(signedHeaderNames, "x-amz-target")

	var canonicalHeaders strings.Builder
	for _, h := range signedHeaderNames {
		fmt.Fprintf(&canonicalHeaders, "%s:%s\n", h, strings.TrimSpace(req.Header.Get(canonicalName(h))))
	}
	signedHeaders := strings.Join(signedHeaderNames, ";")

	payloadHash := sha256Hex(bodyBytes)

	canonicalRequest := strings.Join([]string{
		req.Method,
		"/", // KMS's API is always POST to the root path
		"",  // no query string
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	// ---- String to sign ----
	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	// ---- Signing key derivation ----
	signingKey := deriveSigningKey(creds.SecretAccessKey, dateStamp, region, service)
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	authHeader := fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		creds.AccessKeyID, credentialScope, signedHeaders, signature,
	)
	req.Header.Set("Authorization", authHeader)

	return nil
}

func deriveSigningKey(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// canonicalName restores the canonical HTTP header casing net/http expects
// for Header.Get (it's case-insensitive internally, but Set/Get normalize
// to this form) from the lowercase names used in the signed-headers list.
func canonicalName(lower string) string {
	return http.CanonicalHeaderKey(lower)
}
