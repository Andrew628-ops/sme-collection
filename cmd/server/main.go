// Command server runs the SME Collection API: onboarding, invoice
// creation, and the BMONI webhook receiver.
package main

import (
	"log/slog"
	"net/http"
	"os"

	"github.com/example/sme-collection/internal/api"
	"github.com/example/sme-collection/internal/awssig"
	"github.com/example/sme-collection/internal/bmoni"
	"github.com/example/sme-collection/internal/config"
	"github.com/example/sme-collection/internal/keystore"
	"github.com/example/sme-collection/internal/kms"
	"github.com/example/sme-collection/internal/store"
	"github.com/example/sme-collection/internal/webhook"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := config.Load()
	if err != nil {
		log.Error("config error", "error", err)
		os.Exit(1)
	}

	var smeStore store.SMEStore
	var invoiceStore store.InvoiceStore
	var withdrawalAccountStore store.WithdrawalAccountStore
	var withdrawalStore store.WithdrawalStore
	var pg *store.PostgresStore
	if cfg.DatabaseURL != "" {
		pg, err = store.OpenPostgresStore(cfg.DatabaseURL)
		if err != nil {
			log.Error("failed to connect to postgres", "error", err)
			os.Exit(1)
		}
		defer pg.Close()
		smeStore, invoiceStore = pg, pg
		withdrawalAccountStore, withdrawalStore = pg, pg
		log.Info("using postgres store")
	} else {
		log.Warn("DATABASE_URL not set — using in-memory store (state resets on restart, dev only)")
		mem := store.NewMemoryStore()
		smeStore, invoiceStore = mem, mem
		withdrawalAccountStore, withdrawalStore = mem, mem
	}

	// KeyStore: KMS-backed (encrypted at rest) when both a KMS key and a
	// Postgres connection are configured; otherwise the plaintext,
	// dev-only in-memory store, with a loud warning either way it's used.
	var keyStore api.KeyStore
	switch {
	case cfg.AWSKMSKeyID != "" && pg != nil:
		creds := awssig.Credentials{
			AccessKeyID:     cfg.AWSAccessKeyID,
			SecretAccessKey: cfg.AWSSecretAccessKey,
			SessionToken:    cfg.AWSSessionToken,
		}
		kmsClient := kms.New(cfg.AWSRegion, creds)
		sealer := keystore.NewKMSSealer(kmsClient, cfg.AWSKMSKeyID)
		keyStore = keystore.NewPostgresStore(pg.DB(), sealer)
		log.Info("using KMS-backed key store", "kms_key_id", cfg.AWSKMSKeyID, "region", cfg.AWSRegion)
	case cfg.AWSKMSKeyID != "" && pg == nil:
		log.Warn("AWS_KMS_KEY_ID is set but DATABASE_URL is not — the KMS key store needs Postgres for the owner_keys table; falling back to in-memory")
		keyStore = api.NewMemoryKeyStore()
	default:
		log.Warn("AWS_KMS_KEY_ID not set — owner keys are held in-memory, UNENCRYPTED, and lost on restart. Do not use this for real funds.")
		keyStore = api.NewMemoryKeyStore()
	}

	bmoniClient := bmoni.New(cfg.BmoniBaseURL, cfg.BmoniAPIKey)

	if cfg.WebhookSecret == "" {
		log.Warn("BMONI_WEBHOOK_SECRET not set — webhook signature verification will reject everything until it is")
	}
	webhookHandler := webhook.New(cfg.WebhookSecret, smeStore, invoiceStore, log)

	apiServer := &api.Server{
		BMONI:              bmoniClient,
		SMEs:               smeStore,
		Invoices:           invoiceStore,
		WithdrawalAccounts: withdrawalAccountStore,
		Withdrawals:        withdrawalStore,
		Keys:               keyStore,
		Log:                log,
	}

	mux := http.NewServeMux()
	apiServer.Routes(mux)
	mux.Handle("POST /webhooks/bmoni", webhookHandler)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	// Frontend: served from cfg.WebDir (default "web"). Go's ServeMux
	// resolves the most specific matching pattern regardless of
	// registration order, so this catch-all "/" never shadows the
	// /api/... and /webhooks/... patterns above.
	if _, err := os.Stat(cfg.WebDir); err != nil {
		log.Warn("web directory not found — frontend will not be served", "web_dir", cfg.WebDir, "error", err)
	} else {
		mux.Handle("/", http.FileServer(http.Dir(cfg.WebDir)))
		log.Info("serving frontend", "web_dir", cfg.WebDir)
	}

	addr := ":" + cfg.Port
	log.Info("starting server", "addr", addr, "bmoni_base_url", cfg.BmoniBaseURL)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Error("server exited", "error", err)
		os.Exit(1)
	}
}