package store

import (
	"context"
	"sync"
)

// MemoryStore implements SMEStore and InvoiceStore with plain Go maps.
//
// It is only for local development and tests — state is lost on restart,
// and it does not belong anywhere near production. Swap in a Postgres
// implementation of the same interfaces before you have real money moving
// through this.
type MemoryStore struct {
	mu                 sync.RWMutex
	smes               map[string]*SME
	invoices           map[string]*Invoice
	withdrawalAccounts map[string]*WithdrawalAccount
	withdrawals        map[string]*Withdrawal
}

// NewMemoryStore returns a ready-to-use in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		smes:               make(map[string]*SME),
		invoices:           make(map[string]*Invoice),
		withdrawalAccounts: make(map[string]*WithdrawalAccount),
		withdrawals:        make(map[string]*Withdrawal),
	}
}

// -- SMEStore --

func (m *MemoryStore) Create(ctx context.Context, s *SME) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *s
	m.smes[s.ID] = &cp
	return nil
}

func (m *MemoryStore) Get(ctx context.Context, id string) (*SME, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.smes[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *s
	return &cp, nil
}

func (m *MemoryStore) GetByBmoniUserID(ctx context.Context, bmoniUserID string) (*SME, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.smes {
		if s.BmoniUserID == bmoniUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) Update(ctx context.Context, s *SME) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.smes[s.ID]; !ok {
		return ErrNotFound
	}
	cp := *s
	m.smes[s.ID] = &cp
	return nil
}

// -- InvoiceStore --
//
// Named with an "Invoice" suffix (CreateInvoice, not Create) so MemoryStore
// can implement both SMEStore and InvoiceStore on one receiver without a
// method-name collision — SMEStore.Create and InvoiceStore.Create would
// otherwise both want the signature (ctx, *SME) / (ctx, *Invoice).

func (m *MemoryStore) CreateInvoice(ctx context.Context, inv *Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *inv
	m.invoices[inv.ID] = &cp
	return nil
}

func (m *MemoryStore) GetInvoice(ctx context.Context, id string) (*Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inv, ok := m.invoices[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *inv
	return &cp, nil
}

func (m *MemoryStore) ListInvoicesBySME(ctx context.Context, smeID string) ([]*Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*Invoice
	for _, inv := range m.invoices {
		if inv.SMEID == smeID {
			cp := *inv
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *MemoryStore) ListOpenInvoicesBySME(ctx context.Context, smeID string) ([]*Invoice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*Invoice
	for _, inv := range m.invoices {
		if inv.SMEID == smeID && inv.Status == InvoiceStatusOpen {
			cp := *inv
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *MemoryStore) UpdateInvoice(ctx context.Context, inv *Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.invoices[inv.ID]; !ok {
		return ErrNotFound
	}
	cp := *inv
	m.invoices[inv.ID] = &cp
	return nil
}

// -- WithdrawalAccountStore --

func (m *MemoryStore) CreateWithdrawalAccount(ctx context.Context, wa *WithdrawalAccount) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *wa
	m.withdrawalAccounts[wa.ID] = &cp
	return nil
}

func (m *MemoryStore) GetWithdrawalAccount(ctx context.Context, id string) (*WithdrawalAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wa, ok := m.withdrawalAccounts[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *wa
	return &cp, nil
}

func (m *MemoryStore) ListWithdrawalAccountsBySME(ctx context.Context, smeID string) ([]*WithdrawalAccount, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*WithdrawalAccount
	for _, wa := range m.withdrawalAccounts {
		if wa.SMEID == smeID {
			cp := *wa
			out = append(out, &cp)
		}
	}
	return out, nil
}

// -- WithdrawalStore --

func (m *MemoryStore) CreateWithdrawal(ctx context.Context, w *Withdrawal) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *w
	m.withdrawals[w.ID] = &cp
	return nil
}

func (m *MemoryStore) GetWithdrawal(ctx context.Context, id string) (*Withdrawal, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	w, ok := m.withdrawals[id]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *w
	return &cp, nil
}

func (m *MemoryStore) ListWithdrawalsBySME(ctx context.Context, smeID string) ([]*Withdrawal, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*Withdrawal
	for _, w := range m.withdrawals {
		if w.SMEID == smeID {
			cp := *w
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (m *MemoryStore) UpdateWithdrawal(ctx context.Context, w *Withdrawal) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.withdrawals[w.ID]; !ok {
		return ErrNotFound
	}
	cp := *w
	m.withdrawals[w.ID] = &cp
	return nil
}