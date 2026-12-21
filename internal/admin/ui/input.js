import {$, api, autosave, button, confirmAction, date, el, field, notice, numeric, patchSettings} from './core.js';
import {pageURL, routeParams} from './navigation.js';
import {link, pageControls, table, tabs} from './workspace.js';
import {refreshImport} from './source-import.js';

let request = 0;
let transferRequest = 0;
let signature = '';
let loadedAt = 0;
const statusLabels = {ready:'Ready', full:'Full', suspect:'Needs attention', needs_playlist:'Needs subscriber playlist',
  queued:'Queued', inactive:'Inactive', retired:'Retired', manually_blocked:'Blocked'};

export async function init() {
  const s = await api('/api/settings');
  const toggle = $('#scans-active');
  const message = $('#scan-setting-status');
  toggle.checked = !s.scans_paused;
  toggle.disabled = false;
  toggle.onchange = async () => {
    const active = toggle.checked;
    toggle.disabled = true;
    try {
      const saved = await patchSettings({scans_paused: !active});
      toggle.checked = !saved.settings.scans_paused;
      message.textContent = toggle.checked ? 'Background scans enabled.' : 'Background scans paused.';
    } catch (err) {
      toggle.checked = !active;
      message.textContent = err.message;
    } finally { toggle.disabled = false; }
  };
  const f = $('#input-settings');
  const controls = [
    ['probe_seconds', 'Media probe duration, seconds', 3, 10],
    ['check_api_seconds', 'Provider API spacing, seconds', 1, 600],
    ['check_global_seconds', 'Global API spacing, seconds', 1, 60],
    ['check_stream_seconds', 'Provider stream spacing, seconds', 5, 3600],
    ['check_stream_global_seconds', 'Global stream spacing, seconds', 5, 60],
    ['catalogue_hours', 'Channel-list cache, hours', 12, 168]
  ];
  controls.forEach(([key,title,min,max]) => field(f, key, title, s[key], min, max));
  autosave(f, () => patchSettings(numeric(f, controls.map(([key]) => key))));
  $('#open-import').onclick = () => $('#import-dialog').showModal();
  const upstream = $('#upstream-info');
  upstream.ontoggle = () => {
    if (upstream.open) void refreshTransfers();
  };
  $('#queue-filter').onsubmit = event => {
    event.preventDefault();
    const {q, status} = event.currentTarget.elements;
    location.hash = pageURL('input', {q:q.value.trim(), status:status.value});
  };
  $('#clear-import-queue').onclick = async () => {
    if (!await confirmAction('Clear the import queue and remove its unassigned accounts and streams? Current rosters and in-use accounts are kept.')) return;
    const result = $('#clear-queue-result');
    try {
      const v = await api('/api/input/clear', 'POST', {confirmed:true});
      result.textContent = `Removed ${v.removed.accounts} accounts and ${v.removed.streams} queued streams.`;
      loadedAt = 0;
      await refresh();
    } catch (error) { result.textContent = error.message; }
  };
}

function goto(parameters) {
  location.hash = pageURL('input', {...Object.fromEntries(routeParams()), ...parameters});
}

export async function route() {
  tabs('#input .page-tabs');
  const route = routeParams();
  const view = route.get('view');
  $('#account-browser').hidden = !!view;
  // Guide preferences may have changed since the last visit to Sources.
  $('#upstream-info').hidden = true;
  $('#import-history').hidden = view !== 'history';
  $('#import-api').hidden = view !== 'api';
  $('#queue-filter').elements.q.value = route.get('q') || '';
  $('#queue-filter').elements.status.value = route.get('status') || '';
  loadedAt = 0;
}

export async function refresh() {
  const params = routeParams();
  const route = location.hash;
  const ticket = ++request;
  const view = params.get('view');
  await refreshImport().catch(error => { notice(error.message); });
  if (ticket !== request || route !== location.hash || Date.now() - loadedAt < 10000) return;
  if (!view) void refreshTransfers();
  const index = params.get('offset') || '0';
  if (view === 'history') {
    const id = Number(params.get('job'));
    if (Number.isSafeInteger(id) && id > 0) {
      const job = await api('/api/input/import/' + id).catch(error => ({error: error.message}));
      if (ticket !== request || route !== location.hash) return;
      loadedAt = Date.now();
      renderImportDetail(id, job);
    } else {
      const data = await api('/api/input/import/history?offset=' + encodeURIComponent(index));
      if (ticket !== request || route !== location.hash) return;
      loadedAt = Date.now();
      renderHistory(data);
    }
    return;
  }
  if (view) return;
  const query = new URLSearchParams({offset:index, q:params.get('q') || '', status:params.get('status') || ''});
  const accountID = Number(params.get('account'));
  const [list, detail, rules] = await Promise.all([
    api('/api/input/accounts?' + query),
    accountID > 0 ? api('/api/input/accounts/' + accountID + '?offset=' + encodeURIComponent(params.get('streams') || '0')).catch(error => ({error:error.message})) : null,
    accountID > 0 ? api('/api/removal-policy') : null
  ]);
  if (ticket !== request || route !== location.hash) return;
  loadedAt = Date.now();
  const fingerprint = JSON.stringify([list, detail, rules, accountID]);
  if (fingerprint !== signature) {
    signature = fingerprint;
    renderAccounts(list, accountID);
    renderDetail(detail, rules);
  }
  if ($('#queue-tools').open) {
    const data = await api('/api/roster?queue=1');
    if (route !== location.hash) return;
    $('#input-summary').textContent = `${data.queued_accounts} queued accounts · ${data.queued_streams} queued streams · ${data.accounts_retired_24h} accounts retired in the last 24 hours`;
  }
}

function renderAccounts(data, selected) {
  $('#accounts-title').textContent = `${data.total.toLocaleString()} ${data.total === 1 ? 'account' : 'accounts'}`;
  const base = Object.fromEntries(routeParams());
  const records = data.items.map(a => [
    link('Account #' + a.id, pageURL('input', {...base, account:a.id, streams:null})), a.provider,
    accountStatus(a), date(a.last_check)
  ]);
  const grid = table(['Account', 'Provider', 'Status', 'Last checked'], records);
  [...grid.querySelectorAll('tbody tr')].forEach((row, i) => {
    if (data.items[i].id === selected) row.className = 'selected-row';
  });
  $('#queue-list').replaceChildren(records.length ? grid : el('p', 'No matching accounts.'));
  pageControls($('#queue-pages'), data, offset => goto({offset}));
}

function accountStatus(account) {
  const status = account.status || account.state;
  return el('span', statusLabels[status] || status.replaceAll('_', ' '), status === 'ready' ? 'status-ready' : status === 'full' || status === 'suspect' ? 'status-attention' : 'muted');
}

const counter = (n, limit) => limit ? `${n || 0} / ${limit}` : `${n || 0} · retirement off`;
function renderDetail(detail, rules) {
  const root = $('#account-detail');
  const checksOpen = root.dataset.account === String(detail?.account?.id) && root.querySelector('details')?.open;
  root.dataset.account = detail?.account?.id || '';
  root.replaceChildren(el('h3', detail?.account ? 'Account #' + detail.account.id : 'Account details'));
  if (!detail?.account) {
    root.append(el('p', detail?.error || 'Select an account to view its checks and streams.'));
    return;
  }
  const {account:a, checks, streams} = detail;
  root.append(el('p', a.provider, 'muted'), accountStatus(a),
    el('p', 'Account failure strikes · ' + counter(a.consecutive_failures, rules.account_failures)),
    el('p', 'Consecutive full checks · ' + counter(a.capacity_strikes, rules.account_capacity)),
    link('Strike rules', '#admin'));
  if (a.last_capacity_strike && a.status === 'full') {
    root.append(el('small', 'Next full check can count from ' + date(a.last_capacity_strike + 6 * 60 * 60) + '.'));
  }
  if (a.status === 'full' && a.capacity_strikes && rules.account_capacity) {
    root.append(el('p', `Full on ${a.capacity_strikes} consecutive counted checks. Retires after ${rules.account_capacity}.`, 'status-attention'));
  }
  if (a.kind === 'portal' && a.state === 'needs_playlist') {
    root.append(el('p', 'Add an operator playlist URL or subscriber REST credentials to the MAC record and import the list again.'));
  } else if (a.kind === 'portal') {
    const result = el('p');
    result.setAttribute('role', 'status');
    root.append(button('Refresh portal channels', async () => {
      try {
        const saved = await api('/api/input/portal/refresh', 'POST', {account_id:a.id});
        result.textContent = saved.channels + ' channels imported.';
      } catch (error) { result.textContent = error.message; }
    }), result);
  }
  const history = el('details');
  history.open = !!checksOpen;
  history.append(el('summary', 'Check history'));
  if (checks?.length) history.append(table(['When','Result'], checks.map(check => [date(check.happened), check.reason || check.kind.replaceAll('_', ' ')])));
  else history.append(el('p', 'No checks recorded.'));
  root.append(history, el('h4', 'Related streams'));
  if (streams?.total) {
    root.append(table(['Stream','Status','Failure strikes'], streams.items.map(s =>
      [link(s.name || 'Stream #' + s.id, pageURL('output', {q:'stream:' + s.id})), s.state, counter(s.consecutive_failures, rules.stream_failures)])));
    const pages = el('div', undefined, 'row');
    pageControls(pages, streams, offset => goto({streams:offset}));
    root.append(pages);
  } else root.append(el('p', 'No saved streams.'));
}

function importCard(job, expanded) {
  const item = el('details', undefined, 'workspace-panel');
  item.dataset.job = job.job_id;
  item.open = expanded;
  const heading = job.origin === 'autofeed' ? 'Autofeed' : 'Manual import';
  item.append(el('summary', `${heading} #${job.job_id} · ${job.state} · ${date(job.started)}`),
    el('p', `${job.accounts_added || 0} accounts added · ${job.accounts_existing || 0} already known · ${job.failed_items || 0} failed`));
  for (const warning of job.warnings || []) item.append(el('p', warning, 'status-attention'));
  if (job.state === 'interrupted' || job.state === 'failed') item.append(el('p', job.summary || 'Import did not complete.'));
  return item;
}

function renderImportDetail(id, job) {
  const root = $('#import-history');
  const signature = JSON.stringify([id, job]);
  if (root.dataset.signature === signature) return;
  root.dataset.signature = signature;
  root.replaceChildren(link('← Import history', pageURL('input', {view:'history'})),
    el('h3', 'Import #' + id), job.error ? el('p', job.error) : importCard(job, true));
}

function renderHistory(data) {
  const root = $('#import-history');
  const signature = JSON.stringify(data);
  if (root.dataset.signature === signature) return;
  root.dataset.signature = signature;
  const open = new Set([...root.querySelectorAll('details[open]')].map(item => item.dataset.job));
  root.replaceChildren(el('h3', 'Import history'));
  if (!data.items.length) {
    root.append(el('p', 'No imports yet.'));
    return;
  }
  for (const job of data.items) root.append(importCard(job, open.has(String(job.job_id))));
  const pages = el('div', undefined, 'row');
  pageControls(pages, data, offset => goto({offset}));
  root.append(pages);
}

function formatBytes(n) {
  const units = ['B', 'kB', 'MB', 'GB', 'TB', 'PB'];
  let unit = 0;
  while (n >= 1000 && unit < units.length - 1) { n /= 1000; unit++; }
  return `${n.toLocaleString(undefined, { maximumFractionDigits: 1 })} ${units[unit]}`;
}

function renderGuideBandwidth(usage) {
  $('#guide-bandwidth').hidden = !usage;
  if (!usage) return;
  const meter = $('#guide-meter');
  meter.max = usage.limit_bytes;
  meter.value = usage.used_bytes;
  const used = `${formatBytes(usage.used_bytes)} of ${formatBytes(usage.limit_bytes)} used`;
  meter.setAttribute('aria-valuetext', used);
  $('#guide-used').textContent = used;
  $('#guide-remaining').textContent = `${formatBytes(usage.remaining_bytes)} left`;
  $('#guide-reserve').textContent = `The final ${formatBytes(usage.station_reserve_bytes)} are reserved for individual station lookups.`;
  const rows = (usage.top_feeds || []).map(feed => {
    const label = el('div', feed.kind === 'bulk' ? 'Bulk XMLTV' : 'Station lookup');
    label.append(el('code', feed.feed_id));
    return [label, formatBytes(feed.received_bytes)];
  });
  $('#guide-feeds').replaceChildren(rows.length
    ? table(['Busiest feeds', 'Received'], rows)
    : el('p', 'No guide downloads in the last hour.', 'muted'));
}

async function refreshTransfers() {
  const panel = $('#upstream-info');
  // Check once to decide whether to offer the panel, then poll only while open.
  if (!panel.hidden && !panel.open) return;
  const ticket = ++transferRequest;
  const route = location.hash;
  const [snapshot, profiles] = await Promise.all([
    api('/api/monitor').catch(() => null),
    api('/api/profiles').catch(() => [])
  ]);
  if (!snapshot || ticket !== transferRequest || route !== location.hash) return;
  const guidesEnabled = profiles.some(p => p.enabled && !p.xmltv_disabled && !p.guides_disabled);
  const transfers = snapshot.upstream_transfers;
  const bandwidth = guidesEnabled ? snapshot.guide_bandwidth : null;
  panel.hidden = !transfers && !bandwidth;
  renderGuideBandwidth(bandwidth);
  $('#upstream-total').hidden = $('#upstream-breakdown').hidden = !transfers;
  if (transfers) {
    $('#upstream-total').textContent = `${formatBytes(transfers.total_body_bytes)} read from provider responses since ${date(transfers.since)}. Includes ${formatBytes(transfers.transport_decoded_bytes)} measured after HTTP decompression.`;
    const breakdown = $('#upstream-breakdown');
    breakdown.replaceChildren();
    for (const [key, label] of Object.entries({ guide: 'Programme guides', catalogue_access: 'Catalogue and account access', media_probe: 'Media checks', live_candidate: 'Live candidates', live_primary: 'Live primaries', live_standby: 'Live standbys', other: 'Other' })) {
      if (key === 'guide' && !guidesEnabled) continue;
      breakdown.append(el('dt', label), el('dd', formatBytes(transfers.body_bytes[key] || 0)));
    }
  }
}
