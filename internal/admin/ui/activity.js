import {taskLabel} from './status.js';
import {linkedText} from './navigation.js';
import {$, api, button, date, el} from './core.js';
import {pageURL, routeParams} from './navigation.js';
import {link} from './workspace.js';

let current = '';
let generation = 0;
const labels = {
  playback_started:'Playback started', failover:'Switched playback source',
  source_failure:'Playback source failed', output_recovery:'Recovering output',
  account_capacity_strike:'Capacity strike added', account_capacity_cleared:'Capacity streak cleared',
  account_full:'Account at capacity', account_retired:'Account retired',
  import_imported:'Import completed', import_failed:'Import failed', import_interrupted:'Import interrupted',
  import_running:'Import running', import_queued:'Import queued', account_checked:'Account checked',
  account_check_failed:'Account check failed', stream_check_passed:'Stream check passed', stream_check_failed:'Stream check failed'
};

export async function init() {
  $('#activity-filter').onsubmit = event => {
    event.preventDefault();
    const fields = new FormData(event.currentTarget);
    location.hash = pageURL('activity', Object.fromEntries(fields));
  };
}

export async function route() {
  const route = routeParams();
  const fields = $('#activity-filter').elements;
  const profiles = await api('/api/profiles');
  fields.profile.replaceChildren(Object.assign(el('option','All tuners'),{value:''}),
    Object.assign(el('option','Shared events'),{value:'shared'}),
    ...(profiles || []).map(p => Object.assign(el('option',p.name),{value:p.id})));
  for (const name of ['profile','type','hours','q']) fields[name].value = route.get(name) || (name === 'hours' ? '24' : '');
}

function useOffset(offset) {
  location.hash = pageURL('activity', {...Object.fromEntries(routeParams()), offset});
}

export async function refresh() {
  const ticket = ++generation;
  const route = location.hash;
  const [data, snapshot] = await Promise.all([api('/api/timeline?' + routeParams()), api('/api/monitor').catch(() => null)]);
  if (ticket !== generation || location.hash !== route) return;
  const recent = $('#recent-events'); recent.replaceChildren();
  const records = [...(snapshot?.work?.recent || []).filter(j => (!['deferred', 'paused'].includes(j.outcome)||['rate_limited','oversized_catalogue','oversized_response'].includes(j.failure_kind))).map(j => ({time: j.finished, text: taskLabel(j,true)}))].sort((a,b) => b.time-a.time);
  const seen = new Set();
  for (const r of records) { if (seen.has(r.text)) continue; seen.add(r.text); const row=el('div', undefined, 'timeline-item'); row.append(linkedText(r.text),el('small',date(r.time)));recent.append(row);if(seen.size>=15)break }
  if (!seen.size) recent.append(el('p', 'No recent completed tasks. Cooldown deferrals are grouped under background work.'))
  const signature = JSON.stringify(data);
  if (signature === current) return;
  current = signature;
  const root = $('#activity-events');
  const open = new Set([...root.querySelectorAll('details[open]')].map(row => row.dataset.event));
  root.replaceChildren();
  if (!data.items.length) root.append(el('p', 'No activity matches these filters.'));
  for (const e of data.items) {
    const row = el('details', undefined, 'workspace-panel');
    row.dataset.event = e.kind + ':' + e.id;
    row.open = open.has(row.dataset.event);
    const detail = el('span', undefined, 'activity-summary');
    const label = labels[e.kind] || e.kind.replaceAll('_',' ');
    detail.append(el('time', date(e.happened)), el('strong', label),
      el('span', e.channel ? e.channel + ' · ' + e.tuner : e.channel_id ? 'Channel no longer available' : 'Shared event', 'muted'));
    const summary = el('summary');
    summary.append(detail);
    row.append(summary, el('p', e.reason || label));
    const links = el('div', undefined, 'row');
    if (e.profile_id && e.channel_id) links.append(link('Open channel', pageURL('output',{tuner:e.profile_id,channel:e.channel_id})));
    if (e.previous_account_id) links.append(link('Previous account #' + e.previous_account_id,pageURL('input',{account:e.previous_account_id})));
    if (e.account_id) links.append(link((e.kind === 'failover' ? 'Replacement account #' : 'Account #') + e.account_id,pageURL('input',{account:e.account_id})));
    if (e.group === 'imports') links.append(link('Import history',pageURL('input',{view:'history',job:e.id})));
    row.append(links);
    root.append(row);
  }
  const previous = button('Previous', () => useOffset(Math.max(0,data.offset - data.limit)));
  const next = button('Next', () => useOffset(data.offset + data.limit));
  previous.disabled = !data.offset;
  next.disabled = !data.has_next;
  $('#activity-pages').replaceChildren(previous,next);
}
