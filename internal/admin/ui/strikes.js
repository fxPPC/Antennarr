import {$, api, el} from './core.js';
import {confirmAction} from './core.js';

const rules = [
  ['account_failures','Account failures','Retire the account after repeated failed account checks, such as rejected login details. A successful account check resets the streak.'],
  ['account_capacity','Account at capacity','Retire the account after consecutive checks confirm it is full. Checks count at least six hours apart. A confirmed free slot resets the streak.'],
  ['stream_failures','Stream failures','Retire the affected stream after repeated failed media checks. A successful media check resets its streak.']
];

export async function init() {
  const form = $('#retirement-settings');
  let saved = await api('/api/removal-policy');
  const inputs = new Map();
  const result = el('p');
  result.setAttribute('role', 'status');
  for (const [name,title,description] of rules) {
    const row = el('div', undefined, 'strike-row');
    const explanatory = el('div');
    explanatory.append(el('strong',title), el('p',description,'muted'));
    const controls = el('div', undefined, 'row');
    const enableLabel = el('label', undefined, 'strike-toggle');
    const enable = el('input');
    enable.type = 'checkbox';
    enable.setAttribute('aria-label', 'Enable ' + title.toLowerCase());
    enableLabel.append(enable, 'Enabled');
    const value = el('input');
    Object.assign(value, {type:'number', min:'1', max:'100', required:true, name});
    value.setAttribute('aria-label', title + ' threshold');
    enable.onchange = () => {value.disabled = !enable.checked;};
    controls.append(enableLabel, value);
    row.append(explanatory, controls);
    form.append(row);
    inputs.set(name, {enable, value});
  }
  function restore() {
    for (const [key,{enable,value}] of inputs) {
      const threshold = saved[key] ?? (key === 'account_capacity' ? 5 : 2);
      enable.checked = threshold > 0;
      value.value = threshold || (key === 'account_capacity' ? 5 : 2);
      value.disabled = !enable.checked;
    }
  }
  const save = el('button', 'Save rules');
  save.type = 'submit';
  const discard = el('button', 'Discard changes', 'secondary');
  discard.type = 'button';
  discard.onclick = () => {restore(); result.textContent = 'Changes discarded.';};
  const controls = el('div', undefined, 'row');
  controls.append(save, discard);
  form.append(controls, result);
  restore();
  form.onsubmit = async event => {
    event.preventDefault();
    if (!form.reportValidity()) return;
    const values = Object.fromEntries([...inputs].map(([key, {enable,value}]) =>
      [key, enable.checked ? Number(value.value) : 0]));
    save.disabled = discard.disabled = true;
    try {
      const lowered = rules.filter(([key]) => values[key] > 0 && (saved[key] === 0 || values[key] < saved[key]));
      if (lowered.length) {
        const impact = await api('/api/removal-policy/preview','POST',values);
        const summary = lowered.map(([key,title]) => title + ' · ' + (impact[key] || 0)).join('\n');
        if (!await confirmAction('Already at the proposed thresholds:\n' + summary + '\n\nThe new limits take effect on each item’s next eligible check. Save these rules?')) return;
      }
      await api('/api/removal-policy','POST',values);
      saved = await api('/api/removal-policy');
      restore();
      result.textContent = 'Strike rules saved.';
    } catch (error) { result.textContent = error.message; }
    finally { save.disabled = discard.disabled = false; }
  };
}
