import {$, api} from './core.js';
import {listenerLabels, slotHelp} from './listeners.js';

let saved;

function render(view) {
  saved = view;
  const form = $('#network-form');
  const managed = view.managed_ports;
  form.elements.tuner_url.value = view.saved.tuner_url;
  form.elements.port_range.value = view.saved.port_range;
  form.elements.port_range.disabled = managed;
  $('#network-range-field').hidden = managed;
  $('#network-managed').hidden = !managed;
  $('#network-url').textContent = view.active_url;
  $('#network-result').textContent = view.pending
    ? 'Restart Antennarr to apply the saved settings. Tuner URL after restart: ' + view.next_url
      + (view.saved.port_range ? '. TCP ports: ' + view.saved.port_range + '.' : '.')
    : '';
  form.hidden = false;
}

export async function open() {
  const retry = $('#network-retry');
  retry.hidden = true;
  try {
    const [view, listeners] = await Promise.all([api('/api/network'), api('/api/listeners')]);
    const labels = listenerLabels(listeners);
    for (const key of ['range','admin','tuners']) $('#network-' + key).textContent = labels[key];
    $('#network-capacity').textContent = labels.capacity + ' ' + slotHelp(listeners);
    render(view);
  } catch (error) {
    $('#network-result').textContent = error.message;
    retry.hidden = false;
  }
}

export function bind() {
  const form = $('#network-form');
  $('#network-retry').onclick = open;
  $('#discard-network').onclick = () => render(saved);
  form.onsubmit = async event => {
    event.preventDefault();
    const {tuner_url, port_range} = form.elements;
    const body = {tuner_url: tuner_url.value.trim()};
    if (!port_range.disabled) body.port_range = port_range.value.trim();
    const submit = form.querySelector('button[type=submit]');
    const discard = $('#discard-network');
    submit.disabled = discard.disabled = true;
    try {
      const view = await api('/api/network', 'POST', body);
      render(view);
      if (!view.pending) $('#network-result').textContent = 'Network settings saved.';
    } catch (error) {
      $('#network-result').textContent = error.message;
    } finally {
      submit.disabled = discard.disabled = false;
    }
  };
}
