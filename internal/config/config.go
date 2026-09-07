// Package config loads runtime configuration from environment variables.
package config

import (
	"fmt"
	"os"
)

// Config holds every setting the service needs at boot.
type Config struct {
	// Port the HTTP server listens on.
	Port string

	// BMONI API base URL, origin only — no trailing /v1.
	// e.g. https://embedded-dev.bmoni.com (sandbox) or https://embedded.bmoni.com (prod)
	BmoniBaseURL string

	// Partner API key, sent as x-api-key on every BMONI request.
	BmoniAPIKey string

	// BMONI partner ID, used when registering the webhook subscription.
	BmoniPartnerID string

	// Secret used to verify X-Webhook-Signature on inbound BMONI webhooks.
	// Populated once from the response of POST /v1/webhooks/config — store
	// it in a secrets manager in production, not a plain env var.
	WebhookSecret string

	// Public HTTPS URL BMONI should deliver webhooks to.
	WebhookCallbackURL string

	// Postgres connection string. Empty uses the in-memory store, which is
	// only suitable for local development.
	DatabaseURL string

	// AWS KMS key used to seal/unseal owner keys (see internal/keystore).
	// May be a key id, key ARN, alias name, or alias ARN. Leave empty to
	// fall back to the in-memory, dev-only key store — the service warns
	// loudly at startup when it does.
	AWSKMSKeyID string

	// AWS region the KMS key above lives in, e.g. "us-east-1".
	AWSRegion string

	// Standard AWS credentials. SessionToken is optional (set it when
	// using temporary credentials, e.g. an assumed IAM role). In
	// production, prefer sourcing these from your platform's normal
	// credential mechanism (an ECS/EKS task role, etc.) rather than static
	// env vars — but reading them from the environment here keeps this
	// service's config loading uniform and still works fine with
	// short-lived credentials injected by most such mechanisms.
	AWSAccessKeyID     string
	AWSSecretAccessKey string
	AWSSessionToken    string

	// WebDir is the directory the frontend (web/index.html, styles.css,
	// app.js) is served from. Relative to the working directory the
	// binary is run from — "web" is correct when running `go run
	// ./cmd/server` (or the built binary) from the project root; override
	// if you deploy the binary elsewhere without the web/ folder alongside it.
	WebDir string
}

// Load reads configuration from the environment and validates the fields
// that are required for the service to function at all. It does not
// validate BMONI-specific values (those fail loudly on first API call
// instead, with the actual BMONI error attached).
func Load() (*Config, error) {
	cfg := &Config{
		Port:               getEnv("PORT", "8080"),
		BmoniBaseURL:       getEnv("BMONI_BASE_URL", "https://embedded-dev.bmoni.com"),
		BmoniAPIKey:        os.Getenv("BMONI_API_KEY"),
		BmoniPartnerID:     os.Getenv("BMONI_PARTNER_ID"),
		WebhookSecret:      os.Getenv("BMONI_WEBHOOK_SECRET"),
		WebhookCallbackURL: os.Getenv("WEBHOOK_CALLBACK_URL"),
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		AWSKMSKeyID:        os.Getenv("AWS_KMS_KEY_ID"),
		AWSRegion:          getEnv("AWS_REGION", "us-east-1"),
		AWSAccessKeyID:     os.Getenv("AWS_ACCESS_KEY_ID"),
		AWSSecretAccessKey: os.Getenv("AWS_SECRET_ACCESS_KEY"),
		AWSSessionToken:    os.Getenv("AWS_SESSION_TOKEN"),
		WebDir:             getEnv("WEB_DIR", "web"),
	}

	if cfg.BmoniAPIKey == "" {
		return nil, fmt.Errorf("BMONI_API_KEY is required")
	}

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}