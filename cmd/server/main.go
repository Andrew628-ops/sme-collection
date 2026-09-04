// Command server runs the SME Collection API: onboarding, invoice
// creation, and the BMONI webhook receiver.
package main

import (
	"log/slog"
	"net/http"
	"os"

	"github.com/example/sme-collection/internal/api"
	"github.com/example/sme-collection/internal/bmoni"
	"github.com/example/sme-collection/internal/config"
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

	// MemoryKeyStore is dev-only regardless of which SMEStore/InvoiceStore
	// backs the rest of the service — see its doc comment. Swap in a real
	// secrets manager before handling real funds.
	keyStore := api.NewMemoryKeyStore()

	var smeStore store.SMEStore
	var invoiceStore store.InvoiceStore
	if cfg.DatabaseURL != "" {
		pg, err := store.OpenPostgresStore(cfg.DatabaseURL)
		if err != nil {
			log.Error("failed to connect to postgres", "error", err)
			os.Exit(1)
		}
		defer pg.Close()
		smeStore, invoiceStore = pg, pg
		log.Info("using postgres store")
	} else {
		log.Warn("DATABASE_URL not set — using in-memory store (state resets on restart, dev only)")
		mem := store.NewMemoryStore()
		smeStore, invoiceStore = mem, mem
	}

	bmoniClient := bmoni.New(cfg.BmoniBaseURL, cfg.BmoniAPIKey)

	if cfg.WebhookSecret == "" {
		log.Warn("BMONI_WEBHOOK_SECRET not set — webhook signature verification will reject everything until it is")
	}
	webhookHandler := webhook.New(cfg.WebhookSecret, smeStore, invoiceStore, log)

	apiServer := &api.Server{
		BMONI:    bmoniClient,
		SMEs:     smeStore,
		Invoices: invoiceStore,
		Keys:     keyStore,
		Log:      log,
	}

	mux := http.NewServeMux()
	apiServer.Routes(mux)
	mux.Handle("POST /webhooks/bmoni", webhookHandler)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	addr := ":" + cfg.Port
	log.Info("starting server", "addr", addr, "bmoni_base_url", cfg.BmoniBaseURL)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Error("server exited", "error", err)
		os.Exit(1)
	}
}