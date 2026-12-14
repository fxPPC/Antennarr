import {$, api, el} from './core.js';

const endpoint = '/api/autofeed';
let state = {module:null, enabled:false};
let busy = false;
let revision = 0;

function message(text) {
  const result = $('#autofeed-result');
  result.textContent = text;
  result.hidden = !text;
}

function render(view) {
  state = view;
  const module = view.module;
  $('#autofeed-installed').hidden = !module;
  $('#autofeed-upload').textContent = module ? 'Replace Autofeed Module' : 'Upload Autofeed Module';
  $('#autofeed-enabled').checked = !!view.enabled;
  $('#autofeed-enabled').disabled = busy || !!module?.feed;
  $('#autofeed-feed-pending').hidden = !module?.feed;
  $('#autofeed-name').textContent = module?.name || '';
  $('#autofeed-provider').textContent = module ? module.provider + ' · ' + module.version : '';
  const notices = $('#autofeed-notices');
  notices.hidden = !module || !view.enabled;
  notices.replaceChildren(...(module?.notices || []).map(notice => {
    const item = el('article');
    item.append(el('h4', notice.title), el('p', notice.message));
    return item;
  }));
}

function lock(value) {
  busy = value;
  $('#autofeed-enabled').disabled = busy || !!state.module?.feed;
  for (const id of ['autofeed-upload','autofeed-remove']) $('#' + id).disabled = value;
}

async function mutate(action) {
  if (busy) return;
  revision++;
  lock(true);
  message('');
  try {
    render(await api(endpoint, 'POST', action));
  } catch (error) {
    render(state);
    message(error.message);
  } finally {
    revision++;
    lock(false);
  }
}

export async function init() {
  const file = $('#autofeed-file');
  $('#autofeed-upload').onclick = () => file.click();
  file.onchange = async () => {
    const selected = file.files[0];
    file.value = '';
    if (!selected || busy) return;
    if (selected.size > 120 * 1024) {
      message('Module file exceeds 120 KiB.');
      return;
    }
    try {
      const text = new TextDecoder('utf-8', {fatal:true}).decode(await selected.arrayBuffer());
      JSON.parse(text);
      await mutate(new Blob(['{"action":"install","module":', text, '}']));
    } catch {
      message('Select a valid JSON module file.');
    }
  };
  $('#autofeed-enabled').onchange = event => mutate({action:'enable', enabled:event.target.checked});
  $('#autofeed-remove').onclick = () => mutate({action:'remove'});
}

export async function route() {
  await refresh();
}

export async function refresh() {
  if (busy) return;
  const ticket = revision;
  const view = await api(endpoint);
  if (!busy && ticket === revision) render(view);
}
