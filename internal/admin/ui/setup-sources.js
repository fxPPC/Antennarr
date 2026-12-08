import {$, api} from './core.js';

let method = '';
let feed;
let fetchMessage = '';
let sourceVisit = 0;

const form = () => $('#setup-autofeed-form');
const keyHint = () => $('#setup-feed-key-hint');

export function renderSourceChoice(hasSources, working) {
  const manual = method === 'manual';
  $('#setup-autofeed').hidden = method !== 'autofeed';
  $('#setup-import').hidden = !manual;
  $('#setup-source-choice').disabled = working;
  form().querySelector('fieldset').disabled = working || !feed;
  $('#setup-source-hint').textContent = hasSources
    ? 'Accounts are saved. Continue to connect a media server.'
    : {
      manual: 'Import an authorised list with a playable source to continue.',
      autofeed: 'Continue once the first account is saved. You can switch to manual entry at any time.',
      '': 'Use Redlisten to import lists automatically, or paste list URLs yourself.'
    }[method];

  const message = fetchMessage || feed?.status.message || 'Loading Autofeed settings…';
  const status = $('#setup-feed-status');
  if (status.textContent !== message) status.textContent = message;
}

export function updateSetupFeed(view, error) {
  fetchMessage = error?.message || '';
  if (!view) return;
  if (!feed) {
    const fields = form().elements;
    fields.subreddit.value = view.settings.subreddit;
    fields.authorised.checked = view.settings.authorised;
    fields.api_key.required = !view.key_set;
    keyHint().textContent = view.key_set ? 'Key saved. Leave this field blank to keep it.' : '';
    if (!method && view.settings.enabled) {
      method = 'autofeed';
      $('#setup-source-choice input[value="autofeed"]').checked = true;
    }
  }
  feed = view;
}

export function leaveSourceStep() {
  sourceVisit++;
  feed = undefined;
  fetchMessage = '';
  form().reset();
}

export function bindSourceChoice(redraw, act) {
  $('#setup-source-choice').onchange = event => {
    method = event.target.value;
    if (method === 'manual') form().elements.api_key.value = '';
    redraw();
  };
  form().elements.subreddit.oninput = event => {
    const normalised = event.target.value.trim().toLowerCase().replace(/^r\//, '');
    if (normalised !== feed?.settings.subreddit) form().elements.authorised.checked = false;
  };
  form().onsubmit = event => {
    event.preventDefault();
    const fields = form().elements;
    // Read values before act() locks the fieldset; disabled form controls
    // do not participate in the browser's submission or validity checks.
    const update = {subreddit:fields.subreddit.value, api_key:fields.api_key.value, authorised:fields.authorised.checked};
    if (!feed || !form().reportValidity()) return;
    const visit = sourceVisit;
    void act(async () => {
      const latest = await api('/api/autofeed');
      const result = await api('/api/autofeed', 'POST', {...latest.settings, ...update, enabled:true});
      if (visit !== sourceVisit) return;
      feed = result;
      fields.subreddit.value = feed.settings.subreddit;
      fields.api_key.value = '';
      fields.api_key.required = false;
      keyHint().textContent = 'Key saved. Leave this field blank to keep it.';
      fetchMessage = '';
      redraw();
    });
  };
}
