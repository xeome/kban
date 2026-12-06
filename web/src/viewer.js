import { diagramBox } from './diagram.js';

const viewer = document.querySelector('#viewer');
const canvas = viewer.querySelector('.canvas');
const stage = canvas.firstElementChild;
const button = viewer.querySelector('#viewer-close');
const pointers = new Map();
let opener, pending, width, height, openingScale, x, y, scale;
let leaving = false;

function paint() {
  stage.style.transform = `translate(${x}px, ${y}px) scale(${scale})`;
}

function fit() {
  scale = openingScale = Math.min(viewer.clientWidth / width, viewer.clientHeight / height, 2);
  x = (viewer.clientWidth - width * scale) / 2;
  y = (viewer.clientHeight - height * scale) / 2;
  paint();
}

function zoom(factor, cx, cy) {
  const next = Math.max(openingScale / 2, Math.min(8, scale * factor));
  x = cx - (cx - x) * next / scale;
  y = cy - (cy - y) * next / scale;
  scale = next;
}

export function openViewer(src, svg, expand) {
  if (leaving) {
    pending = [src, svg, expand];
    return;
  }
  if (viewer.open) return;
  opener = expand;
  width = svg.viewBox.baseVal.width || svg.clientWidth;
  height = svg.viewBox.baseVal.height || svg.clientHeight;
  const box = diagramBox(src);
  box.style.width = `${Math.ceil(width)}px`;
  stage.replaceChildren(box);
  viewer.showModal();
  history.pushState(null, '');
  fit();
}

function leave() {
  if (leaving) return;
  leaving = true;
  history.back();
}

button.addEventListener('click', leave);
viewer.addEventListener('cancel', (e) => { e.preventDefault(); leave(); });
addEventListener('popstate', () => {
  if (!viewer.open) return;
  viewer.close();
  stage.replaceChildren();
  pointers.clear();
  if (opener.isConnected) opener.focus({ preventScroll: true });
  opener = null;
  leaving = false;
  const reopen = pending;
  pending = null;
  if (reopen) openViewer(...reopen);
});

canvas.addEventListener('wheel', (e) => {
  e.preventDefault();
  const unit = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? viewer.clientHeight : 1;
  zoom(Math.exp(-e.deltaY * unit / 500), e.clientX, e.clientY);
  paint();
}, { passive: false });
canvas.addEventListener('dblclick', fit);

canvas.addEventListener('pointerdown', (e) => {
  if (e.button !== 0 || pointers.size === 2) return;
  pointers.set(e.pointerId, e);
  canvas.setPointerCapture(e.pointerId);
});
canvas.addEventListener('pointermove', (e) => {
  const old = pointers.get(e.pointerId);
  if (!old) return;
  const dx = e.clientX - old.clientX, dy = e.clientY - old.clientY;
  if (pointers.size === 2) {
    const other = [...pointers.values()].find((p) => p !== old);
    const distance = Math.hypot(old.clientX - other.clientX, old.clientY - other.clientY);
    if (distance) zoom(Math.hypot(e.clientX - other.clientX, e.clientY - other.clientY) / distance,
      (old.clientX + other.clientX) / 2, (old.clientY + other.clientY) / 2);
    x += dx / 2;
    y += dy / 2;
  } else {
    x += dx;
    y += dy;
  }
  pointers.set(e.pointerId, e);
  paint();
});
for (const event of ['pointerup', 'pointercancel', 'lostpointercapture']) {
  canvas.addEventListener(event, (e) => pointers.delete(e.pointerId));
}

viewer.addEventListener('keydown', (e) => {
  e.stopPropagation();
  if (e.altKey || e.ctrlKey || e.metaKey) return;
  switch (e.key) {
    case '0': e.preventDefault(); fit(); return;
    case '+': case '-': zoom(e.key === '+' ? 1.25 : 1 / 1.25, viewer.clientWidth / 2, viewer.clientHeight / 2); break;
    case 'ArrowLeft': x += 40; break;
    case 'ArrowRight': x -= 40; break;
    case 'ArrowUp': y += 40; break;
    case 'ArrowDown': y -= 40; break;
    default: return;
  }
  e.preventDefault();
  paint();
});
