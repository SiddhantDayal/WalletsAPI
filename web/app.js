const notice = document.querySelector('#notice');
const accessCard = document.querySelector('#access-card');
const walletCard = document.querySelector('#wallet-card');
let accountId = null;
let balanceVisible = false;
let pendingTransfer = null;

function message(text, kind = 'success') {
  notice.textContent = text;
  notice.className = `notice show ${kind}`;
}

async function api(path, options = {}) {
  const response = await fetch(path, {
    credentials: 'same-origin',
    ...options,
    headers: { 'Content-Type': 'application/json', ...(options.headers || {}) }
  });
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data.error || 'Request failed');
  return data;
}

function formData(form) {
  return Object.fromEntries(new FormData(form).entries());
}

function rupeesToPaise(value) {
  const match = /^(\d+)(?:\.(\d{1,2}))?$/.exec(String(value).trim());
  if (!match) throw new Error('Enter an amount with up to two decimal places.');
  const whole = Number(match[1]);
  const fraction = Number((match[2] || '').padEnd(2, '0'));
  const paise = whole * 100 + fraction;
  if (!Number.isSafeInteger(paise) || paise <= 0) throw new Error('Enter a valid amount greater than ₹0.00.');
  return paise;
}

function createIdempotencyKey() {
  if (crypto.randomUUID) return crypto.randomUUID();
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('');
}

function setTab(card, name) {
  card.querySelectorAll('.tab').forEach(button => {
    const active = button.dataset.tab === name;
    button.classList.toggle('active', active);
    button.setAttribute('aria-selected', String(active));
  });
  card.querySelectorAll('.panel').forEach(panel => panel.classList.toggle('hidden', panel.id !== `${name}-form`));
}

document.querySelectorAll('.tabs').forEach(tabs => {
  tabs.addEventListener('click', event => {
    const button = event.target.closest('.tab');
    if (button) setTab(tabs.closest('.card'), button.dataset.tab);
  });
});

document.querySelectorAll('.password-toggle').forEach(button => {
  button.addEventListener('click', () => {
    const input = button.parentElement.querySelector('input');
    const visible = input.type === 'password';
    input.type = visible ? 'text' : 'password';
    button.setAttribute('aria-label', visible ? 'Hide password' : 'Show password');
    button.setAttribute('aria-pressed', String(visible));
    button.querySelector('.eye-icon').classList.toggle('hidden', visible);
    button.querySelector('.eye-off-icon').classList.toggle('hidden', !visible);
  });
});

function showAccount(account) {
  accountId = account.id;
  document.querySelector('#account-name').textContent = account.username;
  document.querySelector('#account-id').textContent = account.id;
  balanceVisible = false;
  document.querySelector('#balance').textContent = '••••••';
  const balanceButton = document.querySelector('#view-balance');
  balanceButton.textContent = 'View Balance';
  balanceButton.setAttribute('aria-pressed', 'false');
  accessCard.classList.add('hidden');
  walletCard.classList.remove('hidden');
  setTab(walletCard, 'deposit');
}

document.querySelector('#view-balance').addEventListener('click', async () => {
  if (!accountId) return;
  const button = document.querySelector('#view-balance');
  if (balanceVisible) {
    balanceVisible = false;
    document.querySelector('#balance').textContent = '••••••';
    button.textContent = 'View Balance';
    button.setAttribute('aria-pressed', 'false');
    return;
  }
  try {
    const account = await api(`/api/accounts/${accountId}`);
    document.querySelector('#balance').textContent = new Intl.NumberFormat('en-IN', { style: 'currency', currency: 'INR' }).format(account.balance_paise / 100);
    balanceVisible = true;
    button.textContent = 'Hide Balance';
    button.setAttribute('aria-pressed', 'true');
  } catch (error) { message(error.message, 'error'); }
});

document.querySelector('#create-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = event.currentTarget;
  try {
    const account = await api('/api/accounts', { method: 'POST', body: JSON.stringify(formData(form)) });
    form.reset();
    document.querySelector('#login-form [name="username"]').value = account.username;
    setTab(accessCard, 'login');
    message(`Account created. Your account ID is ${account.id}. Log in to continue.`);
  } catch (error) { message(error.message, 'error'); }
});

document.querySelector('#login-form').addEventListener('submit', async event => {
  event.preventDefault();
  try {
    const account = await api('/api/login', { method: 'POST', body: JSON.stringify(formData(event.currentTarget)) });
    showAccount(account);
    message('You are logged in.');
  } catch (error) { message(error.message, 'error'); }
});

document.querySelector('#deposit-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = event.currentTarget;
  try {
    const amountPaise = rupeesToPaise(new FormData(form).get('amount_rupees'));
    const account = await api('/api/accounts/deposit', { method: 'POST', body: JSON.stringify({ amount_paise: amountPaise }) });
    showAccount(account);
    form.reset();
    message('Deposit successful.');
  } catch (error) { message(error.message, 'error'); }
});

document.querySelector('#transfer-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = event.currentTarget;
  const data = formData(form);
  try {
    const amountPaise = rupeesToPaise(data.amount_rupees);
    const signature = `${data.to_account_id}:${amountPaise}`;
    if (!pendingTransfer || pendingTransfer.signature !== signature) {
      pendingTransfer = { signature, key: createIdempotencyKey() };
    }
    const result = await api('/api/accounts/transfer', {
      method: 'POST',
      headers: { 'Idempotency-Key': pendingTransfer.key },
      body: JSON.stringify({ to_account_id: data.to_account_id, amount_paise: amountPaise })
    });
    showAccount(result.account);
    form.reset();
    pendingTransfer = null;
    message('Transfer successful.');
  } catch (error) { message(error.message, 'error'); }
});

document.querySelector('#logout').addEventListener('click', async () => {
  try { await api('/api/logout', { method: 'POST', body: '{}' }); }
  catch (error) { message(error.message, 'error'); return; }
  accountId = null;
  walletCard.classList.add('hidden');
  accessCard.classList.remove('hidden');
  setTab(accessCard, 'login');
  message('Logged out.');
});

async function restoreSession() {
  try {
    const session = await api('/api/session');
    if (session.authenticated) showAccount(session.account);
  } catch (error) {
    message('Could not restore your session. Please refresh or log in again.', 'error');
  }
}

restoreSession();
