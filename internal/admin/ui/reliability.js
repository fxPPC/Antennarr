// A catalogue host is a potential source. The verified roster is separate,
// and even two verified hosts may share an upstream.
export function providerWarning(channel, roster) {
  if (!channel?.enabled) return '';
  if (channel.catalogue_hosts === 1) return 'One catalogue host';
  return roster?.providers === 1 ? 'One verified host' : '';
}

export function deliverySummary(live, connections = []) {
  const parts = [];
  if (live?.recovery) {
    if (live.last_issue && live.last_issue !== live.recovery) parts.push(live.last_issue);
    if (live.source_retry_ms > 0) parts.push('Next source check in ' + (Math.ceil(live.source_retry_ms / 100) / 10) + ' s');
    if (live.retry_seconds > 0) parts.push('Output retry in ' + live.retry_seconds + ' s');
  }
  if (live?.last_output_age_ms >= 0) parts.push('Last output ' + live.last_output_age_ms + ' ms ago');
  for (const c of connections) {
    const sent = c.last_flush_age_ms < 0 ? 'waiting for first data' : 'last sent ' + c.last_flush_age_ms + ' ms ago';
    const fields = ['Viewer #' + c.viewer_id, sent];
    if (c.max_flush_gap_ms > 0) fields.push('longest gap ' + c.max_flush_gap_ms + ' ms');
    if (c.queued_bytes > 0) fields.push(Math.ceil(c.queued_bytes / 1024) + ' KiB queued');
    if (c.admission_wait_ms > 0) fields.push('waited ' + c.admission_wait_ms + ' ms to reconnect');
    parts.push(fields.join(' · '));
  }
  return parts.join('\n');
}

export function viewerEventRow(e, name) {
  const time = e.at.replace('T', ' ').slice(0, 19);
  const reason = [e.reason, e.stream_reason].filter(Boolean).join(' · ').replaceAll('_', ' ');
  const viewer = e.viewer_id ? '#' + e.viewer_id : '—';
  if (e.kind === 'rejected') {
    return [time, name || e.channel_id, viewer, 'Refused · ' + reason, 'Waited ' + e.admission_wait_ms + ' ms'];
  }
  const delivery = e.last_flush_age_ms < 0 ? 'No data sent'
    : 'Longest gap ' + e.max_flush_gap_ms + ' ms · Last sent ' + e.last_flush_age_ms + ' ms before close';
  return [time, name || e.channel_id, viewer, reason, delivery];
}
