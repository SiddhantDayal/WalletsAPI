const status = document.querySelector('#db-message');

function setStatus(text, error = false) {
  status.textContent = text;
  status.className = `notice show ${error ? 'error' : 'success'}`;
}

function cell(row, value) {
  const td = document.createElement('td');
  td.textContent = value == null || value === '' ? '—' : String(value);
  row.appendChild(td);
}

async function loadDatabase() {
  setStatus('Loading database information...');
  try {
    const response = await fetch('/api/evaluation/database', { credentials: 'same-origin' });
    const data = await response.json();
    if (!response.ok) throw new Error(data.error || 'Could not load database information.');

    const accountsBody = document.querySelector('#accounts-body');
    accountsBody.replaceChildren();
    if (data.accounts.length === 0) {
      const row = accountsBody.insertRow();
      const empty = row.insertCell();
      empty.colSpan = 3;
      empty.textContent = 'No accounts have been created yet.';
    } else {
      for (const account of data.accounts) {
        const row = accountsBody.insertRow();
        cell(row, account.id);
        cell(row, account.username);
        cell(row, account.balance_paise);
      }
    }

    const schemaBody = document.querySelector('#schema-body');
    schemaBody.replaceChildren();
    for (const column of data.schema) {
      const row = schemaBody.insertRow();
      cell(row, column.table_name);
      cell(row, column.column_name);
      cell(row, column.data_type);
      cell(row, column.is_nullable);
      cell(row, column.column_default);
    }
    setStatus(`Loaded ${data.accounts.length} account(s) and ${data.schema.length} schema column(s).`);
  } catch (error) {
    setStatus(error.message, true);
  }
}

document.querySelector('#reload-db').addEventListener('click', loadDatabase);
loadDatabase();
