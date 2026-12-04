import {$, el, button} from './core.js';

export function link(text, href) {
  const node = el('a', text);
  node.href = href;
  return node;
}

export function table(headers, records) {
  const wrap = el('div', undefined, 'table-wrap');
  const grid = el('table', undefined, 'workspace-table');
  const head = grid.createTHead().insertRow();
  for (const title of headers) {
    const th = el('th', title);
    th.scope = 'col';
    head.append(th);
  }
  const body = grid.createTBody();
  for (const values of records) {
    const row = body.insertRow();
    for (const value of values) {
      const cell = row.insertCell();
      if (value instanceof Node) cell.append(value);
      else cell.textContent = String(value ?? '—');
    }
  }
  wrap.append(grid);
  return wrap;
}

export function pageControls(root, data, change) {
  const previous = button('Previous', () => change(Math.max(0, data.offset - data.limit)));
  const next = button('Next', () => change(data.offset + data.limit));
  previous.disabled = data.offset === 0;
  next.disabled = !data.has_next;
  root.replaceChildren(previous, el('span', data.total
    ? `${data.offset + 1}–${data.offset + data.items.length} of ${data.total.toLocaleString()}`
    : 'No results'), next);
}

export function tabs(group) {
  const current = location.hash.split('#')[1] || '';
  for (const a of $(group).querySelectorAll('a')) {
    const href = a.hash.slice(1);
    const view = new URLSearchParams(href.split('?')[1]).get('view');
    const selected = href === current || (view
      ? new URLSearchParams(current.split('?')[1]).get('view') === view
      : !new URLSearchParams(current.split('?')[1]).has('view') && !current.includes('ports='));
    a.setAttribute('aria-current', selected ? 'page' : 'false');
  }
}

export function bindAppearance() {
  const field = $('#appearance');
  try { field.value = localStorage.getItem('antennarr.appearance') || 'system'; } catch {}
  if (!field.value) field.value = 'system';
  document.documentElement.dataset.appearance = field.value;
  field.onchange = () => {
    document.documentElement.dataset.appearance = field.value;
    try { localStorage.setItem('antennarr.appearance', field.value); } catch {}
  };
  $('.skip-nav').onclick = event => {
    event.preventDefault();
    $('#main-content').focus();
  };
}
