import {clientConnections} from './connections.js';
import {providerWarning} from './reliability.js';
import {artworkLabel, bindLogoEditor, renderLogoEditor, showLogo} from './channel-logo.js';
import {guideSettings, guideInspector, paintChannelGuide, standbyLabel, matchesChannelFilter} from './guide.js';
import { routeParams, pageURL, linkedText } from './navigation.js';
import { confirmAction } from './core.js';
import {tunerSlotSummary} from './listeners.js';
import { profilePath, profileChannels, profileLabel } from './profiles.js';
import {
  $,
  el,
  api,
  notice,
  button,
  field,
  help,
  select,
  autosave,
  patchSettings,
  numeric,
  date,
} from './core.js';
let ready = false, profiles = [], presets = [], channels = [], selectedProfile = '';
const channelCards = new Map(), profileCards = new Map();
let listeners, loadingProfiles, viewKey = '';
let rosterByChannel = new Map(), guideByChannel = new Map(), liveByChannel = new Map();
let guideReadAt = 0, refreshGeneration = 0;
function applyGuideSnapshot(guides, monitor) {
  if (guides) {
    guideByChannel = new Map(guides.flatMap(g => Object.entries(g.channels || {})));
    guideReadAt = Date.now();
  }
  liveByChannel = new Map((monitor?.live || []).map(l => [l.channel_id,l]));
}
export function invalidateProfiles() {
  viewKey = '';
}
function view() {
  const params = routeParams();
  return {tuner: params.get('tuner') || '', coverage: params.get('coverage') || '', searching: !!params.get('q')};
}
function channelURL(profile, extra = {}) {
  return pageURL('output', {tuner: profile, ...extra});
}
function navLink(label, href, cls) {
  const a = el('a', label, cls);
  a.href = href;
  return a;
}
const operationProfile = () => {
  if (!profiles.some(profile => profile.id === selectedProfile)) throw new Error('Choose a tuner first.');
  return selectedProfile;
};
let searchGeneration=0, searchMatches=new Set(), searchSignature=null, searchQuery=null;
const preference = [
  ['stability', 'Prefer stream stability'],
  ['diversity', 'Prefer source diversity']
];
export async function init() {
  if (ready) return;
  const status = $('#tuner-load-state');
  status.textContent = 'Loading tuners…';
  let s;
  try {
    s = await api('/api/settings');
  } catch (error) {
    status.textContent = 'Unable to load tuner settings. Retrying shortly.';
    throw error;
  }
  $('#export-lineup').onclick = async () => {
    const trigger = $('#export-lineup');
    trigger.disabled = true;
    try {
      const profileID = operationProfile();
      const lineup = await api(profilePath('/api/lineup', profileID));
      const url = URL.createObjectURL(new Blob([JSON.stringify(lineup, null, 2)], {type: 'application/json'}));
      const link = el('a');
      link.href = url;
      link.download = 'antennarr-' + profileID + '-channels.json';
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (error) { notice(error.message); }
    finally { trigger.disabled = false; }
  };
  $('#lineup-import').onsubmit = async event => {
    event.preventDefault();
    const form = event.currentTarget, submit = form.querySelector('button');
    try {
      const profileID = operationProfile(), name = profileLabel(profiles, profileID);
      const file = form.elements.lineup.files[0];
      if (!file || file.size > 2 * 1024 * 1024) throw new Error('Choose a channel JSON file up to 2 MiB.');
      let lineup;
      try { lineup = JSON.parse(await file.text()); } catch { throw new Error('This is not a valid channel lineup JSON file.'); }
      if (!await confirmAction('Replace all channels in ' + name + '? Its rosters will rebuild. Other tuners, accounts, and settings are kept.')) return;
      submit.disabled = true;
      $('#lineup-result').textContent = 'Replacing channels…';
      await api(profilePath('/api/lineup', profileID), 'POST', {confirmed: true, lineup});
      if (selectedProfile === profileID) selectProfile(profileID, true);
      await loadChannels();
      $('#lineup-result').textContent = 'Lineup replaced for ' + name + '. Its rosters will rebuild when enabled.';
    } catch (error) { $('#lineup-result').textContent = error.message; }
    finally { submit.disabled = false; }
  };
  help($('#channel-form').elements.station.parentElement, 'Optional exact station ID, such as WNBC. Both primary and backup sources must identify it in their name or guide ID. Generic network labels are insufficient; fewer feeds may qualify. Match the station to the guide selected in Plex.', 'Required station ID');
  $('#output-profile').onchange = event => selectProfile(event.target.value, true);
  const f = $('#output-settings');
  f.before(el('p','Roster checks run continuously in passes. Once each eligible stream has had a turn, the next pass begins. Provider pacing and playback priority still apply.'));
  f.replaceChildren();
  const keys = ['roster_target', 'startup_race', 'max_outgoing_streams', 'global_connections', 'provider_connections'];
  const labels = [
    ['Roster refill threshold', 2, 200],
    ['Newest startup candidates', 2, 10],
    ['Maximum outgoing viewer streams', 1, 64],
    ['Total upstream connections', 6, 256],
    ['Connections per provider', 1, 256]
  ];
  keys.forEach((k, i) => field(f, k, labels[i][0], s[k], labels[i][1], labels[i][2]));
  select(f, 'selection_preference', 'Source preference', s.selection_preference, preference);
 const rl=el('label'),ri=el('input');Object.assign(ri,{type:'checkbox',name:'replenish_while_playing',checked:s.replenish_while_playing===true});
 rl.append(ri,document.createTextNode(' Replenish playing channels in the background'));
 help(rl,'Fill vacancies only for channels currently playing. Uses extra bandwidth and upstream connection slots. Routine checks and idle-channel recruitment remain paused during playback.','Live replenishment');f.append(rl);
  autosave(f, async () => {
    const v = {
      ...numeric(f, keys),
      selection_preference: f.elements.selection_preference.value,
      replenish_while_playing: ri.checked
    };
    const result = await patchSettings(v);
    if (result.settings && Number(f.elements.global_connections.value) === v.global_connections) f.elements.global_connections.value = result.settings.global_connections
  });
  bindLogoEditor(refreshLogos);
  // Two new drafts in the same tuner both have an empty channel ID. A reset
  // (Clear, Add, switching tuners or editing another channel) ends the draft.
  let draftGeneration = 0;
  $('#channel-form').onreset = () => { draftGeneration++; };
  $('#channel-form').onsubmit = async e => {
    e.preventDefault();
    const f = e.currentTarget;
    const generation = ++draftGeneration;
    try {
      const id = f.elements.id.value, profileID = f.elements.profile_id.value || operationProfile();
      const created = await api('/api/channels', 'POST', {
        id,
        profile_id: profileID,
        number: f.elements.number.value,
        name: f.elements.name.value,
        region: f.elements.region.value,
        station: f.elements.station.value,
        aliases: f.elements.aliases.value.split('\n').map(s => s.trim()).filter(Boolean),
        enabled: f.elements.enabled.checked
      });
      if (selectedProfile !== profileID) return;
      if (generation === draftGeneration) {
        // Newly saved channels can now receive an upload without closing the editor.
        f.elements.id.value = created.id;
        $('#channel-result').textContent = 'Channel saved.';
      }
      // Even an earlier draft may have been saved. Refresh the list from a
      // snapshot taken after this write, without applying its reply to a new draft.
      await loadChannels({afterSave: true});
      if (generation !== draftGeneration || selectedProfile !== profileID) return;
      const saved = id && channelCards.get(id);
      if (saved) {
        $('#edit-channel').open = false;
        saved.card.querySelector('summary').focus();
        saved.card.scrollIntoView({block:'center'});
        notice('Channel saved.');
      }
    } catch (e) {
      if (generation === draftGeneration) $('#channel-result').textContent = e.message;
    }
  };
  $('#clear-channel').onclick = () => {
    selectProfile(operationProfile(), true)
  };
  $('#output-search').onsubmit=e=>{e.preventDefault();location.hash=channelURL(view().tuner,{q:e.currentTarget.elements.q.value.trim()})};
  for (const [id, reset] of [['clear-all-channels', false], ['reset-preset-channels', true]]) {
    $('#' + id).onclick = async () => {
      try {
        const profileID = operationProfile(), name = profileLabel(profiles, profileID);
        const message = reset
          ? 'Replace channels and rosters in ' + name + ' with its original preset? Custom channel edits in this tuner will be removed.'
          : 'Remove all channels and roster assignments from ' + name + '?';
        if (!await confirmAction(message + ' Other tuners, accounts, streams, and login are kept. No backup is created.')) return;
        await api(profilePath('/api/channels/bulk', profileID), 'POST', {confirmed: true, reset_preset: reset});
        if (selectedProfile === profileID) selectProfile(profileID, true);
        await loadChannels();
        $('#bulk-result').textContent = 'Channel selection updated for ' + name + '.';
      } catch (error) { $('#bulk-result').textContent = error.message; }
    };
  }
  ready = true
}
// Rebuilding after a mutation retains open tuner/channel sections. Periodic
// refreshes update counters in place and do not reset edits or keyboard focus.
function tunerViewKey(scope = view()) {
  return JSON.stringify([scope.tuner, scope.coverage, scope.searching]);
}

function loadChannels({afterSave = false} = {}) {
  const scope = view(), key = tunerViewKey(scope);
  if (!afterSave && loadingProfiles?.key === key) return loadingProfiles.promise;
  const request = {key};
  loadingProfiles = request;
  const current = () => loadingProfiles === request && tunerViewKey() === key;
  const switched = viewKey !== key;
  const content = $('#tuner-view'), status = $('#tuner-load-state');
  if (switched) {
    viewKey = '';
    searchGeneration++;
    content.hidden = true;
    $('#tuners-title').textContent = 'Tuners';
    $('#tuners-back').hidden = !scope.tuner && !scope.coverage;
    status.textContent = scope.tuner ? 'Loading tuner lineup…' : 'Loading tuners…';
    status.hidden = false;
  }
  request.promise = renderProfiles(scope,current).then(() => {
    if (!current()) return;
    viewKey = key;
    content.hidden = false;
    status.hidden = true;
    status.textContent = '';
  }).catch(error => {
    if (!current()) return;
    if (switched) {
      status.textContent = scope.tuner
        ? 'Unable to load this lineup. Retrying shortly.'
        : 'Unable to load tuners. Retrying shortly.';
    }
    throw error;
  }).finally(() => {
    if (loadingProfiles === request) loadingProfiles = null;
  });
  return request.promise;
}

async function renderProfiles(scope,current) {
  refreshGeneration++;
  const openChannels = new Set([...channelCards].filter(([, value]) => value.card.open).map(([id]) => id));
  const [loadedProfiles, loadedPresets, loadedListeners] = await Promise.all([
    api('/api/profiles'), api('/api/presets'), api('/api/listeners')
  ]);
  if (!current()) return;
  const {tuner: requested, coverage, searching} = scope;
  const scoped = requested ? loadedProfiles.filter(p => p.id === requested) :
    coverage ? loadedProfiles.filter(p => p.enabled) : searching ? loadedProfiles : [];
  const [channelLists, savedRosters, guides, monitor] = await Promise.all([
    Promise.all(scoped.map(profile => api(profilePath('/api/channels', profile.id)))),
    Promise.all(scoped.map(profile => api(profilePath('/api/roster', profile.id)))),
    Promise.all(scoped.filter(p => !p.xmltv_disabled).map(profile => api(profilePath('/api/guide',profile.id)))),
    scoped.length ? api('/api/monitor') : null
  ]);
  if (!current()) return;
  applyGuideSnapshot(guides,monitor);
  // Disabled tuners still show saved counts and policy overrides. The default
  // roster summary remains restricted to work eligible for background checks.
  rosterByChannel = new Map(savedRosters.flatMap(r => r.channels).map(r => [r.channel_id,r]));
  profiles = loadedProfiles;
  presets = loadedPresets;
  listeners = loadedListeners;
  $('#tuner-capacity span').textContent = tunerSlotSummary(listeners);
  channels = channelLists.flat();
  logoReadAt = Date.now();
  logoGeneration++;
  const editor = $('#channel-form');
  // Deleted/replaced channels must not remain editable under another tuner.
  // Keep genuine unsaved edits when their original channel still exists.
  if (editor.elements.id.value && !channels.some(channel => channel.id === editor.elements.id.value)) {
    editor.reset();
    editor.elements.id.value = '';
    $('#channel-result').textContent = '';
  }
  if (!profiles.some(profile => profile.id === selectedProfile)) selectedProfile = profiles[0]?.id || '';
  const selector = $('#output-profile');
  selector.replaceChildren();
  for (const profile of profiles) {
    const option = el('option', profile.name);
    option.value = profile.id;
    selector.append(option);
  }
  selector.value = selectedProfile;
  selector.disabled = !profiles.length;
  const active = profiles.find(p => p.id === requested);
  if (active) selectProfile(active.id, selectedProfile !== active.id);
  renderLogoEditor(channels.find(ch => ch.id === editor.elements.id.value));
  $('#output-profile-tools').hidden = !active;
  $('#tuners-title').textContent = active?.name || (coverage ? ({empty:'Empty rosters',partial:'Partial rosters',full:'Full rosters'}[coverage] || 'Channels') : 'Tuners');
  $('#tuners-intro').hidden = !!requested || !!coverage;
  $('#tuner-capacity').hidden = !!requested || !!coverage;
  $('#tuners-back').hidden = !requested && !coverage;
  $('#add-tuners').hidden = !!requested || !!coverage;
  $('#output-search').hidden = !!active;
  $('#output-search a').href = channelURL(requested,{coverage});
  const directory = $('#tuner-directory');
  directory.replaceChildren();
  const toolbar = $('#tuner-toolbar');
  const tabs = toolbar.querySelector('nav');
  toolbar.hidden = !active && !requested && !coverage;
  tabs.hidden = !active;
  tabs.replaceChildren();
  $('#tuner-actions label')?.remove();
  if (active) {
    const label = el('label','Switch tuner');
    const switcher = el('select');
    switcher.append(...profiles.map(profile => Object.assign(el('option',profile.name), {value:profile.id})));
    switcher.value = active.id;
    switcher.onchange = () => { location.hash = channelURL(switcher.value,{tab:routeParams().get('tab')}); };
    label.append(switcher);
    $('#tuner-actions').prepend(label);
    for (const [id,title] of [['lineup','Lineup'],['guide','Guide'],['settings','Tuner settings']]) {
      const item = navLink(title,channelURL(active.id,{tab:id}));
      item.dataset.tunerTab = id;
      tabs.append(item);
    }
  }
  if (!requested && !coverage && !searching) {
    for (const p of profiles) {
      const link = navLink('',channelURL(p.id),'market-link');
      link.append(el('strong',p.name),el('span',p.channel_count+' channels · '+(p.enabled?'Enabled':'Disabled')),el('b','→'));
      directory.append(link);
    }
    directory.append(navLink(listeners.available_slots ? 'Add tuner' : 'View city presets', pageURL('output',{add:1}),'add-market'));
  }
  if (requested && !active) directory.append(el('p','This tuner is no longer available.'));
  if (routeParams().has('add')) $('#add-tuners').open = true;
  $('#channel-form').elements.profile_id.value = selectedProfile;
  const root = $('#output-tuners');
  root.replaceChildren();
  profileCards.clear();
  channelCards.clear();
  for (const profile of scoped) {
    const tuner = el(active ? 'article' : 'details', undefined, 'tuner-card');
    tuner.dataset.profileId = profile.id;
    if (!active) tuner.open = true;
    const head = el(active ? 'header' : 'summary', undefined, 'tuner-card-heading'), state = el('span', profile.enabled ? 'Enabled' : 'Disabled', 'badge');
    state.dataset.profileState = profile.id;
    state.setAttribute('aria-live', 'polite');
    if (profile.enabled) state.classList.add('good');
    const ownChannels = profileChannels(channels, profile.id);
    const toggleLabel = el('label', undefined, 'tuner-toggle'), toggle = el('input');
    Object.assign(toggle, {type: 'checkbox', checked: profile.enabled});
    toggle.setAttribute('aria-label', 'Enable ' + profile.name);
    toggleLabel.append(toggle, document.createTextNode(' Enable'));
    // A checkbox in the always-visible summary operates independently of the
    // disclosure. Keep keyboard and label clicks from bubbling to the summary.
    toggleLabel.addEventListener('click', event => event.stopPropagation());
    toggleLabel.addEventListener('keydown', event => event.stopPropagation());
    help(toggleLabel, 'Disabled tuners keep their channels and rosters. They reject new viewing sessions and pause background recruitment and checks. Existing viewers may finish. Viewer and upstream limits are shared by all tuners.', 'Enable tuner');
    head.append(active ? el('strong','Lineup') : navLink(profile.name,channelURL(profile.id),'market-name'), toggleLabel, state, el('span', ownChannels.length + (ownChannels.length === 1 ? ' channel' : ' channels'), 'muted'));
    tuner.append(head);
    const result = el('p', '', 'save-status');
    result.setAttribute('role', 'status');
    toggle.onchange = async () => {
      const wanted = toggle.checked;
      toggle.disabled = true;
      result.textContent = 'Saving…';
      try {
        await api('/api/profiles/' + encodeURIComponent(profile.id), 'POST', {enabled: wanted});
        profile.enabled = wanted;
        state.textContent = wanted ? 'Enabled' : 'Disabled';
        state.className = 'badge' + (wanted ? ' good' : '');
        renderPresets();
        result.textContent = wanted ? 'Enabled. Available roster places can now be filled.' : 'Disabled. Channels and rosters are kept; existing viewers may finish.';
      } catch (error) {
        toggle.checked = profile.enabled;
        result.textContent = 'Not saved: ' + error.message;
        notice(result.textContent);
      } finally { toggle.disabled = false; }
    };
    tuner.append(result);
    const connect = active && routeParams().has('connect')
      ? (routeParams().get('connect') === 'jellyfin' ? 'Jellyfin' : 'Plex') : '';
    tuner.append(clientConnections(profile,connect));
    const tunerSettings = el(active ? 'section' : 'details',undefined,'tuner-settings');
    tunerSettings.append(el(active ? 'h3' : 'summary','Playback and tuner settings'));
    const guideLabel = el('label');
    const guideToggle = Object.assign(el('input'), {type:'checkbox', checked:!profile.guides_disabled});
    guideLabel.append(guideToggle, ' Maintain programme guides');
    const guideRow = el('div', undefined, 'row');
    const guideHelp = el('span');
    guideRow.append(guideLabel, guideHelp);
    help(guideHelp, 'Turning this off reduces programme-guide downloads, which can use a lot of data. It removes this tuner’s saved listings and disables its XMLTV guide in Jellyfin. Playback and the M3U playlist still work.', 'Maintain programme guides');
    if (!profile.xmltv_disabled) tunerSettings.append(guideRow);
    guideToggle.onchange = async () => {
      guideToggle.disabled = true;
      try {
        const saved = await api('/api/profiles/' + encodeURIComponent(profile.id), 'POST', {guides_disabled: !guideToggle.checked});
        profile.guides_disabled = saved.guides_disabled;
        const connections = tuner.querySelector('.client-connections');
        const selected = connections.querySelector('[aria-expanded="true"]')?.dataset.client;
        connections.replaceWith(clientConnections(profile, selected === 'jellyfin' ? 'Jellyfin' : selected === 'plex' ? 'Plex' : ''));
        result.textContent = 'Programme guide preference saved.';
      } catch (error) {
        guideToggle.checked = !profile.guides_disabled;
        notice(error.message);
      } finally { guideToggle.disabled = false; }
    };
    const resolution = select(tunerSettings, 'preferred_height', 'Preferred playback quality', String(profile.preferred_height || 0),
      [['0','Automatic'], ['720','Prefer 720p'], ['1080','Prefer 1080p'], ['2160','Prefer UHD (4K)']]);
    resolution.onchange = async () => {
      resolution.disabled = true;
      try {
        const height = Number(resolution.value);
        await api('/api/profiles/' + encodeURIComponent(profile.id), 'POST', {preferred_height: height});
        profile.preferred_height = height;
        result.textContent = 'Resolution preference saved.';
      } catch (error) {
        resolution.value = String(profile.preferred_height || 0);
        notice(error.message);
      } finally { resolution.disabled = false; }
    };
    if (profile.timezone) tunerSettings.append(el('small','Tuner time zone · ' + profile.timezone));
    const controls = el('div', undefined, 'row');
    controls.hidden = !active;
    controls.append(button('Add channel', () => {
      selectProfile(profile.id, true);
      $('#edit-channel').open = true;
      $('#edit-channel').scrollIntoView({block: 'nearest'});
      $('#channel-form').elements.number.focus();
    }), button('Lineup tools', () => {
      selectProfile(profile.id, true);
      $('#output-profile-tools').scrollIntoView({block: 'nearest'});
    }));
    tuner.append(controls);
    const list = el('div', undefined, 'tuner-channels');
    if (active) {
      const label = el('label','Find a channel');
      const filter = el('input');
      filter.type='search'; filter.placeholder='Channel name or number';
      filter.value=routeParams().get('filter') || '';
      filter.addEventListener('input',()=>{
        const params=routeParams();
        if(filter.value) params.set('filter',filter.value); else params.delete('filter');
        history.replaceState(null,'',pageURL('output',Object.fromEntries(params)));
        filterChannels().catch(e=>notice(e.message));
      });
      label.append(filter);
      const bar = el('div',undefined,'channel-filters');
      bar.append(label);
      const filters = [['','All channels'],['backup','No backup'],['single','One provider host'],['artwork','Missing logo'],['failed-logo','Logo download issues'],['shared-logo','Shared logos']];
      if (!profile.xmltv_disabled) filters.push(['missing','Missing guide'],['conflict','Conflicting listings']);
      const health = select(bar,'channel_health','Show channels',routeParams().get('health') || '',filters);
      health.onchange = () => {
        const params = routeParams();
        if (health.value) params.set('health',health.value); else params.delete('health');
        history.replaceState(null,'',pageURL('output',Object.fromEntries(params)));
        filterChannels().catch(e=>notice(e.message));
      };
      tuner.append(bar);
    }
    const legend = el('div',undefined,'lineup-legend');
    legend.setAttribute('aria-hidden','true');
    for (const title of ['Channel','Now / next','Sources','Guide coverage']) legend.append(el('span',title));
    list.append(legend);
    for (const channel of ownChannels) {
      const card = channelCard(channel, rosterByChannel.get(channel.id), tuner);
      card.open = openChannels.has(channel.id);
      list.append(card);
    }
    if (!ownChannels.length) list.append(el('p', 'No channels in this tuner. Add one or import a lineup.'));
    tuner.append(list);
    const settings = tunerSettings;
    const nameForm = el('form', undefined, 'settings-grid');
    const nameInput = field(nameForm, 'name', 'Tuner name', profile.name);
    nameInput.maxLength = 100;
    autosave(nameForm, async () => {
      const name = nameInput.value.trim();
      await api('/api/profiles/' + encodeURIComponent(profile.id), 'POST', {name});
      profile.name = name;
      if(active) $('#tuners-title').textContent=name; else head.querySelector('.market-name').textContent=name;
      toggle.setAttribute('aria-label', 'Enable ' + name);
      const option = [...selector.options].find(option => option.value === profile.id);
      if (option) option.textContent = name;
      updateToolScope();
    });
    settings.append(nameForm, el('p', 'Removing this tuner deletes its channels and rosters. Re-adding its preset creates a new device that must be set up again in Plex.', 'muted'));
    const remove = button('Remove tuner', async () => {
      if (!await confirmAction('Remove ' + profile.name + ' and its channels and rosters? Other tuners and shared accounts are kept. Re-adding creates a new Plex device. No backup is created.')) return;
      await api('/api/profiles/' + encodeURIComponent(profile.id), 'DELETE', {confirmed: true});
      await loadChannels();
    });
    remove.className = 'danger';
    settings.append(remove);
    const stationSettings = profile.xmltv_disabled
      ? el('p', 'XMLTV is turned off in Settings → Guides.', 'muted')
      : guideSettings(profile,()=>refresh(true), !!active);
    tuner.append(stationSettings,settings);
    stationSettings.dataset.tunerView = 'guide';
    settings.dataset.tunerView = 'settings';
    controls.dataset.tunerView = 'lineup';
    for (const row of tuner.querySelectorAll('.channel-filters,.tuner-channels')) row.dataset.tunerView = 'channels';
    profileCards.set(profile.id, tuner);
    root.append(tuner);
  }
  if (!profiles.length) root.append(el('p', 'No tuners configured. Add a preset below to begin.'));
  renderPresets();
  updateToolScope();
  applyTunerTab(requested);
  searchSignature = null;
  await filterChannels();
}
function renderPresets() {
  const root = $('#output-presets');
  root.replaceChildren();
  for (const preset of presets) {
    const id = preset.preset_id || preset.id;
    const added = profiles.find(profile => profile.preset_id === id);
    const row = el('article', undefined, 'preset-card');
    row.append(el('h3', preset.name), el('p', preset.channels + (preset.channels === 1 ? ' editable channel' : ' editable channels')), el('p', preset.guide_location || '', 'muted'));
    if (added) row.append(el('p', 'Already added · ' + (added.enabled ? 'enabled' : 'disabled'), 'muted'));
    else {
      const add = button('Add ' + preset.name, async () => {
        await api('/api/profiles', 'POST', {preset_id: id});
        await loadChannels();
      });
      add.disabled = listeners.available_slots === 0;
      row.append(add);
    }
    root.append(row);
  }
}
function selectProfile(profileID, clearEditor = false) {
  if (!profiles.some(profile => profile.id === profileID)) return;
  selectedProfile = profileID;
  $('#output-profile').value = profileID;
  if (clearEditor) {
    const form = $('#channel-form');
    form.reset();
    form.elements.id.value = '';
    renderLogoEditor();
    form.elements.region.value = profiles.find(profile => profile.id === profileID).country || '';
    $('#channel-result').textContent = '';
  }
  $('#channel-form').elements.profile_id.value = profileID;
  updateToolScope();
}
function updateToolScope() {
  const profile = profiles.find(profile => profile.id === selectedProfile);
  $('#output-profile-scope').textContent = profile ? 'These tools affect ' + profile.name + ' only.' : 'Choose a tuner first.';
  $('#reset-preset-channels').disabled = !profile?.preset_id;
}
function editChannel(ch) {
  const f = $('#channel-form');
  if (f.elements.id.value !== ch.id || selectedProfile !== ch.profile_id) {
    selectProfile(ch.profile_id, true);
    for (const k of ['id', 'number', 'name', 'region', 'station']) f.elements[k].value = ch[k] || '';
    f.elements.aliases.value = (ch.aliases || []).join('\n');
    f.elements.enabled.checked = ch.enabled;
    renderLogoEditor(ch);
  }
  $('#edit-channel').open = true;
  f.elements.number.focus({preventScroll:true});
  $('#edit-channel').scrollIntoView({
    block: 'nearest'
  })
}
function channelCard(ch, r, parent) {
    const card = el('details', undefined, 'card'),
      head = el('summary');
    card.dataset.channelId = ch.id;
    const identity = el('span',undefined,'channel-identity');
    const label = el('span');
    label.append(el('small',ch.number),el('strong',ch.name));
    if (!ch.enabled) label.append(el('small','Disabled','warning-text'));
    identity.append(label);
    showLogo(identity, ch);
    const programmes = el('span',undefined,'programme-cell');
    const now = el('span'), next = el('small');
    programmes.append(now,next);
    const health = el('span',undefined,'feed-cell'), count = el('span'), standby = el('small');
    count.dataset.channelCount = ch.id;
    const warning = el('small',providerWarning(ch,r),'warning-text');
    warning.hidden = !warning.textContent;
    health.append(count,standby,warning);
    paintRoster(count,r);
    const guide = el('small',undefined,'guide-cell');
    const disabled = profiles.find(p => p.id === ch.profile_id)?.xmltv_disabled;
    const cells = {now,next,guide,disabled};
    paintChannelGuide(cells,guideByChannel.get(ch.id));
    standby.textContent = standbyLabel(r,liveByChannel.get(ch.id));
    head.append(identity,programmes,health,guide);
    card.append(head);
    const list = el('div');
    const artwork = el('small',artworkLabel(ch),'muted');
    channelCards.set(ch.id, {card,list,ch,parent,cells,standby,identity,warning,artwork});
    let built = false;
    card.addEventListener('toggle', () => {
      if (!card.open) return;
      if (!built) { buildBody(); built = true; }
      entries(ch,list).catch(e => notice(e.message));
    });
    return card;
    function buildBody() {
      const controls = el('div', undefined, 'row');
      controls.append(button('Refresh sources', () => entries(ch, list)), button('Edit channel', () => {
        if (view().tuner !== ch.profile_id || routeParams().get('tab') === 'guide') {
          location.hash = channelURL(ch.profile_id,{edit:ch.id});
          return;
        }
        editChannel(ch);
      }), button('Remove channel', async () => {
        if (await confirmAction('Remove ' + ch.name + ' from ' + profileLabel(profiles, ch.profile_id) + '?')) {
          await api('/api/channels/' + encodeURIComponent(ch.id), 'DELETE');
          if ($('#channel-form').elements.id.value === ch.id) selectProfile(ch.profile_id, true);
          await loadChannels()
        }
      }));
      const liveSummary = el('div', undefined, 'roster-live');
      liveSummary.dataset.rosterLive = ch.id;
      paintLiveRoles(liveSummary, liveByChannel.get(ch.id));
      card.append(liveSummary);
      if (!disabled) card.append(guideInspector(ch,()=>refresh(true)));
      card.append(artwork,controls);
      const custom = el('details');
      custom.append(el('summary', 'Channel policy overrides'));
      const f = el('form', undefined, 'settings-grid'),
        o = r?.override || {};
      field(f, 'target', 'Roster refill threshold (0 inherits default)', o.target || 0, 0, 200);
      field(f, 'race', 'Startup candidates (0 inherits default)', o.race || 0, 0, 10);
      for (const key of ['target', 'race']) {
        const n = f.elements[key];
        n.addEventListener('input', () => n.setCustomValidity(Number(n.value) === 1 ? 'Use 0 to inherit, or 2 or more.' : ''))
      }
      select(f, 'preference', 'Source preference', o.preference || '', [
        ['', 'Use output default'], ...preference
      ]);
      autosave(f, () => api(`/api/roster/${encodeURIComponent(ch.id)}/policy`, 'POST', {
        ...numeric(f, ['target', 'race']),
        preference: f.elements.preference.value
      }));
      custom.append(f);
      card.append(custom);
      card.append(list);
    }
}
const entryLoads = new WeakMap();
function entries(ch, root) {
  if(entryLoads.has(root))return entryLoads.get(root);
  const load=renderEntries(ch,root).finally(()=>entryLoads.delete(root));
  entryLoads.set(root,load);return load;
}
async function renderEntries(ch, root) {
  const [rows, events] = await Promise.all([api('/api/roster/' + encodeURIComponent(ch.id)), api('/api/events')]);
  root.replaceChildren(el('h3', 'Recent verified streams'));
  for (const r of rows) {
    const row = el('div', undefined, 'roster-row');
    row.append(el('strong', r.name), linkedText(`${r.provider} · account #${r.account_id} · stream #${r.stream_id}`), el('small', `Verified ${date(r.verified)} · checked in continuous passes · ${r.codec||'codec pending'}${r.height?' / '+r.height+'p':''}`), button('Exclude from this channel', async () => {
      await api('/api/mappings', 'POST', {
        channel_id: ch.id,
        stream_id: r.stream_id,
        enabled: false
      });
      await entries(ch, root)
    }));
    row.dataset.streamId=r.stream_id;
    if(searchMatches.has(r.stream_id))row.classList.add('search-match');
    root.append(row)
  }
  if (!rows.length) root.append(el('p', 'No verified streams yet. Queued candidates will be auditioned as capacity permits.'));
  const excluded = el('details');
  excluded.append(el('summary', 'Excluded streams · restore a source'));
  excluded.addEventListener('toggle', async () => {
    if (!excluded.open) return;
    try {
      const rows = await api('/api/channels/' + encodeURIComponent(ch.id) + '/excluded');
      const body = el('div');
      for (const r of rows) {
        if (r.state === 'retired') continue;
        const row = el('div', undefined, 'roster-row');
        row.append(el('strong', r.name), linkedText(r.provider + ' · account #' + r.account_id + ' · stream #' + r.id), button('Restore source', async () => {
          await api('/api/mappings', 'POST', {
            channel_id: ch.id,
            stream_id: r.stream_id,
            enabled: true
          });
          await entries(ch, root)
        }));
        body.append(row)
      }
      if (!rows.length) body.append(el('p', 'No manually excluded streams.'));
      while (excluded.children.length > 1) excluded.lastChild.remove();
      excluded.append(body)
    } catch (e) {
      notice(e.message)
    }
  });
  root.append(excluded);
  const changes = events.filter(e => e.channel_id === ch.id && ['failover', 'roster_removed', 'roster_added', 'roster_rebuild', 'roster_restored'].includes(e.kind)).slice(0, 8);
  if (changes.length) {
    root.append(el('h3', 'Recent source changes'));
    for (const e of changes) root.append(linkedText(date(e.happened) + ' · ' + e.kind.replaceAll('_', ' ') + ' · ' + e.reason + (e.stream_id?' · stream #'+e.stream_id:'')))
  }
}
// Logos arrive in the background. Update only changed images, retaining open
// guide comparisons, search terms and edits to the channel itself.
let logoReadAt = 0, logoGeneration = 0;
async function refreshLogos() {
  const ticket = ++logoGeneration;
  const tuner = view().tuner;
  const fresh = await api(tuner ? profilePath('/api/channels', tuner) : '/api/channels');
  if (ticket !== logoGeneration) return;
  logoReadAt = Date.now();
  for (const ch of fresh) {
    const row = channelCards.get(ch.id);
    if (!row || row.ch.profile_id !== ch.profile_id) continue;
    row.ch.catalogue_hosts = ch.catalogue_hosts;
    row.ch.artwork = ch.artwork;
    row.ch.logo_source = ch.logo_source;
    row.ch.logo_shared = ch.logo_shared;
    row.artwork.textContent = artworkLabel(ch);
    if (row.ch.logo_revision === ch.logo_revision && row.ch.logo_custom === ch.logo_custom) {
      if ($('#channel-form').elements.id.value === ch.id) $('#logo-source').textContent = artworkLabel(ch);
      continue;
    }
    row.ch.logo_revision = ch.logo_revision;
    row.ch.logo_custom = ch.logo_custom;
    showLogo(row.identity, ch);
    if ($('#channel-form').elements.id.value === ch.id) renderLogoEditor(ch);
  }
}

export async function refresh(forceGuide = false) {
  if (viewKey !== tunerViewKey() || loadingProfiles) {
    await loadChannels();
    return;
  }
  const ticket = ++refreshGeneration;
  if (forceGuide) guideReadAt = 0;
  const {tuner, coverage} = view();
  if (listeners && !tuner && !coverage) {
    const current = await api('/api/listeners');
    if (current.available_slots !== listeners.available_slots) await loadChannels();
  }
  const shown = profiles.filter(p=>profileCards.has(p.id));
  if (!shown.length) return;
  // A slow artwork refresh must not block health and guide updates.
  if (channelCards.size && Date.now() - logoReadAt >= 30000) {
    logoReadAt = Date.now();
    refreshLogos().catch(error => notice(error.message));
  }
  const [saved,guides,monitor] = await Promise.all([
    Promise.all(shown.map(p=>api(profilePath('/api/roster',p.id)))),
    (forceGuide || Date.now() - guideReadAt >= 30000) ? Promise.all(shown.filter(p => !p.xmltv_disabled).map(p=>api(profilePath('/api/guide',p.id)))) : null,
    api('/api/monitor')
  ]);
  if (ticket !== refreshGeneration || shown.some(p=>!profileCards.has(p.id))) return;
  applyGuideSnapshot(guides,monitor);
  rosterByChannel = new Map(saved.flatMap(r=>r.channels || []).map(r=>[r.channel_id,r]));
  for (const [id,row] of channelCards) {
    const r = rosterByChannel.get(id);
    paintRoster(row.card.querySelector('[data-channel-count]'),r);
    paintChannelGuide(row.cells,guideByChannel.get(id));
    row.standby.textContent = standbyLabel(r,liveByChannel.get(id));
    row.warning.textContent = providerWarning(row.ch,r);
    row.warning.hidden = !row.warning.textContent;
    const roles = row.card.querySelector('[data-roster-live]');
    if (roles) paintLiveRoles(roles, liveByChannel.get(id));
  }
  if (view().coverage || routeParams().get('q') || routeParams().get('health')) await filterChannels();
}

function paintLiveRoles(root, live) {
  const content = [live?.primary && 'Primary account #' + live.primary,
    live?.ghost && 'Backup account #' + live.ghost].filter(Boolean).join(' · ');
  if (root.dataset.roles === content) return;
  root.dataset.roles = content;
  root.replaceChildren(...(content ? [linkedText(content)] : []));
  root.hidden = !content;
}

function paintRoster(node, roster) {
  const n = roster?.count || 0;
  node.classList.add('roster-fraction');
  node.textContent = roster ? n + '/' + roster.policy.target : '—';
  node.title = roster ? n + '/' + roster.policy.target + ' verified across ' + roster.providers
    + ' providers · ' + (roster.last_verified ? 'last checked ' + date(roster.last_verified) : 'awaiting verification')
    : 'No verified feeds';
}

function applyTunerTab(tuner) {
  const tabName = routeParams().get('tab');
  const tab = ['guide','settings'].includes(tabName) ? tabName : 'lineup';
  $('#output-profile-tools').hidden = !profileCards.has(tuner) || tab !== 'lineup';
  if (!tuner) return;
  for (const item of document.querySelectorAll('[data-tuner-tab]')) {
    item.setAttribute('aria-current', item.dataset.tunerTab === tab ? 'page' : 'false');
  }
  for (const node of document.querySelectorAll('[data-tuner-view]')) {
    const section = node.dataset.tunerView;
    const wasHidden = node.hidden;
    node.hidden = !!tuner && section !== tab && !(section === 'channels' && (tab === 'lineup' || tab === 'guide'));
    if (section === 'guide' && tab === 'guide' && (wasHidden || !node.dataset.loaded)) {
      node.dataset.loaded = 'true';
      node.dispatchEvent(new Event('guide:shown'));
    }
  }
}

// Search only saved metadata; displaying results never opens an upstream feed.
export async function route() {
  const scope = view(), key = tunerViewKey(scope), tuner = scope.tuner;
  if (viewKey !== key || loadingProfiles) await loadChannels();
  if (tunerViewKey() !== key) return;
  applyTunerTab(tuner);
  await filterChannels();
  if (tuner && routeParams().has('connect')) {
    const client = routeParams().get('connect') === 'jellyfin' ? 'jellyfin' : 'plex';
    const control = profileCards.get(tuner)?.querySelector('[data-client="' + client + '"]');
    if (control?.getAttribute('aria-expanded') === 'false') control.click();
  }
  if(routeParams().has('add')) { $('#add-tuners').open=true; $('#add-tuners').scrollIntoView(); }

  const selected = channelCards.get(routeParams().get('channel'));
  if (selected && selected.ch.profile_id === tuner) {
    selected.card.open = true;
    selected.card.scrollIntoView({block:'nearest'});
  }
  const row = channelCards.get(routeParams().get('edit'));
  if (row && row.ch.profile_id === tuner) {
    row.card.open = true;
    editChannel(row.ch);
  }
}
async function filterChannels() {
 const generation=++searchGeneration, params=routeParams(), q=params.get('q')||'';
 if(q!==searchQuery)$('#output-search').elements.q.value=q;
 searchQuery=q;
 const root=$('#output-search-results');
 if(!q){
  searchSignature=null;searchMatches=new Set();root.replaceChildren();
  const coverage=params.get('coverage') || '';
  const query=params.get('filter') || '';
  const term=query.trim().toLowerCase();
  let health=params.get('health') || '';
  if (profiles[0]?.xmltv_disabled && ['missing','conflict'].includes(health)) health = '';
  // The filters stay mounted when tabs or browser history change the URL.
  const controls=profileCards.get(params.get('tuner'))?.querySelector('.channel-filters');
  if (controls) {
    const input=controls.querySelector('input[type=search]');
    const select=controls.querySelector('select[name=channel_health]');
    if (input.value !== query) input.value=query;
    if (select.value !== health) select.value=health;
  }
  for(const {card,ch} of channelCards.values()){
    const r=rosterByChannel.get(ch.id);
    card.hidden=!!health && (!ch.enabled || !matchesChannelFilter(health,guideByChannel.get(ch.id),r,liveByChannel.get(ch.id),ch)) || (term && !(ch.number+' '+ch.name).toLowerCase().includes(term)) || !!coverage && (!ch.enabled || !r || coverage!==(r.count===0?'empty':r.count>=r.policy.target?'full':'partial'));
    card.classList.remove('search-match');
  }
  for(const card of profileCards.values())card.hidden=!!coverage && !card.querySelector('.tuner-channels > details:not([hidden])');
  if((coverage || query || health) && ![...channelCards.values()].some(v=>!v.card.hidden))root.append(el('p','No channels in this group.'));
  return;
 }
 const v=await api('/api/output/search?q='+encodeURIComponent(q));
 if(generation!==searchGeneration)return;
 const signature=JSON.stringify([q,v]);if(signature===searchSignature)return;searchSignature=signature;
 root.replaceChildren();
 const visible=new Set(v.channels.filter(id=>channelCards.has(id)));searchMatches=new Set(v.streams.map(s=>s.stream_id));
 if(v.exact_kind&&!v.exists){root.append(el('p',`This ${v.exact_kind} has been removed or is unavailable.`));}
 else if(!visible.size&&!v.streams.length)root.append(el('p','No matching channels or streams.'));
 else root.append(el('p',`${visible.size} matching channels · ${v.streams.length}${v.truncated?'+':''} matching streams${v.truncated?' — narrow the search for more precise results':''}`));
 for(const [id,card] of profileCards)card.hidden=!channels.some(channel=>channel.profile_id===id&&visible.has(channel.id));
 for(const [id,{card,list,ch,parent}] of channelCards){
  card.hidden=!visible.has(id);
  if(!card.hidden){card.classList.add('search-match');if(visible.size<=5){parent.open=true;card.open=true;await entries(ch,list);if(generation!==searchGeneration)return}}
 }
 for(const s of v.streams.filter(s=>!view().tuner || s.channels.some(id=>channelCards.has(id)))){
  const row=el('article',undefined,'roster-row search-result');row.dataset.searchStreamId=s.stream_id;
  row.append(el('strong',s.name),linkedText(`${s.provider} · account #${s.account_id} · stream #${s.stream_id}`),el('small',s.in_roster?'Verified roster member':`Outside current rosters · ${s.state}`));
  for(const id of s.channels){const target=channelCards.get(id);if(!target)continue;row.append(button('Show '+profileLabel(profiles,target.ch.profile_id)+' · '+target.ch.name,async()=>{target.parent.hidden=false;target.parent.open=true;target.card.hidden=false;target.card.open=true;await entries(target.ch,target.list);target.card.scrollIntoView({block:'start'})}))}
  root.append(row);
 }
}
