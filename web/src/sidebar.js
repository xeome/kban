import { h, render as paint } from 'preact';
import { go, leave, listen, status, stopListening } from './save.js';
import { $, ID, SESSION } from './state.js';
import { dialog } from './store.js';
import { Sessions, Sidebar, Tabs } from './view.jsx';

// Painted only here, on the server's boards and sessions events and when the
// tab shows again, never by render(), which selects inputs and scrolls.
let boards = [];
let questions = [];
let sessions = [];
const acked = new Set();
export const sessionURL = (id) => `/s/${encodeURIComponent(id)}`;

export function boardsEvent(list) {
  boards = list;
  side();
}

export function sessionsEvent(ev) {
  questions = ev.open;
  sessions = ev.sessions;
  side();
}

function side() {
  const visible = document.visibilityState === 'visible';
  const seen = see((seen) => {
    for (const b of boards) {
      if (!(b.id in seen) || (b.id === ID && visible)) seen[b.id] = b.version;
    }
    for (const s of sessions) if (s.session === SESSION && s.time && visible) seen[s.session] = s.time;
  });
  const all = projects(seen);
  const here = SESSION === null ? boards.find((b) => b.id === ID)?.project : sessions.find((s) => s.session === SESSION)?.project;
  const p = all.find((x) => x.name === here);
  const last = stored('sessionStorage', 'last', (last) => { if (p) last[here] = SESSION === null ? `/b/${ID}` : sessionURL(SESSION); });
  for (const x of all) x.href = landing(x, last[x.name]);
  paint(h(Sidebar, { projects: all, here }), $('#groups'));
  paint(p ? h(Tabs, { p, shown: ID, session: SESSION }) : null, $('#tabs'));
  paint(p && SESSION !== null ? h(Sessions, { p, session: SESSION }) : null, $('#list'));
  watch();
  // A question this sidebar shows needs no new tab, hidden or not. The
  // tailnet listener refuses the ack, so a phone never stops one opening.
  for (const q of questions) {
    if (acked.has(q.token)) continue;
    acked.add(q.token);
    fetch(`/api/q/${q.token}/ack`, { method: 'POST' }).catch(() => {});
  }
}

// A project is the union of its boards', open questions' and sessions', so
// a repo with no board still shows its agents. Its sessions list waiting
// ones first, then by newest report, the order the hub sends.
function projects(seen) {
  const all = new Map();
  const at = (name) => all.get(name) || all.set(name, { name, boards: [], sessions: [], tokens: [] }).get(name);
  for (const b of boards) at(b.project).boards.push({ ...b, changed: seen[b.id] !== b.version });
  for (const q of questions) at(q.project).tokens.push(q.token);
  for (const s of sessions) {
    const waiting = questions.filter((q) => q.session === s.session).length;
    at(s.project).sessions.push({ ...s, waiting, unread: s.time > (seen[s.session] ?? 0) });
  }
  for (const p of all.values()) {
    p.sessions.sort((a, b) => !a.waiting - !b.waiting);
    p.unread = p.boards.some((b) => b.changed) || p.sessions.some((s) => s.unread);
    p.gone = p.boards.length > 0 && p.boards.every((b) => b.gone) && !p.sessions.length;
  }
  return [...all.values()];
}

function landing(p, last) {
  const waiting = p.sessions.find((s) => s.waiting);
  const listed = p.boards.some((b) => `/b/${b.id}` === last) || p.sessions.some((s) => sessionURL(s.session) === last);
  return waiting ? sessionURL(waiting.session) : listed ? last : p.boards[0] ? `/b/${p.boards[0].id}` : sessionURL(p.sessions[0].session);
}

// other tabs on it get the unlisted banner from their stream.
export async function forget(ids) {
  const post = (sure) => fetch('/api/remove', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ids, confirm: sure }) });
  const own = ids.includes(ID);
  if (own) { await leave(); stopListening(); } // no edit lost and no lost-stream banner when the hub drops this board
  try {
    let r = await post(false);
    if (r.status === 409) {
      if (!confirm(`Remove ${(await r.json()).join(', ')} from kban? The files stay where they are.`)) {
        if (own) listen();
        return;
      }
      r = await post(true);
    }
    if (!r.ok) throw new Error((await r.text()).trim() || r.statusText);
  } catch (e) {
    if (own) listen();
    status('error', `not removed: ${e.message}`);
    return;
  }
  const here = boards.find((b) => b.id === ID)?.project;
  const at = boards.filter((b) => b.project === here).findIndex((b) => b.id === ID);
  boards = boards.filter((b) => !ids.includes(b.id));
  side();
  if (!own) return;
  const all = projects(see(() => {})).filter((x) => x.boards.length || x.sessions.length); // what landing can open
  const p = all.find((x) => x.name === here);
  const next = p?.boards[at] ?? p?.boards.at(-1);
  go(next ? `/b/${next.id}` : p ? sessionURL(p.sessions[0].session)
    : all[0] ? landing(all[0], stored('sessionStorage', 'last', () => {})[all[0].name]) : '/');
}

// see changes the version of each board, and the newest report time of each
// session, this browser last showed, shared by its tabs, and returns them.
export function see(edit) { return stored('localStorage', 'seen', edit); }

// Even naming a blocked storage throws, so both sides are caught.
function stored(storage, key, edit) {
  let v = {};
  try { v = JSON.parse(window[storage][key] || '{}'); } catch {}
  edit(v);
  try { window[storage][key] = JSON.stringify(v); } catch {}
  return v;
}

// --- what the owner was shown ------------------------------------------------

// The hub pushes each question unless a tab showed it first. Firefox on
// Wayland calls a tab on another workspace visible; focus it does not claim.
const onScreen = new Set();
const watcher = new IntersectionObserver((entries) => {
  for (const e of entries) {
    if (e.isIntersecting && e.intersectionRatio >= 0.5) onScreen.add(e.target);
    else onScreen.delete(e.target);
    if (!e.target.isConnected) watcher.unobserve(e.target);
  }
  tell();
}, { threshold: [0, 0.5] });

function watch() {
  for (const el of document.querySelectorAll('#side .item[data-tokens]')) watcher.observe(el);
}

export function tell() {
  if (document.visibilityState !== 'visible' || !document.hasFocus() || dialog.open) return; // the modal covers the sidebar
  const tokens = [...onScreen].filter((el) => el.isConnected).flatMap((el) => el.dataset.tokens.split(' ').filter(Boolean));
  if (!tokens.length) return;
  fetch('/api/seen', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ tokens }) })
    .catch(() => {});
}

export function startSidebar() {
  document.addEventListener('visibilitychange', side);

  // Folding is a class and the toggle's own attributes, never a repaint, so
  // the rows (and the question tiles the push counts as shown) stay put.
  // index.html applies it before the first paint. CSS ignores the class at
  // phone width.
  const fold = $('#fold');
  const wide = matchMedia('(width > 820px)');
  function folded(on) {
    document.documentElement.classList.toggle('rail', on);
    const name = on ? 'Expand sidebar' : 'Collapse sidebar';
    fold.setAttribute('aria-expanded', String(!on));
    fold.setAttribute('aria-label', name);
    fold.dataset.tip = `${name} · [`;
    if (on) fold.removeAttribute('title'); else fold.title = fold.dataset.tip; // the rail tooltip says it
    try { localStorage.side = on ? 'rail' : 'open'; } catch {}
  }
  folded(document.documentElement.classList.contains('rail'));
  const flip = () => folded(!document.documentElement.classList.contains('rail'));
  fold.addEventListener('click', flip);
  document.addEventListener('keydown', (e) => {
    const chord = (e.altKey || e.ctrlKey || e.metaKey) && !e.getModifierState('AltGraph'); // AltGr types [ on many layouts
    if (e.key !== '[' || e.repeat || chord || !wide.matches || dialog.open || e.target.closest('input, textarea, select, [contenteditable]')) return;
    e.preventDefault();
    flip();
  });

  addEventListener('focus', tell);
  document.addEventListener('visibilitychange', tell);
}
