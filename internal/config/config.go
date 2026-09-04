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
}

// Load reads configuration from the environment and validates the fields
// that are required for the service to function at all. It does not
// validate BMONI-specific values (those fail loudly on first API call
// instead, with the actual BMONI error attached).
func Load() (*Config, error) {
	cfg := &Config{
		Port:                getEnv("PORT", "8080"),
		BmoniBaseURL:        getEnv("BMONI_BASE_URL", "https://embedded-dev.bmoni.com"),
		BmoniAPIKey:         os.Getenv("BMONI_API_KEY"),
		BmoniPartnerID:      os.Getenv("BMONI_PARTNER_ID"),
		WebhookSecret:       os.Getenv("BMONI_WEBHOOK_SECRET"),
		WebhookCallbackURL:  os.Getenv("WEBHOOK_CALLBACK_URL"),
		DatabaseURL:         os.Getenv("DATABASE_URL"),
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