export const $ = (s) => document.querySelector(s);
export const clone = (v) => JSON.parse(JSON.stringify(v));
export const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);

const [, kind, part = ''] = location.pathname.split('/');
export const SESSION = kind === 's' ? decodeURIComponent(part) : null;
export const ID = SESSION === null ? part : '';
export const API = SESSION === null ? `/api/b/${ID}` : `/api/s/${encodeURIComponent(SESSION)}`;
if (SESSION !== null) document.body.classList.add('on-session');

// base is the board the server last acknowledged; local edits are relative
// to it. The server merges {base, board} against the file, so this client
// never merges anything itself.
export const S = {
  board: { columns: [] },
  base: null,             // null until the first board: an edit saved against no base replaces every column
  user: '',               // author of comments posted here
  file: '',
  sel: { c: 0, i: -1 },   // i === -1 selects the column header
  edit: null,             // { c } while a column title is edited
  editSnap: null,
  adding: null,           // { key, i } while the modal drafts a new card for column colKey key, at i
  newCard: { title: '', notes: '' }, // the draft, kept when the modal closes without adding it
  undo: [],               // { before, after } board steps
  dirty: false,
  inflight: false,
  timer: 0,
  open: null,             // id of the card in the modal
  drafts: {},             // unsent comment per card id
  ids: [],                // ids kban made for cards this tab will add
  drag: null,             // { kind: 'card', from: {c, i}, to } | { kind: 'col', from: c, to }
};
