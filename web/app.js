// SME Collection — frontend. Vanilla JS, no build step: fetch() against
// the Go API, same origin. State that survives a reload lives in
// localStorage, keyed on the SME id — there is no login/session system
// yet (see the note in the project's chat history), so this is a
// single-tenant-per-browser dev harness, not multi-user auth.

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

const state = {
  smeId: localStorage.getItem('smeId'),
  sme: null,
};

// ---------------------------------------------------------------- API ----

async function api(method, path, body) {
  const opts = { method, headers: {} };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  const text = await res.text();
  const data = text ? JSON.parse(text) : null;
  if (!res.ok) {
    const err = new Error((data && data.error) || `request failed (${res.status})`);
    err.status = res.status;
    err.data = data;
    throw err;
  }
  return data;
}

// ------------------------------------------------------------ helpers ----

function money(amountStr) {
  const n = Number(amountStr);
  if (Number.isNaN(n)) return `₦${amountStr}`;
  return '₦' + n.toLocaleString('en-NG', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
}

function statusEl(status) {
  const span = document.createElement('span');
  span.className = `status ${status}`;
  span.innerHTML = `<span class="dot"></span>${status.replace(/_/g, ' ')}`;
  return span;
}

function showError(container, message) {
  container.innerHTML = '';
  if (!message) return;
  const div = document.createElement('div');
  div.className = 'banner error';
  div.textContent = message;
  container.appendChild(div);
}

function setScreen(id) {
  ['screen-onboard', 'screen-kyc', 'app'].forEach(s => {
    $('#' + s).hidden = s !== id;
  });
}

// -------------------------------------------------------------- boot ----

async function boot() {
  if (!state.smeId) {
    setScreen('screen-onboard');
    return;
  }
  try {
    state.sme = await api('GET', `/api/smes/${state.smeId}`);
  } catch (e) {
    // Stored id no longer resolves (e.g. dev store reset on restart) —
    // don't strand the person on a dead screen, just restart onboarding.
    localStorage.removeItem('smeId');
    state.smeId = null;
    setScreen('screen-onboard');
    return;
  }

  if (state.sme.onboardingStatus === 'ngn_active') {
    setScreen('app');
    $('#rail-business-name').textContent = state.sme.businessName;
    showView('overview');
  } else {
    prefillKYC(state.sme);
    setScreen('screen-kyc');
  }
}

// Pre-fill what onboarding already collected so the person isn't asked
// for their name and phone number a second time on the KYC screen.
function prefillKYC(sme) {
  $('#kyc-first').value = sme.firstName || '';
  $('#kyc-last').value = sme.lastName || '';
  $('#kyc-phone').value = sme.phoneNumber || '';
}

// --------------------------------------------------------- onboarding ----

$('#form-onboard').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errBox = $('#onboard-error');
  showError(errBox, null);
  try {
    const sme = await api('POST', '/api/smes', {
      businessName: $('#ob-name').value.trim(),
      firstName: $('#ob-first').value.trim(),
      lastName: $('#ob-last').value.trim(),
      email: $('#ob-email').value.trim(),
      phoneNumber: $('#ob-phone').value.trim(),
    });
    state.sme = sme;
    state.smeId = sme.id;
    localStorage.setItem('smeId', sme.id);
    prefillKYC(sme);
    setScreen('screen-kyc');
  } catch (err) {
    showError(errBox, err.message);
  }
});

// ------------------------------------------------------------- KYC ----

$('#form-kyc').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errBox = $('#kyc-error');
  const btn = $('#kyc-submit');
  showError(errBox, null);
  btn.disabled = true;
  btn.textContent = 'Verifying…';
  try {
    const sme = await api('POST', `/api/smes/${state.smeId}/kyc/nigeria`, {
      bvn: $('#kyc-bvn').value.trim(),
      firstName: $('#kyc-first').value.trim(),
      lastName: $('#kyc-last').value.trim(),
      phoneNumber: $('#kyc-phone').value.trim(),
      dateOfBirth: $('#kyc-dob').value,
      streetLine1: $('#kyc-street').value.trim(),
      city: $('#kyc-city').value.trim(),
      state: $('#kyc-state').value.trim(),
      postalCode: $('#kyc-postal').value.trim(),
    });
    state.sme = sme;
    setScreen('app');
    $('#rail-business-name').textContent = sme.businessName;
    showView('overview');
  } catch (err) {
    if (err.status === 422 && err.data && err.data.missing) {
      showError(errBox, `A few things are still missing: ${err.data.missing.join(', ')}`);
    } else {
      showError(errBox, err.message);
    }
  } finally {
    btn.disabled = false;
    btn.textContent = 'Verify and activate';
  }
});

// ---------------------------------------------------------- nav/views ----

$$('.rail-nav button').forEach(btn => {
  btn.addEventListener('click', () => showView(btn.dataset.view));
});

function showView(name) {
  $$('.rail-nav button').forEach(b => b.classList.toggle('active', b.dataset.view === name));
  $$('.view').forEach(v => v.classList.toggle('active', v.id === `view-${name}`));
  if (name === 'overview') loadOverview();
  if (name === 'invoices') loadInvoices();
  if (name === 'withdrawals') loadWithdrawals();
}

// ---------------------------------------------------------- overview ----

async function loadOverview() {
  const bannerBox = $('#overview-deposit-banner');
  bannerBox.innerHTML = '';
  if (state.sme.ngnAccountNumber) {
    const banner = document.createElement('div');
    banner.className = 'banner';
    banner.innerHTML = `
      <div class="banner-label">Customers pay you at</div>
      <div class="banner-value">${state.sme.ngnAccountNumber} · ${state.sme.ngnBankName}</div>
    `;
    bannerBox.appendChild(banner);
  }

  let invoices = [];
  try {
    invoices = (await api('GET', `/api/smes/${state.smeId}/invoices`)) || [];
  } catch (e) { /* fall through with empty list */ }

  const open = invoices.filter(i => i.status === 'open');
  const paid = invoices.filter(i => i.status === 'matched' || i.status === 'paid');
  const collected = paid.reduce((sum, i) => sum + Number(i.amountNgn || 0), 0);

  const stats = $('#overview-stats');
  stats.innerHTML = '';
  [
    ['Collected', money(collected.toFixed(2))],
    ['Open invoices', String(open.length)],
    ['Total invoices', String(invoices.length)],
  ].forEach(([cap, num]) => {
    const el = document.createElement('div');
    el.className = 'stat';
    el.innerHTML = `<div class="num">${num}</div><div class="cap">${cap}</div>`;
    stats.appendChild(el);
  });

  const recent = $('#overview-recent');
  recent.innerHTML = '';
  const top = invoices.slice(0, 5);
  if (top.length === 0) {
    recent.appendChild(emptyState('No invoices yet', 'Create your first invoice from the Invoices tab.'));
  } else {
    recent.appendChild(invoiceLedger(top));
  }
}

// ---------------------------------------------------------- invoices ----

async function loadInvoices() {
  const box = $('#invoices-list');
  box.innerHTML = '';
  let invoices = [];
  try {
    invoices = (await api('GET', `/api/smes/${state.smeId}/invoices`)) || [];
  } catch (e) {
    showError(box, e.message);
    return;
  }
  if (invoices.length === 0) {
    box.appendChild(emptyState('No invoices yet', 'Create one with the button above — your customer pays into your NGN account and it\u2019s matched automatically.'));
    return;
  }
  box.appendChild(invoiceLedger(invoices));
}

function invoiceLedger(invoices) {
  const ledger = document.createElement('div');
  ledger.className = 'ledger';
  invoices.forEach(inv => {
    const row = document.createElement('div');
    row.className = 'ledger-row';
    const left = document.createElement('div');
    left.innerHTML = `
      <div>${inv.description || inv.customerName || inv.reference}</div>
      <div class="label">${inv.reference}${inv.customerName ? ' · ' + inv.customerName : ''}</div>
    `;
    const right = document.createElement('div');
    right.className = 'value';
    const amt = document.createElement('div');
    amt.className = 'money';
    amt.textContent = money(inv.amountNgn);
    right.appendChild(amt);
    right.appendChild(statusEl(inv.status));
    row.appendChild(left);
    row.appendChild(right);
    ledger.appendChild(row);
  });
  return ledger;
}

$('#btn-new-invoice').addEventListener('click', () => openModal('modal-invoice'));

$('#form-invoice').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errBox = $('#invoice-error');
  showError(errBox, null);
  try {
    await api('POST', `/api/smes/${state.smeId}/invoices`, {
      amountNgn: Number($('#inv-amount').value).toFixed(2),
      customerName: $('#inv-customer-name').value.trim(),
      customerEmail: $('#inv-customer-email').value.trim(),
      description: $('#inv-description').value.trim(),
    });
    closeModal('modal-invoice');
    $('#form-invoice').reset();
    loadInvoices();
    loadOverview();
  } catch (err) {
    showError(errBox, err.message);
  }
});

// -------------------------------------------------------- withdrawals ----

let cachedAccounts = [];

async function loadWithdrawals() {
  const accountsBox = $('#withdrawal-accounts-list');
  const historyBox = $('#withdrawals-list');
  accountsBox.innerHTML = '';
  historyBox.innerHTML = '';

  try {
    cachedAccounts = (await api('GET', `/api/smes/${state.smeId}/withdrawal-accounts`)) || [];
  } catch (e) {
    showError(accountsBox, e.message);
    return;
  }

  if (cachedAccounts.length === 0) {
    accountsBox.appendChild(emptyState('No withdrawal accounts yet', 'Use "Add account" above to register a bank account you can withdraw to.'));
  } else {
    const ledger = document.createElement('div');
    ledger.className = 'ledger';
    cachedAccounts.forEach(a => {
      const row = document.createElement('div');
      row.className = 'ledger-row';
      row.innerHTML = `
        <div>
          <div>${a.accountHolderName}</div>
          <div class="label">${a.bankName} · ${a.accountNumber}</div>
        </div>
      `;
      ledger.appendChild(row);
    });
    accountsBox.appendChild(ledger);
  }

  let withdrawals = [];
  try {
    withdrawals = (await api('GET', `/api/smes/${state.smeId}/withdrawals`)) || [];
  } catch (e) {
    showError(historyBox, e.message);
    return;
  }
  if (withdrawals.length === 0) {
    historyBox.appendChild(emptyState('No withdrawals yet', 'Your withdrawal history will show up here.'));
  } else {
    const ledger = document.createElement('div');
    ledger.className = 'ledger';
    withdrawals.forEach(w => {
      const row = document.createElement('div');
      row.className = 'ledger-row';
      const left = document.createElement('div');
      left.innerHTML = `<div>Withdrawal</div><div class="label">${new Date(w.createdAt).toLocaleString()}</div>`;
      const right = document.createElement('div');
      right.className = 'value';
      const amt = document.createElement('div');
      amt.className = 'money';
      amt.textContent = money(w.amountNgn);
      right.appendChild(amt);
      right.appendChild(statusEl(w.status));
      row.appendChild(left);
      row.appendChild(right);
      ledger.appendChild(row);
    });
    historyBox.appendChild(ledger);
  }
}

$('#btn-new-withdrawal').addEventListener('click', () => {
  if (cachedAccounts.length === 0) {
    showError($('#withdrawals-list'), null);
    openModal('modal-account');
    return;
  }
  const sel = $('#wd-account');
  sel.innerHTML = cachedAccounts.map(a =>
    `<option value="${a.id}">${a.bankName} · ${a.accountNumber} (${a.accountHolderName})</option>`
  ).join('');
  openModal('modal-withdraw');
});

// Direct entry point for adding a withdrawal account (also reached via
// the "withdraw funds" guard above when no account exists yet).
const addAccountBtn = document.createElement('button');
addAccountBtn.className = 'btn btn-quiet';
addAccountBtn.textContent = 'Add account';
addAccountBtn.style.marginBottom = '14px';
addAccountBtn.addEventListener('click', () => openModal('modal-account'));
$('#view-withdrawals h2').insertAdjacentElement('afterend', addAccountBtn);

$('#form-verify').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errBox = $('#account-error');
  showError(errBox, null);
  try {
    const result = await api('POST', `/api/smes/${state.smeId}/withdrawal-accounts/nigeria/verify`, {
      accountNumber: $('#acc-number').value.trim(),
      bankCode: $('#acc-bank-code').value.trim(),
    });
    $('#verified-name').textContent = result.accountHolderName;
    $('#form-verify').hidden = true;
    $('#form-register').hidden = false;
  } catch (err) {
    showError(errBox, err.message);
  }
});

$('#form-register').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errBox = $('#account-error');
  showError(errBox, null);
  try {
    await api('POST', `/api/smes/${state.smeId}/withdrawal-accounts/nigeria`, {
      accountNumber: $('#acc-number').value.trim(),
      bankCode: $('#acc-bank-code').value.trim(),
      bankName: $('#acc-bank-name').value.trim(),
      accountHolderName: $('#verified-name').textContent,
    });
    closeModal('modal-account');
    resetAccountModal();
    loadWithdrawals();
  } catch (err) {
    showError(errBox, err.message);
  }
});

function resetAccountModal() {
  $('#form-verify').reset();
  $('#form-register').reset();
  $('#form-verify').hidden = false;
  $('#form-register').hidden = true;
}

$('#form-withdraw').addEventListener('submit', async (e) => {
  e.preventDefault();
  const errBox = $('#withdraw-error');
  const btn = e.target.querySelector('button[type=submit]');
  showError(errBox, null);
  btn.disabled = true;
  btn.textContent = 'Signing…';
  try {
    await api('POST', `/api/smes/${state.smeId}/withdrawals`, {
      withdrawalAccountId: $('#wd-account').value,
      amountNgn: Number($('#wd-amount').value).toFixed(2),
    });
    closeModal('modal-withdraw');
    $('#form-withdraw').reset();
    loadWithdrawals();
  } catch (err) {
    showError(errBox, err.message);
  } finally {
    btn.disabled = false;
    btn.textContent = 'Sign and send';
  }
});

// -------------------------------------------------------------- misc ----

function emptyState(title, body) {
  const div = document.createElement('div');
  div.className = 'empty';
  div.innerHTML = `<strong>${title}</strong>${body}`;
  return div;
}

function openModal(id) {
  $('#' + id).classList.add('active');
}
function closeModal(id) {
  $('#' + id).classList.remove('active');
}
$$('[data-close]').forEach(el => {
  el.addEventListener('click', (e) => {
    const backdrop = e.target.closest('.modal-backdrop');
    closeModal(backdrop.id);
    if (backdrop.id === 'modal-account') resetAccountModal();
  });
});
$$('.modal-backdrop').forEach(el => {
  el.addEventListener('click', (e) => {
    if (e.target === el) {
      closeModal(el.id);
      if (el.id === 'modal-account') resetAccountModal();
    }
  });
});

boot();
