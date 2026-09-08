-- Schema for the SME Collection service.
--
-- Run this against a fresh database before starting the server with
-- DATABASE_URL set. There is no migration framework wired up yet — for
-- anything beyond local/staging use, put this behind golang-migrate,
-- goose, or atlas rather than hand-running it.

CREATE TABLE IF NOT EXISTS smes (
    id                 TEXT PRIMARY KEY,
    business_name      TEXT NOT NULL,
    first_name         TEXT NOT NULL DEFAULT '',
    last_name          TEXT NOT NULL DEFAULT '',
    email              TEXT NOT NULL UNIQUE,
    phone_number       TEXT NOT NULL DEFAULT '',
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

-- Registered Nigerian bank accounts SMEs withdraw collected funds to.
-- bmoni_bank_account_id is what internal/bmoni's offramp call references —
-- registering is a one-time step per bank account.
CREATE TABLE IF NOT EXISTS withdrawal_accounts (
    id                     TEXT PRIMARY KEY,
    sme_id                 TEXT NOT NULL REFERENCES smes(id),
    bmoni_bank_account_id  TEXT NOT NULL,
    account_number         TEXT NOT NULL,
    bank_code              TEXT NOT NULL,
    bank_name              TEXT NOT NULL,
    account_holder_name    TEXT NOT NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_withdrawal_accounts_sme ON withdrawal_accounts (sme_id);

-- One row per withdrawal attempt — an audit trail for real money movement,
-- kept independent of BMONI's own proposal record (see store.Withdrawal's
-- doc comment for why).
CREATE TABLE IF NOT EXISTS withdrawals (
    id                     TEXT PRIMARY KEY,
    sme_id                 TEXT NOT NULL REFERENCES smes(id),
    withdrawal_account_id  TEXT NOT NULL REFERENCES withdrawal_accounts(id),
    amount_ngn             NUMERIC(18, 2) NOT NULL,
    bmoni_proposal_id      TEXT NOT NULL DEFAULT '',
    status                 TEXT NOT NULL DEFAULT 'pending_signature',
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_withdrawals_sme ON withdrawals (sme_id);