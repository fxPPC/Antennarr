import {$, api, button, confirmAction, el, date, notice} from './core.js';
import {pageURL, routeParams} from './navigation.js';
import {link, table} from './workspace.js';
import {deliverySummary, providerWarning, viewerEventRow} from './reliability.js';
import {showLogo} from './channel-logo.js';

let sequence = 0;
let guide = {id: '', at: 0, items: new Map()};
let previous = '';
let visible = false;
const requested = new Set();
const cards = new Map();

export function enter() {
  if (!visible) requested.clear();
  visible = true;
}

export function leave() {
  visible = false;
  sequence++;
}

export function bind() {
  $('#overview-tuner').onchange = event => {
    location.hash = pageURL('status', {tuner: event.target.value});
  };
  $('#overview-filter').onchange = () => refresh().catch(e => notice(e.message));
}

export function playbackSummary(totals) {
  if (!totals?.starts && !totals?.source_failures) return '';
  const count = (n, label, plural = label + 's') => n.toLocaleString() + ' ' + (n === 1 ? label : plural);
  const starts = count(totals.starts, 'channel start');
  const switches = count(totals.failovers, 'source switch', 'source switches');
  const failures = count(totals.source_failures, 'source failure');
  const primary = totals.source_failures ? ` (${totals.primary_failures.toLocaleString()} primary)` : '';
  return `Since restart · ${starts} · ${switches} · ${failures}${primary}`;
}

function channelLink(channel) {
  const node = link(channel.name, pageURL('output', {tuner:channel.profile_id, channel:channel.id}));
  node.className = 'channel-link';
  showLogo(node, channel);
  return node;
}

export async function refresh(snapshot = null) {
  const ticket = ++sequence;
  const [profiles, channels, data] = await Promise.all([
    api('/api/profiles'), api('/api/channels'), snapshot || api('/api/monitor')
  ]);
  if (!visible || ticket !== sequence) return;
  const all = profiles || [];
  const selector = $('#overview-tuner');
  const selected = all.find(p => p.id === routeParams().get('tuner')) ||
    all.find(p => p.enabled) || all[0];
  const choices = all.map(p => [p.id, p.name + (p.enabled ? '' : ' (disabled)')]);
  if (JSON.stringify(choices) !== selector.dataset.choices) {
    selector.replaceChildren(...choices.map(([id, name]) => Object.assign(el('option', name), {value:id})));
    selector.dataset.choices = JSON.stringify(choices);
  }
  selector.disabled = !selected;
  selector.value = selected?.id || '';
  const live = new Map((data.live || []).map(row => [row.channel_id, row]));
  const outgoing = new Map((data.playback.outgoing_streams || []).map(row => [row.channel_id, row]));
  const channelsByID = new Map((channels || []).map(row => [row.id, row]));
  const profilesByID = new Map(all.map(row => [row.id, row]));
  const own = (channels || []).filter(c => c.profile_id === selected?.id);
  const needsGuide = !!selected && !selected.xmltv_disabled && !selected.guides_disabled && own.some(c => outgoing.has(c.id)) &&
    (guide.id !== selected.id || Date.now() - guide.at > 30000);
  const query = new URLSearchParams({profile_id: selected?.id || ''});
  const [roster, listing] = selected ? await Promise.all([
    api('/api/roster?' + query),
    needsGuide ? api('/api/guide?' + query).catch(() => null) : null
  ]) : [null, null];
  if (!visible || ticket !== sequence) return;
  if (listing) guide = {id: selected.id, at: Date.now(), items: new Map(Object.entries(listing.channels || {}))};
  const rosters = new Map((roster?.channels || []).map(row => [row.channel_id, row]));
  const coverage = $('#channel-coverage');
  const counts = {empty:0, partial:0, full:0};
  for (const channel of own) {
    if (!selected.enabled || !channel.enabled) continue;
    const roster = rosters.get(channel.id);
    const count = roster?.count || 0;
    counts[!count ? 'empty' : count >= roster.policy.target ? 'full' : 'partial']++;
  }
  coverage.replaceChildren(...Object.entries({empty:'Roster empty', partial:'Partial roster', full:'Full roster'}).map(([group, label]) => {
    const card = el('a', undefined, 'status-metric');
    card.href = pageURL('output', {tuner:selected?.id, coverage:group});
    card.append(el('strong', String(counts[group])), el('span', label));
    return card;
  }));
  const playing = own.filter(c => outgoing.has(c.id));
  const ready = own.filter(c => c.enabled && rosters.get(c.id)?.count > 0).length;
  const enabled = own.filter(c => c.enabled).length;
  $('#overview-readiness').textContent = !selected ? 'No tuners configured' :
    `${selected.enabled ? `${ready} of ${enabled} channels ready` : 'Tuner disabled'} · ${playing.length} playing`;
  renderCards(playing, outgoing, live, !selected?.xmltv_disabled && !selected?.guides_disabled && guide.id === selected?.id ? guide.items : new Map());
  const filter = $('#overview-filter').value;
  const rows = own.map(channel => {
    const r = rosters.get(channel.id);
    const isReady = selected.enabled && channel.enabled && r?.count > 0;
    const status = !selected.enabled || !channel.enabled ? 'Disabled' :
      isReady ? 'Ready' : r ? 'No verified sources' : 'Waiting for roster';
    const warning = selected.enabled && providerWarning(channel, r);
    return {channel, r, isReady, warning, status, playing:outgoing.has(channel.id)};
  }).filter(row => !filter || (filter === 'ready' ? row.isReady : filter === 'single' ? row.warning : row.warning || (!row.isReady && row.status !== 'Disabled')));
  const uses = [];
  for (const row of live.values()) {
    if (!outgoing.has(row.channel_id)) continue;
    const channel = channelsByID.get(row.channel_id);
    const tuner = profilesByID.get(channel?.profile_id);
    if (row.primary) uses.push([row.primary, tuner?.name, channel?.name, 'Primary']);
    if (row.ghost) uses.push([row.ghost, tuner?.name, channel?.name, 'Backup']);
  }
  const saved = data.database?.queue?.saved_accounts;
  const playback = playbackSummary(data.playback_totals);
  const events = data.recent_viewers || [];
  const history = $('#viewer-history');
  history.hidden = !events.length;
  const historyKey = JSON.stringify(events.map(e => [e.at, e.viewer_id, channelsByID.get(e.channel_id)?.name]));
  if (history.dataset.key !== historyKey) {
    history.dataset.key = historyKey;
    $('#viewer-events').replaceChildren(table(['Ended (UTC)', 'Channel', 'Viewer', 'Outcome', 'Delivery'],
      events.map(e => viewerEventRow(e, channelsByID.get(e.channel_id)?.name))));
  }
  const signature = JSON.stringify([rows, uses, saved, playback]);
  if (signature === previous) return;
  previous = signature;
  $('#overview-channels').replaceChildren(rows.length
    ? table(['No.', 'Channel', 'Sources', 'Status', 'Playing'], rows.map(({channel, r, isReady, warning, status, playing}) => [
      channel.number, channelLink(channel),
      el('span', r ? r.count + '/' + r.policy.target : '—', 'roster-fraction'),
      el('span', warning ? status + ' · ' + warning : status, isReady && !warning ? 'status-ready' : status === 'Disabled' ? 'muted' : 'status-attention'),
      playing ? 'Playing' : '—'
    ]))
    : el('p', selected ? 'No channels match this view.' : 'Add a tuner to start building a lineup.'));
  const accounts = new Set(uses.map(row => row[0])).size;
  const accountActivity = $('#overview-accounts');
  accountActivity.replaceChildren(el('p', `${accounts} ${accounts === 1 ? 'account' : 'accounts'} in use${saved == null ? '' : ' · ' + saved.toLocaleString() + ' saved'}`));
  if (uses.length) accountActivity.append(table(['Account', 'Tuner', 'Channel', 'Role'], uses.map(([id,...rest]) =>
      [link('Account #' + id, pageURL('input', {account:id})), ...rest])));
  if (playback) accountActivity.append(el('p', playback, 'muted'));
}

function renderCards(playing, outgoing, live, listings) {
  const root = $('#on-air');
  const ids = new Set(playing.map(channel => channel.id));
  for (const [id, card] of cards) {
    if (ids.has(id)) continue;
    card.node.remove();
    cards.delete(id);
    requested.delete(id);
  }
  if (!playing.length) {
    if (!root.firstElementChild) root.append(el('p', 'No channels playing on this tuner.'));
    return;
  }
  root.querySelector(':scope > p')?.remove();
  for (const channel of playing) {
    const id = channel.id;
    const output = outgoing.get(id);
    const status = live.get(id);
    let card = cards.get(id);
    if (!card) {
      const node = el('article', undefined, 'workspace-panel on-air-card');
      const artwork = el('div');
      const content = el('div');
      const title = el('h3');
      const state = el('p', '', 'status-ready');
      const details = el('small');
      const when = el('small');
      const stats = el('details',undefined,'delivery-stats');
      const delivery = el('small');
      stats.append(el('summary','Delivery details'),delivery);
      const stop = button('Stop playback', async () => {
        if (await confirmAction('Stop ' + channel.name + ' for all viewers?')) {
          await api('/api/outgoing/' + encodeURIComponent(id) + '/stop', 'POST', {});
          await refresh();
        }
      });
      stop.className = 'secondary';
      content.append(state, title, details, when, stats, stop);
      node.append(artwork, content);
      root.append(node);
      card = {node, artwork, title, state, details, when, stats, delivery, revision: -1};
      cards.set(id, card);
    }
    const url = '/api/outgoing/' + encodeURIComponent(id) + '/thumbnail';
    const revision = output.thumbnail_revision || 0;
    if (revision) {
      requested.delete(id);
    } else if (!requested.has(id)) {
      requested.add(id);
      void fetch(url + '?capture=1').catch(() => {});
    }
    if (card.revision !== revision) {
      card.revision = revision;
      const fallback = el('span', channel.name, 'on-air-placeholder');
      card.artwork.replaceChildren(fallback);
      if (revision) {
        const image = el('img');
        image.alt = '';
        image.onload = () => { if (card.revision === revision) card.artwork.replaceChildren(image); };
        image.src = url + '?v=' + revision;
      }
    }
    const programme = listings.get(id)?.now;
    card.state.textContent = status?.recovery || (status?.primary ? 'On air' : 'Starting playback');
    card.state.className = status?.recovery ? 'status-attention' : 'status-ready';
    card.delivery.textContent = deliverySummary(status,output.connections);
    card.stats.hidden = !card.delivery.textContent;
    card.title.textContent = programme?.title || channel.name;
    card.details.textContent = `CH ${channel.number} · ${channel.name} · ${output.viewers} ${output.viewers === 1 ? 'viewer' : 'viewers'}`;
    card.when.textContent = programme?.start ? date(programme.start) + ' – ' + date(programme.end || programme.stop) : '';
  }
}
