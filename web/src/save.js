import { showSession } from './blocks.jsx';
import { boardsEvent, see, sessionsEvent, tell } from './sidebar.js';
import { $, API, ID, S, SESSION, clone } from './state.js';
import { render } from './store.js';

function loaded({ file, project, user, board, error }) {
  S.file = file;
  S.user = user;
  $('#file').textContent = project;
  document.title = `${project} / ${file}`;
  receive({ board, error });
  if (!S.dirty && !S.inflight && $('#status').dataset.state !== 'error') status('saved'); // else the save still owed, or the removal that failed, says how it went
  refill();
}

// kban makes every card id. The tab keeps at least 16 in hand, topped up
// after every add, so adding a card never waits on the server: a burst of
// adds outruns a round trip at 4, measured.
let refilling = false;
export async function refill() {
  if (S.ids.length >= 16 || refilling) return;
  refilling = true;
  try { S.ids.push(...await (await fetch('/api/ids', { method: 'POST' })).json()); } catch {}
  refilling = false;
}

function receive({ board, error }) {
  problem(error);
  if (board) adopt(board);
}

// Take a server board, unless local edits are pending; the save that
// flushes them will bring the server's state back.
function adopt(board) {
  if (S.dirty || S.inflight || S.edit) return;
  S.board = clone(board);
  S.base = clone(board);
  render();
}

export function schedule() {
  S.dirty = true;
  clearTimeout(S.timer);
  S.timer = setTimeout(save, 300);
}

async function send(base, board) {
  const r = await fetch(`${API}/board`, { method: 'PUT', body: JSON.stringify({ base, board }) });
  if (r.status === 409) throw Object.assign(new Error(await r.text()), { unreadable: true });
  if (!r.ok) throw new Error(await r.text());
  // This tab's own write is no news to it: no dot on this board once it leaves.
  const version = r.headers.get('X-Kban-Version');
  see((seen) => { seen[ID] = version; });
  return r.json();
}

// One request at a time: S.inflight is the one out, resolving to whether it
// landed. fail undoes what the attempt assumed.
export function attempt(base, board, fail) {
  status('saving');
  return S.inflight = send(base, board).then(
    (merged) => { settle(merged); return true; },
    (e) => { S.inflight = false; fail(); failed(e); return false; });
}

function save() {
  if (S.inflight) return S.inflight;
  S.dirty = false;
  const prevBase = S.base;
  const board = clone(S.board);
  S.base = board;
  return attempt(prevBase, board, () => {
    S.base = prevBase;
    S.dirty = true;
    S.timer = setTimeout(save, 2000);
  });
}

function settle(merged) {
  S.inflight = false;
  problem('');
  status('saved');
  if (S.dirty) save();
  else adopt(merged);
}

function failed(e) {
  if (e.unreadable) problem(e.message.trim());
  status('error', e.unreadable ? 'not saved' : 'save failed: ' + e.message);
}

let stream, retry;

export function stopListening() {
  stream?.close();
  stream = undefined;
  clearTimeout(retry);
  retry = undefined;
}

addEventListener('pagehide', stopListening);
addEventListener('pageshow', (e) => { if (e.persisted) listen(); });

// A browser may give up on the stream for good: Firefox does when it drops
// a silent one after a network change. So the page reconnects itself.
export function listen() {
  stopListening();
  const es = stream = new EventSource(`${API}/events`);
  const lost = () => {
    if (stream !== es) return;
    status('offline');
    stopListening();
    const pending = retry = setTimeout(listen, 2000);
    // Reconnecting never brings back a board the hub no longer lists.
    if (SESSION === null) fetch(`${API}/board`).then((r) => retry === pending && r.status === 404 && problem('unlisted',
      `${S.file} is not in the hub's list of boards (~/.config/kban/boards). Run kban <file> to add it back.`), () => {});
  };
  es.onmessage = (e) => receive(JSON.parse(e.data));
  es.addEventListener('boards', (e) => boardsEvent(JSON.parse(e.data)));
  es.addEventListener('sessions', (e) => {
    const ev = JSON.parse(e.data);
    sessionsEvent(ev);
    if (ev.session) session(ev.session);
    tell();
  });
  // The board loads on every open, so one that fails to arrive is a lost
  // stream too, unless onerror already reopens it. An error while showing
  // it is a bug, not a lost stream, so it stays uncaught.
  es.onopen = () => {
    if (SESSION !== null) return;
    fetch(`${API}/board`).then((r) => r.json()).then(
      (data) => { if (stream === es) loaded(data); },
      lost);
  };
  es.onerror = lost;
}

export function status(state, text) {
  const el = $('#status');
  el.dataset.state = state;
  el.textContent = text || { saving: 'saving…', saved: 'saved', offline: 'offline' }[state];
}

function problem(error, text = `${S.file} can't be read: ${error}. Your changes are kept and will save once it reads again.`) {
  const el = $('#problem');
  el.hidden = !error;
  el.textContent = error ? text : '';
}

// --- a session's page ------------------------------------------------------

function session(s) {
  const src = s.source;
  const asking = s.questions.length > 0;
  const file = $('#file');
  file.textContent = src ? src.project : 'An agent session';
  file.title = src?.path || '';
  document.title = (asking ? '● ' : '') + (src ? [src.task, src.project].filter(Boolean).join(' · ') : 'kban'); // a session that only reported has no task
  status(asking ? 'asking' : 'idle', asking ? 'Waiting for your answer' : 'Waiting for the next question');
  showSession(s, $('#sess'));
}

// The first attempt that fails ends the wait, and its edit is dropped,
// as a reload drops it.
export async function leave() {
  clearTimeout(S.timer);
  while ((S.inflight || S.dirty) && await save());
}

export async function go(url) {
  if (url === location.pathname) return;
  await leave();
  location.assign(url);
}
