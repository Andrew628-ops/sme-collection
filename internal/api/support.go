package api

import (
	"context"
	"crypto/rand"
	"fmt"
	"sync"
)

// newID is a dependency-free unique-id generator. Swap for a real UUID
// library or your database's id generation once you're off MemoryStore.
func newID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("%x", buf)
}

// MemoryKeyStore is a KeyStore implementation for local development only.
//
// Owner keys are the one piece of key material in this system that can
// move money on BMONI if leaked. Do not deploy this implementation —
// replace it with a real secrets manager / KMS before handling any real
// funds. It exists purely so the service is runnable end-to-end today.
type MemoryKeyStore struct {
	mu   sync.RWMutex
	keys map[string]string
}

// NewMemoryKeyStore returns a ready-to-use, insecure, dev-only KeyStore.
func NewMemoryKeyStore() *MemoryKeyStore {
	return &MemoryKeyStore{keys: make(map[string]string)}
}

func (m *MemoryKeyStore) Put(ctx context.Context, smeID, hexKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys[smeID] = hexKey
	return nil
}

func (m *MemoryKeyStore) Get(ctx context.Context, smeID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k, ok := m.keys[smeID]
	if !ok {
		return "", fmt.Errorf("no key stored for sme %s", smeID)
	}
	return k, nil
}
