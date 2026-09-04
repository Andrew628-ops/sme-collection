// Postgres-backed SMEStore and InvoiceStore. See schema.sql for the table
// definitions this expects to already exist.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "github.com/lib/pq" // registers the "postgres" database/sql driver
)

// PostgresStore implements both SMEStore and InvoiceStore over a single
// *sql.DB. Method names follow the same CreateInvoice/GetInvoice/etc.
// convention as MemoryStore, for the same reason: one receiver, two
// interfaces, no signature collisions.
type PostgresStore struct {
	db *sql.DB
}

// OpenPostgresStore opens (and pings) a Postgres connection pool.
// dataSourceName is a standard libpq connection string, e.g.
// "postgres://user:pass@host:5432/dbname?sslmode=require".
//
// Callers own the returned *sql.DB's lifetime — call Close() on shutdown.
func OpenPostgresStore(dataSourceName string) (*PostgresStore, error) {
	db, err := sql.Open("postgres", dataSourceName)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}

	// Conservative defaults for a small API service; tune once you have
	// real traffic numbers.
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	return &PostgresStore{db: db}, nil
}

// Close releases the underlying connection pool.
func (p *PostgresStore) Close() error {
	return p.db.Close()
}

// -- SMEStore --

func (p *PostgresStore) Create(ctx context.Context, s *SME) error {
	const q = `
		INSERT INTO smes (
			id, business_name, email, created_at,
			bmoni_user_id, owner_address, smart_wallet_id,
			ngn_wallet_address, onboarding_status,
			ngn_account_number, ngn_bank_name
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`
	_, err := p.db.ExecContext(ctx, q,
		s.ID, s.BusinessName, s.Email, s.CreatedAt,
		s.BmoniUserID, s.OwnerAddress, s.SmartWalletID,
		s.NGNWalletAddress, s.OnboardingStatus,
		s.NGNAccountNumber, s.NGNBankName,
	)
	if err != nil {
		return fmt.Errorf("insert sme: %w", err)
	}
	return nil
}

func (p *PostgresStore) Get(ctx context.Context, id string) (*SME, error) {
	const q = `
		SELECT id, business_name, email, created_at,
			bmoni_user_id, owner_address, smart_wallet_id,
			ngn_wallet_address, onboarding_status,
			ngn_account_number, ngn_bank_name
		FROM smes WHERE id = $1`
	return p.scanSME(p.db.QueryRowContext(ctx, q, id))
}

func (p *PostgresStore) GetByBmoniUserID(ctx context.Context, bmoniUserID string) (*SME, error) {
	const q = `
		SELECT id, business_name, email, created_at,
			bmoni_user_id, owner_address, smart_wallet_id,
			ngn_wallet_address, onboarding_status,
			ngn_account_number, ngn_bank_name
		FROM smes WHERE bmoni_user_id = $1`
	return p.scanSME(p.db.QueryRowContext(ctx, q, bmoniUserID))
}

func (p *PostgresStore) Update(ctx context.Context, s *SME) error {
	const q = `
		UPDATE smes SET
			business_name = $2, email = $3,
			bmoni_user_id = $4, owner_address = $5, smart_wallet_id = $6,
			ngn_wallet_address = $7, onboarding_status = $8,
			ngn_account_number = $9, ngn_bank_name = $10
		WHERE id = $1`
	res, err := p.db.ExecContext(ctx, q,
		s.ID, s.BusinessName, s.Email,
		s.BmoniUserID, s.OwnerAddress, s.SmartWalletID,
		s.NGNWalletAddress, s.OnboardingStatus,
		s.NGNAccountNumber, s.NGNBankName,
	)
	if err != nil {
		return fmt.Errorf("update sme: %w", err)
	}
	return checkRowsAffected(res)
}

func (p *PostgresStore) scanSME(row *sql.Row) (*SME, error) {
	var s SME
	err := row.Scan(
		&s.ID, &s.BusinessName, &s.Email, &s.CreatedAt,
		&s.BmoniUserID, &s.OwnerAddress, &s.SmartWalletID,
		&s.NGNWalletAddress, &s.OnboardingStatus,
		&s.NGNAccountNumber, &s.NGNBankName,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan sme: %w", err)
	}
	return &s, nil
}

// -- InvoiceStore --

func (p *PostgresStore) CreateInvoice(ctx context.Context, inv *Invoice) error {
	const q = `
		INSERT INTO invoices (
			id, sme_id, reference, customer_name, customer_email,
			amount_ngn, description, status, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`
	_, err := p.db.ExecContext(ctx, q,
		inv.ID, inv.SMEID, inv.Reference, inv.CustomerName, inv.CustomerEmail,
		inv.AmountNGN, inv.Description, inv.Status, inv.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert invoice: %w", err)
	}
	return nil
}

func (p *PostgresStore) GetInvoice(ctx context.Context, id string) (*Invoice, error) {
	const q = invoiceSelect + ` WHERE id = $1`
	return p.scanInvoice(p.db.QueryRowContext(ctx, q, id))
}

func (p *PostgresStore) ListInvoicesBySME(ctx context.Context, smeID string) ([]*Invoice, error) {
	const q = invoiceSelect + ` WHERE sme_id = $1 ORDER BY created_at DESC`
	return p.queryInvoices(ctx, q, smeID)
}

func (p *PostgresStore) ListOpenInvoicesBySME(ctx context.Context, smeID string) ([]*Invoice, error) {
	const q = invoiceSelect + ` WHERE sme_id = $1 AND status = 'open' ORDER BY created_at DESC`
	return p.queryInvoices(ctx, q, smeID)
}

func (p *PostgresStore) UpdateInvoice(ctx context.Context, inv *Invoice) error {
	const q = `
		UPDATE invoices SET
			customer_name = $2, customer_email = $3, amount_ngn = $4,
			description = $5, status = $6, matched_at = $7, matched_deposit_ref = $8
		WHERE id = $1`
	res, err := p.db.ExecContext(ctx, q,
		inv.ID, inv.CustomerName, inv.CustomerEmail, inv.AmountNGN,
		inv.Description, inv.Status, nullableTime(inv.MatchedAt), inv.MatchedDepositRef,
	)
	if err != nil {
		return fmt.Errorf("update invoice: %w", err)
	}
	return checkRowsAffected(res)
}

const invoiceSelect = `
	SELECT id, sme_id, reference, customer_name, customer_email,
		amount_ngn, description, status, created_at, matched_at, matched_deposit_ref
	FROM invoices`

func (p *PostgresStore) queryInvoices(ctx context.Context, q string, args ...any) ([]*Invoice, error) {
	rows, err := p.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query invoices: %w", err)
	}
	defer rows.Close()

	var out []*Invoice
	for rows.Next() {
		inv, err := scanInvoiceRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func (p *PostgresStore) scanInvoice(row *sql.Row) (*Invoice, error) {
	inv, err := scanInvoiceRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return inv, err
}

func scanInvoiceRow(row rowScanner) (*Invoice, error) {
	var inv Invoice
	var matchedAt sql.NullTime
	err := row.Scan(
		&inv.ID, &inv.SMEID, &inv.Reference, &inv.CustomerName, &inv.CustomerEmail,
		&inv.AmountNGN, &inv.Description, &inv.Status, &inv.CreatedAt, &matchedAt, &inv.MatchedDepositRef,
	)
	if err != nil {
		return nil, err
	}
	if matchedAt.Valid {
		inv.MatchedAt = &matchedAt.Time
	}
	return &inv, nil
}

func nullableTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

func checkRowsAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}