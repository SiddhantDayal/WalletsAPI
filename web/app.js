const notice = document.querySelector('#notice');
const accessCard = document.querySelector('#access-card');
const walletCard = document.querySelector('#wallet-card');
let accountId = null;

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

function showAccount(account) {
  accountId = account.id;
  document.querySelector('#account-name').textContent = account.username;
  document.querySelector('#account-id').textContent = account.id;
  document.querySelector('#balance').textContent = account.balance_paise;
  accessCard.classList.add('hidden');
  walletCard.classList.remove('hidden');
}

async function refreshBalance() {
  if (!accountId) return;
  showAccount(await api(`/api/accounts/${accountId}`));
}

document.querySelector('#create-form').addEventListener('submit', async event => {
  event.preventDefault();
  const form = event.currentTarget;
  try {
    const account = await api('/api/accounts', { method: 'POST', body: JSON.stringify(formData(form)) });
    form.reset();
    message(`Account created. Your account ID is ${account.id}. Log in to continue.`);
    document.querySelector('#login-form [name="username"]').value = account.username;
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
  try {
    const account = await api('/api/accounts/deposit', { method: 'POST', body: JSON.stringify({ amount_paise: Number(new FormData(event.currentTarget).get('amount_paise')) }) });
    showAccount(account);
    event.currentTarget.reset();
    message('Deposit successful.');
  } catch (error) { message(error.message, 'error'); }
});

document.querySelector('#transfer-form').addEventListener('submit', async event => {
  event.preventDefault();
  const data = formData(event.currentTarget);
  try {
    await api('/api/accounts/transfer', { method: 'POST', body: JSON.stringify({ to_account_id: Number(data.to_account_id), amount_paise: Number(data.amount_paise) }) });
    await refreshBalance();
    event.currentTarget.reset();
    message('Transfer successful.');
  } catch (error) { message(error.message, 'error'); }
});

document.querySelector('#refresh').addEventListener('click', async () => {
  try { await refreshBalance(); message('Balance refreshed.'); }
  catch (error) { message(error.message, 'error'); }
});

document.querySelector('#logout').addEventListener('click', async () => {
  try { await api('/api/logout', { method: 'POST', body: '{}' }); }
  catch (error) { message(error.message, 'error'); return; }
  accountId = null;
  walletCard.classList.add('hidden');
  accessCard.classList.remove('hidden');
  message('Logged out on this browser.');
});
