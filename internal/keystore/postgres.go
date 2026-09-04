package keystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	_ "github.com/lib/pq"
)

// ErrNotFound is returned when no key is stored for the given id.
var ErrNotFound = errors.New("keystore: not found")

// PostgresStore persists owner keys, sealed via a Sealer, in a dedicated
// owner_keys table (see internal/store/schema.sql). It never holds
// plaintext key material longer than a single Put/Get call.
type PostgresStore struct {
	db     *sql.DB
	sealer Sealer
}

// NewPostgresStore builds a PostgresStore. db can be shared with the rest
// of the application's connection pool — this only touches the
// owner_keys table.
func NewPostgresStore(db *sql.DB, sealer Sealer) *PostgresStore {
	return &PostgresStore{db: db, sealer: sealer}
}

// Put seals hexKey and upserts it for id (the BMONI user id — see the
// wiring in internal/api.Server.Keys for why that's the chosen key rather
// than our own SME row id).
//
// hexKey is a byte slice containing hex-encoded key material, not the raw
// 32-byte key, matching internal/signer.OwnerKey.Export's output — kept as
// a string end-to-end so this store's contract matches the api.KeyStore
// interface it satisfies.
func (p *PostgresStore) Put(ctx context.Context, id, hexKey string) error {
	ciphertext, err := p.sealer.Seal(ctx, []byte(hexKey))
	if err != nil {
		return fmt.Errorf("seal owner key: %w", err)
	}

	_, err = p.db.ExecContext(ctx, `
		INSERT INTO owner_keys (bmoni_user_id, ciphertext)
		VALUES ($1, $2)
		ON CONFLICT (bmoni_user_id) DO UPDATE SET ciphertext = EXCLUDED.ciphertext`,
		id, ciphertext,
	)
	if err != nil {
		return fmt.Errorf("store sealed owner key: %w", err)
	}
	return nil
}

// Get retrieves and unseals the key for id.
func (p *PostgresStore) Get(ctx context.Context, id string) (string, error) {
	var ciphertext []byte
	err := p.db.QueryRowContext(ctx,
		`SELECT ciphertext FROM owner_keys WHERE bmoni_user_id = $1`, id,
	).Scan(&ciphertext)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("load sealed owner key: %w", err)
	}

	plaintext, err := p.sealer.Unseal(ctx, ciphertext)
	if err != nil {
		return "", fmt.Errorf("unseal owner key: %w", err)
	}
	return string(plaintext), nil
}
