import * as overview from './overview.js';
import {$, api, compactNumber, countdown, date, el} from './core.js';
import {linkedText, pageURL} from './navigation.js';

export async function init() {
  overview.bind();
}

const age = t => t ? date(t) : 'No saved result yet';
const stat = (root, value, label, cls = '', group = '') => {
  const box = el(group?'a':'article', undefined, 'status-metric ' + cls);
  if(group) box.href=pageURL('output',{coverage:group});
  box.append(el('strong', value == null ? '…' : compactNumber(value)), el('span', label)); root.append(box)
};
function taskLabel(j) {
 let text=j.message;
 for(const [kind,id] of [['account',j.account_id],['stream',j.stream_id]])if(id&&!text.toLowerCase().includes(kind+' #'+id))text+=' · '+kind+' #'+id;
 if(j.failure_kind)text+=' · '+[j.phase,j.failure_kind.replaceAll('_',' '),j.http_status?'HTTP '+j.http_status:''].filter(Boolean).join(' · ');
 return text;
}
export function verificationSummary(c) {
  if (!c.verified || !c.overdue_after_seconds) return '';
  const duration = s => s >= 3600 ? Math.floor(s / 3600) + ' h' : s >= 60 ? Math.floor(s / 60) + ' min' : s + ' s';
  const parts = [];
  if (c.oldest_verification_age_seconds != null) {
    parts.push(`Oldest verification ${duration(c.oldest_verification_age_seconds)} ago`);
    if (c.overdue) parts.push(`${c.overdue.toLocaleString()} roster ${c.overdue === 1 ? 'place' : 'places'} last verified at least ${duration(c.overdue_after_seconds)} ago`);
  }
  if (c.unknown_verification) parts.push(`${c.unknown_verification.toLocaleString()} with unknown verification time`);
  return parts.join(' · ');
}

export async function refresh() {
  const snapshot = await api('/api/monitor');
  const { playback: status, live: liveData, work, checker, database: db } = snapshot;
  const c = db.coverage, q = db.queue, p = db.progress;
  const need = c.vacancies ?? Math.max(0, c.target - c.verified);
  const protectedChannels = new Set((liveData || []).filter(row => row.standby === 'receiving').map(row => row.channel_id));
  const unprotected = (status.outgoing_streams || []).filter(out => !protectedChannels.has(out.channel_id)).length;
  const tasks = $('#current-work'); tasks.replaceChildren();
  const labels = { checks_waiting: 'Remaining roster checks are waiting for provider retry windows or connection slots.', paused: 'Checks paused for an administration operation.', playback_priority: 'Background media checks yield to playback.', probe_cooldown: 'Waiting for the global media-check interval.', rosters_full: 'Rosters full; recruitment paused.', waiting_candidates: 'Waiting for eligible candidates or provider cooldowns.', selecting: 'Selecting the next eligible task.', checking: 'Checking a stream.', discovering: 'Checking an account and its channel catalogue.' };
  for (const j of work.active || []) tasks.append(linkedText(taskLabel(j)));
  tasks.append(el('p', checker.state==='scans_off' ? 'Background scans are off. Manage scans in Settings.' : status.viewers ? (checker.mode==='live_replenishment'?'Playing-channel replenishment enabled; routine checks remain paused.':labels.playback_priority) : labels[checker.state] || 'Checker starting.'));
  if (checker.next && !status.viewers) tasks.append(el('small', 'Next eligible check ' + countdown(checker.next)));
  tasks.append(el('small', 'Last saved media result: ' + age(p.last_check)), el('small', 'Last successful media result: ' + age(p.last_success)), el('small', 'Last channel discovery: ' + age(p.last_discovery)), el('small','Last account access check: '+age(p.last_access)));
  const recruitment = $('#recruitment'), queueExpanded = recruitment.querySelector('details')?.open || false; recruitment.replaceChildren();
  recruitment.append(el('h3', `${compactNumber(c.verified)} / ${compactNumber(c.target)} verified roster places`), el('p', `${compactNumber(need)} vacancies · ${db.check_pass?.remaining || 0} streams left in this check pass`));
  const freshness = verificationSummary(c);
  if (freshness) recruitment.append(el('p', freshness));
  recruitment.append(el('p', `Past hour: ${compactNumber(p.successful)} successful media results · ${compactNumber(p.failed)} failed results · ${compactNumber(p.added)} roster additions · ${compactNumber(p.removed)} removals`));
  const stages = el('div', undefined, 'status-metrics');
  stat(stages, db.collected ? q.access : null, 'Awaiting access check'); stat(stages, db.collected ? q.discovery : null, 'Awaiting channel discovery'); stat(stages, db.collected ? q.available : null, 'Examined reserve accounts'); stat(stages, db.collected ? q.resting : null, 'Accounts on provider cooldown'); stat(stages, db.collected ? q.capacity_wait : null, 'Accounts waiting for a free connection'); stat(stages, db.collected ? q.in_rosters : null, 'Accounts supplying rosters');
  const details = el('details'); details.open = queueExpanded; details.append(el('summary', 'Account stages and queued streams'), stages, el('p', `${compactNumber(q.streams)} known streams waiting outside rosters. Streams and accounts are different units; each eligible account appears in exactly one stage. Accounts can supply several channels.`)); recruitment.append(details);
  const attention = $('#needs-attention'); attention.replaceChildren();
 if(snapshot.database_error)attention.append(el('p',snapshot.database_error,'warning-text'));
  if (unprotected) attention.append(el('p', `${unprotected} active channel${unprotected === 1 ? '' : 's'} without a confirmed receiving backup.`, 'warning-text'));
  const queued=q.access+q.discovery+q.available+q.resting+q.capacity_wait;
  if (need && !queued && !db.eligible_media && !db.eligible_discovery) attention.append(el('p','New account lists are needed: channel rosters have vacancies and no accounts are waiting in the input queue.','warning-text'));
  else if (need && queued<10) attention.append(el('p',`Input queue is low: ${queued} accounts remain for ${compactNumber(need)} roster vacancies. Consider importing more authorised lists.`,'warning-text'));
  else if (c.empty && !db.eligible_media && !db.eligible_discovery && !q.resting && !q.capacity_wait) attention.append(el('p','No eligible sources currently match the empty channels. Import more accounts or review channel aliases, exclusions, country, and UHD settings.','warning-text'));
  if (db.collected && !c.total) attention.append(el('p','No enabled channels. In Tuners, enable a tuner and its channels, or add a city preset.','warning-text'));
  if (q.resting && need) attention.append(el('p', `${q.resting.toLocaleString()} reserve ${q.resting === 1 ? 'account is' : 'accounts are'} on cooldown across ${q.resting_providers.toLocaleString()} ${q.resting_providers === 1 ? 'provider' : 'providers'}. Earliest expiry ${date(q.next_provider_retry_ms / 1000)}.`));
  const pass=db.check_pass || {};
  if (pass.generation && c.total) recruitment.append(el('p',`Check pass ${compactNumber(pass.generation)}: ${compactNumber(pass.checked)} / ${compactNumber(pass.total)} unique streams checked · ${compactNumber(pass.remaining)} pending · ${compactNumber(pass.deferred||0)} temporarily deferred · ${compactNumber(pass.released)} released for replacement.`));
  if (pass.last_seconds) recruitment.append(el('small',`Previous pass took ${pass.last_seconds<60 ? pass.last_seconds+' seconds' : (pass.last_seconds/60).toFixed(1)+' minutes'}: ${pass.last_checked} checked, ${pass.last_released} released for replacement.`));
  if (c.empty) attention.append(el('p', `${c.empty} channels have no verified source yet.`, 'warning-text'));
  if (checker.last_error) attention.append(el('p', checker.last_error + ' failed at ' + date(checker.error_at) + '. Check the application logs and Settings → Login & backups.', 'warning-text'));
  const completedChecks=(work.recent||[]).filter(j=>['stream_check','account_check','account_discovery'].includes(j.kind)).map(j=>j.finished||0);
  const lastResult = Math.max(p.last_check, p.last_discovery,p.last_access||0,...completedChecks);
  if(checker.state==='checks_waiting' && pass.remaining)attention.append(el('p',`${compactNumber(pass.remaining)} pending checks are waiting for providers.${checker.next?' Earliest retry '+countdown(checker.next)+'.':''}`));
  if (!status.viewers && (db.eligible_media || (need>0 && db.eligible_discovery>0)) && lastResult && snapshot.collected - lastResult > 3600 && !['paused','scans_off'].includes(checker.state)) attention.append(el('p', 'Eligible work remains, but no media result or catalogue discovery has been saved for over an hour. The checker needs investigation.', 'warning-text'));
  if (!attention.childNodes.length) attention.append(el('p', 'No additional operational warnings.'));
  const next = $('#upcoming'); next.replaceChildren();
  if (need) next.append(el('article', `${compactNumber(need)} roster vacancies. ${compactNumber(db.eligible_discovery)} accounts eligible for initial discovery now. Media auditions retain global and provider pacing.`, 'schedule-card'));
  if (db.next_discovery / 1000 > snapshot.collected) next.append(el('article', 'Earliest initial-discovery provider slot ' + countdown(db.next_discovery / 1000), 'schedule-card'));
  if (!next.childNodes.length) next.append(el('p', !db.collected ? 'Loading catalogue statistics…' : c.total ? 'Rosters are full; continuous check passes continue.' : 'Enable a tuner with channels in Tuners to begin recruitment.'));
  await overview.refresh(snapshot);
}
