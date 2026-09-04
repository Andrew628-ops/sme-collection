-- Schema for the SME Collection service.
--
-- Run this against a fresh database before starting the server with
-- DATABASE_URL set. There is no migration framework wired up yet — for
-- anything beyond local/staging use, put this behind golang-migrate,
-- goose, or atlas rather than hand-running it.

CREATE TABLE IF NOT EXISTS smes (
    id                 TEXT PRIMARY KEY,
    business_name      TEXT NOT NULL,
    email              TEXT NOT NULL UNIQUE,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),

    bmoni_user_id       TEXT NOT NULL UNIQUE,
    owner_address        TEXT NOT NULL,
    smart_wallet_id       TEXT NOT NULL DEFAULT '',
    ngn_wallet_address     TEXT NOT NULL DEFAULT '',
    onboarding_status     TEXT NOT NULL DEFAULT 'pending_kyc',

    ngn_account_number    TEXT NOT NULL DEFAULT '',
    ngn_bank_name          TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS invoices (
    id                   TEXT PRIMARY KEY,
    sme_id                TEXT NOT NULL REFERENCES smes(id),
    reference             TEXT NOT NULL,
    customer_name          TEXT NOT NULL DEFAULT '',
    customer_email          TEXT NOT NULL DEFAULT '',
    -- Stored as NUMERIC, never FLOAT — this is money. The Go layer still
    -- treats amounts as decimal strings end-to-end (see store.Invoice) so
    -- no float ever enters the process; NUMERIC here is belt-and-suspenders
    -- against a future caller that isn't as careful.
    amount_ngn              NUMERIC(18, 2) NOT NULL,
    description             TEXT NOT NULL DEFAULT '',
    status                  TEXT NOT NULL DEFAULT 'open',
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    matched_at              TIMESTAMPTZ,
    matched_deposit_ref     TEXT NOT NULL DEFAULT '',

    -- One SME cannot have two invoices sharing a reference code — the
    -- matcher's reference-based lookup (internal/invoice/matcher.go)
    -- depends on this being unique per SME.
    UNIQUE (sme_id, reference)
);

-- The matcher's amount-fallback path (ListOpenInvoicesBySME, filtered by
-- status = 'open') is the hot query on every incoming webhook — index it.
CREATE INDEX IF NOT EXISTS idx_invoices_sme_open
    ON invoices (sme_id, status)
    WHERE status = 'open';

-- Sealed (KMS-encrypted) owner keys. See internal/keystore — ciphertext is
-- always the output of a Sealer, never plaintext key material. This table
-- is the one in the whole schema you should back up and restrict access to
-- most tightly: losing it means losing the ability to sign withdrawals for
-- every SME, and reading it (if somehow decrypted) means being able to
-- move their money.
CREATE TABLE IF NOT EXISTS owner_keys (
    bmoni_user_id  TEXT PRIMARY KEY REFERENCES smes(bmoni_user_id),
    ciphertext     BYTEA NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);