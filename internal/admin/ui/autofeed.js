import {$, api, el, help} from './core.js';

const form = $('#autofeed-form');
const fieldset = form.querySelector('fieldset');
const fields = form.elements;
const saveResult = $('#autofeed-save-result');
const status = $('#autofeed-status');
const log = $('#autofeed-log');
const removeKey = $('#autofeed-remove-key');
const keyStatus = $('#autofeed-key-status');
const endpoint = '/api/autofeed';
let saved;
let keySet;
let lastLog;
let removingKey = false;
let enabledBeforeRemoval;

const fieldHelp = {
  enabled: ['Enable Autofeed', 'When enabled, Autofeed looks for lists and submits them while the queue has room. Disabling it lets any accepted import finish.'],
  subreddit: ['Subreddit', 'Enter one subreddit name, with or without the r/ prefix. Autofeed looks for list links in its newest posts.'],
  api_key: ['Redlisten API key', 'Redlisten uses this key to read subreddit posts. To replace a saved key, enter a new one and save.'],
  refill_threshold: ['Refill threshold', 'Autofeed pauses at this number of queued accounts across all tuners and resumes when the count drops below it.'],
  pacing_seconds: ['Time between submissions', 'The minimum wait between submission attempts. Rate limits, a busy queue, or an unfinished import can make the wait longer.'],
  max_age_days: ['Maximum post age', 'Autofeed skips posts older than this number of days.'],
  authorised: ['Source authorisation', 'Confirm that you have permission to use the lists from this subreddit. Changing the subreddit requires a new confirmation.']
};

function renderKeyState() {
  fields.enabled.disabled = removingKey;
  fields.api_key.disabled = removingKey;
  removeKey.disabled = !keySet;
  removeKey.textContent = removingKey ? 'Undo key removal' : 'Remove the stored API key';
  if (removingKey) {
    keyStatus.textContent = 'Save changes to remove the key and disable Autofeed.';
  } else {
    keyStatus.textContent = keySet ? 'Key saved. Leave this field blank to keep it.' : 'No key saved.';
  }
}

function fill() {
  for (const [name, value] of Object.entries(saved)) {
    if (typeof value === 'boolean') fields[name].checked = value;
    else fields[name].value = value;
  }
  fields.api_key.value = '';
  removingKey = false;
  renderKeyState();
}

function render(view) {
  const {message, queue_count, next_feed_check, result, log: events} = view.status;
  if (status.textContent !== message) status.textContent = message;
  $('#autofeed-queue').textContent = queue_count === null
    ? `Refill threshold: ${view.settings.refill_threshold} accounts. Queue count unavailable.`
    : `Last queue count: ${queue_count}. Refill threshold: ${view.settings.refill_threshold} accounts.`;
  const nextCheck = $('#autofeed-next-check');
  nextCheck.hidden = !next_feed_check;
  if (next_feed_check) nextCheck.textContent = `Next Redlisten check: ${new Date(next_feed_check).toLocaleString()}.`;
  $('#autofeed-result').textContent = result
    ? `Latest import ${result.job_id}: ${result.state}. ${result.accounts_added} added, ${result.accounts_existing} existing, ${result.failed_items} failed.`
    : 'No Autofeed imports yet.';
  const newestEvent = events.at(-1)?.at;
  if (newestEvent === lastLog) return;
  lastLog = newestEvent;
  $('#autofeed-log-empty').hidden = events.length > 0;
  log.replaceChildren(...[...events].reverse().map(event => {
    const item = el('li');
    const time = el('time', new Date(event.at).toLocaleString());
    time.dateTime = event.at;
    item.append(time, ' · ', event.message);
    return item;
  }));
}

function load(view) {
  saved = view.settings;
  keySet = view.key_set;
  fill();
  render(view);
}

export async function init() {
  for (const target of form.querySelectorAll('[data-autofeed-help]')) {
    const [name, description] = fieldHelp[target.dataset.autofeedHelp];
    help(target, description, name);
  }
  removeKey.onclick = () => {
    removingKey = !removingKey;
    if (removingKey) {
      enabledBeforeRemoval = fields.enabled.checked;
      fields.enabled.checked = false;
    } else {
      fields.enabled.checked = enabledBeforeRemoval;
    }
    renderKeyState();
  };
  fields.subreddit.oninput = () => {
    const name = fields.subreddit.value.trim().toLowerCase().replace(/^r\//, '');
    if (name !== saved.subreddit) fields.authorised.checked = false;
  };
  $('#autofeed-discard').onclick = () => {
    fill();
    saveResult.textContent = 'Unsaved changes discarded.';
  };
  form.onsubmit = async event => {
    event.preventDefault();
    const payload = Object.fromEntries(Object.keys(saved).map(name => [
      name, fields[name].type === 'checkbox' ? fields[name].checked : fields[name].value
    ]));
    for (const name of ['refill_threshold', 'pacing_seconds', 'max_age_days']) {
      payload[name] = fields[name].valueAsNumber;
    }
    payload.api_key = removingKey ? '' : fields.api_key.value;
    payload.clear_api_key = removingKey;
    fieldset.disabled = true;
    saveResult.textContent = 'Saving…';
    try {
      load(await api(endpoint, 'POST', payload));
      saveResult.textContent = 'Settings saved.';
    } catch (error) {
      saveResult.textContent = error.message;
    } finally {
      fieldset.disabled = false;
    }
  };
}

// Read saved values on entry, including changes made in the setup wizard.
export async function route() {
  fieldset.disabled = true;
  load(await api(endpoint));
  fieldset.disabled = false;
}

export async function refresh() {
  render(await api(endpoint));
}
