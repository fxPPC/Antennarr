import {$, api, el, date} from './core.js';

export function logoPath(channel, revision) {
  if (!channel?.profile_id || !channel.id) throw new Error('Choose a saved channel first.');
  const query = new URLSearchParams({profile_id:channel.profile_id, id:channel.id});
  if (revision) query.set('v', revision);
  return '/api/channel-logo?' + query;
}

// Use only local, revisioned images. The visible channel name remains the
// accessible label and survives a cache miss or a failed image request.
export function showLogo(container, channel) {
  container.querySelector('.channel-logo')?.remove();
  if (!channel?.logo_revision) return;
  const image = el('img', undefined, 'channel-logo');
  image.alt = '';
  image.loading = 'lazy';
  image.decoding = 'async';
  image.onerror = () => image.remove();
  image.src = logoPath(channel, channel.logo_revision);
  container.prepend(image);
}

export function artworkLabel(channel) {
  if (channel.logo_custom) return 'Custom logo';
  const source = channel.logo_revision
    ? ({guide:'Guide logo',stream:'Provider logo'}[channel.logo_source] || 'Automatic logo') : '';
  const art = channel.artwork || {};
  const issue = {not_found:'Image not found', invalid_image:'Invalid image', oversize:'Image too large',
    rate_limit:'Provider rate limit', network:'Could not reach provider', http:'Provider refused image'}[art.issue];
  const retry = art.retry_at > Date.now()/1000 ? 'Retry after ' + date(art.retry_at) : 'Awaiting retry';
  const status = {
    pending:'Awaiting first logo check', missing:'No logo link found', disabled:'Automatic checks disabled',
    queued:issue ? 'Trying another link next' : 'Logo queued', retry
  }[art.state];
  const options = art.choices > 1 ? art.choices + ' links' : '';
  const shared = channel.logo_shared > 1 ? 'Same image on ' + channel.logo_shared + ' channels' : '';
  return [source, issue, status, options, shared].filter(Boolean).join(' · ') || 'No automatic logo available';
}

export function renderLogoEditor(channel) {
  $('#logo-hint').hidden = !!channel;
  $('#logo-editor').hidden = !channel;
  $('#logo-result').textContent = '';
  showLogo($('#logo-preview'), channel);
  if (!channel) return;
  $('#logo-channel').textContent = '· ' + channel.name;
  $('#logo-source').textContent = artworkLabel(channel);
  $('#logo-upload').textContent = channel.logo_revision ? 'Replace logo' : 'Upload logo';
  $('#logo-reset').hidden = !channel.logo_custom;
}

export function bindLogoEditor(refreshLogos) {
  const fields = $('#channel-form').elements;
  const editor = $('#logo-editor'), result = $('#logo-result'), file = $('#logo-file');
  const upload = $('#logo-upload');
  upload.onclick = () => file.click();
  file.onchange = () => {
    const selected = file.files[0];
    file.value = '';
    if (selected) return save(selected);
  };
  $('#logo-reset').onclick = () => save();

  async function save(image) {
    const id = fields.id.value, profile_id = fields.profile_id.value;
    const current = () => fields.id.value === id && fields.profile_id.value === profile_id;
    if (image && (!image.size || image.size > 2 * 1024 * 1024)) {
      result.textContent = 'Choose a PNG, JPEG, or WebP up to 2 MiB.';
      return;
    }
    editor.disabled = true;
    result.textContent = image ? 'Uploading logo…' : 'Restoring automatic selection…';
    let saved = false;
    try {
      await api(logoPath({id, profile_id}), image ? 'POST' : 'DELETE', image);
      saved = true;
      await refreshLogos();
      if (current()) result.textContent = image ? 'Custom logo saved.' : 'Automatic logo selection restored.';
    } catch (error) {
      if (current()) result.textContent = saved ? 'Logo settings saved. Reload the lineup to see the change.' : error.message;
    } finally {
      editor.disabled = false;
      if (current() && document.activeElement === document.body) upload.focus();
    }
  }
}
