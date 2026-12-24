// A tiny way to describe the page as a whole and change only what differs.

const SVG = 'http://www.w3.org/2000/svg';

// h('button.primary', {onclick}, 'Text'). Children can be nodes, text, lists, or nothing.
export function h(tag, props, ...children) {
  if (props == null || props.nodeType || typeof props !== 'object' || Array.isArray(props)) { children.unshift(props); props = {}; }
  const [name, ...classes] = tag.split('.');
  const el = document.createElement(name);
  if (classes.length) el.className = classes.join(' ');
  for (const [k, v] of Object.entries(props)) {
    if (k.startsWith('on') || k === 'data') el[k] = v;
    else if (k === 'value') { el.fixed = v; }
    else if (k === 'width') el.style.width = v; // the only inline style, and the CSP allows it this way
    else if (v === true) el.setAttribute(k, '');
    else if (v !== false && v != null) el.setAttribute(k, v);
  }
  el.append(...children.flat(9).filter(c => c != null && c !== false && c !== ''));
  if (el.fixed !== undefined) el.value = el.fixed;
  return el;
}

export function s(name, attrs = {}, ...children) {
  const el = document.createElementNS(SVG, name);
  for (const [k, v] of Object.entries(attrs)) if (v != null) el.setAttribute(k, v);
  el.append(...children);
  return el;
}

const handlers = ['onclick', 'onsubmit', 'onchange', 'oninput'];

// Makes old look like fresh while keeping focus, typed text, scroll position and open menus.
export function morph(old, fresh) {
  for (const a of [...old.attributes]) if (!fresh.hasAttribute(a.name) && !(old.nodeName === 'DETAILS' && a.name === 'open')) old.removeAttribute(a.name);
  for (const a of fresh.attributes) if (old.getAttribute(a.name) !== a.value) {
    if (a.name === 'style') old.style.cssText = a.value; else old.setAttribute(a.name, a.value);
  }
  for (const k of handlers) if (old[k] !== fresh[k]) old[k] = fresh[k];
  if (fresh.data !== undefined && old.nodeName.includes('-')) { old.data = fresh.data; return; }
  children(old, fresh);
  if (fresh.fixed !== undefined && old.fixed !== fresh.fixed && old !== document.activeElement) old.value = fresh.fixed;
  old.fixed = fresh.fixed;
}

const id = n => n.nodeType === 1 ? `${n.nodeName} ${n.getAttribute('key') ?? ''}` : n.nodeName;

function children(old, fresh) {
  const want = [...fresh.childNodes], keep = new Set(want.map(id));
  // What is gone goes first: moving what stays would take the focus from it.
  for (const n of [...old.children]) if (n.hasAttribute('key') && !keep.has(id(n))) n.remove();
  for (let i = 0; i < want.length; i++) {
    const w = want[i];
    let have = old.childNodes[i];
    if (have && id(have) !== id(w)) {
      // Something was added or removed before it: look for it further on.
      have = [...old.childNodes].slice(i + 1).find(n => id(n) === id(w) && w.nodeType === 1 && w.hasAttribute('key'));
      if (have) old.insertBefore(have, old.childNodes[i]);
    }
    if (!have) old.insertBefore(w, old.childNodes[i] ?? null);
    else if (w.nodeType === 1) morph(have, w);
    else if (have.data !== w.data) have.data = w.data;
  }
  while (old.childNodes.length > want.length) old.lastChild.remove();
}
