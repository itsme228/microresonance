'use strict';
// Экраны, перенесённые из прежнего окна: Сигнал, Динамика, Полосы, Корреляция.
const AXC = ['#FF8A7A', '#C4E77A', '#6FB7FF'];
const legendXYZ = names => names.map((n, i) => `<span style="color:${AXC[i]}">${n}</span>`).join(' ');
const getJSON = async url => (await fetch(url)).json();

// карточка датчика на экране view; build наполняет её один раз
function panel(view, id, build) {
  let card = $(`#${view}-${id}`);
  if (card) return card;
  card = el('div', {class: 'card', id: `${view}-${id}`}, el('div', {class: 'head'}, el('h2', {}, `${NAMES[id] || 'датчик'} · #${id}`), el('span', {class: 'muted info'})));
  $('h2', card).style.color = color(id);
  build(card);
  const box = $('#' + view);
  box.append(card);
  [...box.children].sort((a, b) => (a.id.endsWith('-4') ? -1 : b.id.endsWith('-4') ? 1 : 0)).forEach(c => box.append(c));
  return card;
}

function plot(card, key, title, height, legend = '') {
  const label = el('span', {});
  label.innerHTML = `<b>${title}</b> <i class="scale"></i><span>${legend}</span>`;
  card.append(el('div', {class: 'plot', 'data-key': key}, label, el('canvas', {height})));
}
const plotOf = (card, key) => $(`[data-key="${key}"]`, card);

// несколько рядов в общем масштабе; wrap — не соединять скачок через ±180°
const LOCK_BG = ['#D95C5C33', '#E98A2B55', null, '#6FB7FF2e', '#B39EF140']; // нет, уход, захват, движение, реакция
function series(box, data, {symmetric = false, range = null, wrap = false, lock = null, hideLost = false, fmt = v => v.toFixed(2), colors = AXC} = {}) {
  const [g, w, h] = prepare($('canvas', box));
  const all = data.flat();
  if (!all.length) return;
  let lo = Math.min(...all), hi = Math.max(...all);
  if (symmetric) { hi = Math.max(Math.abs(lo), Math.abs(hi), 1e-9); lo = -hi; }
  if (range) [lo, hi] = range;
  if (hi - lo < 1e-9) hi = lo + 1e-9;
  $('.scale', box).textContent = `${fmt(lo)} … ${fmt(hi)}`;
  const y = v => h - 3 - (v - lo) / (hi - lo) * (h - 6);
  // фон: красный — нет сигнала, оранжевый — уход, голубой — движение, сиреневый — реакция
  if (lock) lock.forEach((s, k) => {
    if (!LOCK_BG[s]) return;
    g.fillStyle = LOCK_BG[s];
    g.fillRect(k / lock.length * w, 0, w / lock.length + 0.6, h);
  });
  line(g, [[0, y((lo + hi) / 2)], [w, y((lo + hi) / 2)]], '#292D27', 1);
  data.forEach((row, i) => {
    g.beginPath();
    row.forEach((v, k) => {
      const x = row.length > 1 ? k / (row.length - 1) * w : 0;
      const lost = hideLost && lock && lock[k] === 0; // фазу шума не рисуем
      if (lost) return;
      if (!k || (wrap && Math.abs(v - row[k - 1]) > 180) || (hideLost && lock && lock[k - 1] === 0)) g.moveTo(x, y(v));
      else g.lineTo(x, y(v));
    });
    g.strokeStyle = colors[i]; g.lineWidth = 1.2; g.stroke();
  });
}

// ── Сигнал: осциллограмма, спектр и водопады по осям ─────────────────────────
const WF_W = 512, WF_H = 120, falls = {};
function heat(t) {
  const stops = [[11, 15, 18], [26, 74, 78], [65, 224, 195], [196, 231, 122], [255, 255, 255]];
  const p = Math.max(0, Math.min(0.999, t)) * (stops.length - 1), i = Math.floor(p), k = p - i;
  return stops[i].map((c, n) => c + (stops[i + 1][n] - c) * k);
}

function waterfall(box, key, amp) {
  const off = falls[key] || (falls[key] = Object.assign(document.createElement('canvas'), {width: WF_W, height: WF_H}));
  const o = off.getContext('2d');
  o.drawImage(off, 0, 1);
  const row = o.createImageData(WF_W, 1);
  for (let x = 0; x < WF_W; x++) {
    const from = Math.floor(x * amp.length / WF_W), to = Math.max(from + 1, Math.floor((x + 1) * amp.length / WF_W));
    const db = 20 * Math.log10(Math.max(...amp.slice(from, to)) + 1e-7); // −80 дБ … 0 дБ (1 g)
    row.data.set([...heat((db + 80) / 75), 255], x * 4);
  }
  o.putImageData(row, 0, 0);
  const [g, w, h] = prepare($('canvas', box));
  g.imageSmoothingEnabled = false;
  g.drawImage(off, 0, 0, w, h);
}

async function drawScope(id) {
  const d = await getJSON('/api/scope?sensor=' + id);
  const card = panel('scope', id, c => {
    plot(c, 'wave', 'Осциллограмма 50 мс, g (без постоянной)', 150, legendXYZ(AXES));
    plot(c, 'spec', 'Спектр 20–1200 Гц, g', 150, legendXYZ(AXES));
    AXES.forEach((a, i) => plot(c, 'wf' + i, `Водопад ${a}, 20–1200 Гц`, 90, 'новое сверху'));
  });
  if (!d.binHz) return;
  card.querySelector('.info').textContent = `${d.rate.toFixed(1)} Гц`;
  series(plotOf(card, 'wave'), d.wave.map(r => { const m = r.reduce((a, b) => a + b, 0) / r.length; return r.map(v => v - m); }), {symmetric: true, fmt: v => v.toFixed(3)});
  const first = Math.ceil(20 / d.binHz), spec = d.spec.map(r => r.slice(first));
  series(plotOf(card, 'spec'), spec, {fmt: v => v.toFixed(3)});
  spec.forEach((r, i) => waterfall(plotOf(card, 'wf' + i), id + '-' + i, r));
}

// ── Динамика: история опорного тона, разности фаз, орбиты ────────────────────
const tare = {}; // id -> фазы, принятые за ноль
const wrapDeg = v => ((v + 540) % 360) - 180;
let lastDyn = {};

function tarePhase() {
  for (const [id, d] of Object.entries(lastDyn)) if (d.phase[0]) tare[id] = d.phase.map(r => r[r.length - 1]);
}
addEventListener('keydown', e => { if (tab === 'dyn' && (e.key === 'z' || e.key === 'я')) tarePhase(); });

function orbit(canvas, xs, ys, title, stroke) {
  const [g, w, h] = prepare(canvas);
  const m = Math.max(1e-9, ...xs.map(Math.abs), ...ys.map(Math.abs));
  const at = i => [w / 2 + xs[i] / m * (w / 2 - 6), h / 2 - ys[i] / m * (h / 2 - 6)];
  line(g, [[w / 2, 4], [w / 2, h - 4]], '#292D27', 1); line(g, [[4, h / 2], [w - 4, h / 2]], '#292D27', 1);
  const from = Math.max(0, xs.length - 150);
  line(g, xs.slice(from).map((_, i) => at(from + i)), stroke, 1.2);
  if (xs.length) { g.beginPath(); g.arc(...at(xs.length - 1), 3.5, 0, 7); g.fillStyle = '#fff'; g.fill(); }
  g.fillStyle = '#9A9D8C'; g.font = '11px Inter, sans-serif'; g.fillText(title, 5, 13);
}

async function drawDyn(id) {
  const d = await getJSON('/api/dynamics?sensor=' + id);
  lastDyn[id] = d;
  const card = panel('dyn', id, c => {
    c.append(el('div', {class: 'row plot'},
      el('button', {class: 'btn small', onclick: tarePhase}, 'Ноль фазы (Z)'),
      el('button', {class: 'btn small', onclick: () => delete tare[id]}, 'Сбросить ноль')));
    c.append(el('div', {class: 'lock'}));
    const key = el('p', {class: 'muted'});
    key.innerHTML = 'фон графиков: <span class="bad">нет сигнала</span> · <span class="warn">уход</span> · <span class="blue">движение</span> · <span class="violet">реакция без движения</span>';
    c.append(key);
    plot(c, 'mag', 'Амплитуда, g', 110, legendXYZ(AXES));
    plot(c, 'phase', 'Фаза, °', 110, legendXYZ(AXES));
    plot(c, 'dphi', 'Разность фаз, °', 110, legendXYZ(['X−Y', 'Y−Z', 'Z−X']));
    plot(c, 'gyro', 'Движение (гироскоп)', 60);
    plot(c, 'emg', 'sEMG, размах', 60);
    c.append(el('div', {class: 'orbits'}, ...[0, 1, 2, 3].map(() => el('canvas', {height: 100}))));
  });
  const has = d.mag[0] && d.mag[0].length;
  card.querySelector('.info').textContent = has ? `опорный тон ${d.freq} Гц · ~30 с` : 'нужен режим с тоном (не свип)';
  const s = live.sensors.find(x => x.id === id), badge = $('.lock', card);
  if (s) {
    const [cls, text] = lockInfo(s);
    badge.className = 'lock ' + cls;
    badge.textContent = text + (cls === 'pose' ? `: ${live.newPose[id]}` : '');
  }
  if (!has) return;
  const zero = tare[id] || [0, 0, 0];
  const phase = d.phase.map((r, i) => r.map(v => wrapDeg(v - zero[i])));
  const diff = [[0, 1], [1, 2], [2, 0]].map(([a, b]) => d.phase[a].map((v, k) => wrapDeg(v - d.phase[b][k] - (zero[a] - zero[b]))));
  series(plotOf(card, 'mag'), d.mag, {lock: d.lock, fmt: v => v.toFixed(3)});
  series(plotOf(card, 'phase'), phase, {range: [-180, 180], wrap: true, lock: d.lock, hideLost: true, fmt: v => v.toFixed(0)});
  series(plotOf(card, 'dphi'), diff, {range: [-180, 180], wrap: true, lock: d.lock, hideLost: true, fmt: v => v.toFixed(0)});
  series(plotOf(card, 'gyro'), [d.gyro], {range: [0, Math.max(20, ...d.gyro)], colors: ['#E98A2B'], fmt: v => v.toFixed(0)});
  plotOf(card, 'emg').hidden = !d.emg.some(v => v > 0);
  if (!plotOf(card, 'emg').hidden) series(plotOf(card, 'emg'), [d.emg], {colors: ['#B39EF1'], fmt: v => v.toFixed(0)});
  const part = (ax, f) => d.mag[ax].map((m, k) => m * f(phase[ax][k] * Math.PI / 180));
  const boxes = card.querySelectorAll('.orbits canvas');
  [[0, 1, 'X · Y'], [1, 2, 'Y · Z'], [2, 0, 'Z · X']].forEach(([a, b, name], i) => orbit(boxes[i], part(a, Math.sin), part(b, Math.sin), name, AXC[a]));
  orbit(boxes[3], part(2, Math.cos), part(2, Math.sin), 'I/Q оси Z', AXC[2]);
}

// ── Полосы ──────────────────────────────────────────────────────────────────
const zoomed = {};
async function drawBands(id) {
  const bands = await getJSON('/api/bands?sensor=' + id);
  const card = panel('bands', id, () => {});
  card.querySelector('.info').textContent = 'клик по графику увеличивает · фильтры пологие: сильный тон заметен и в соседних полосах';
  for (const b of bands) {
    if (!plotOf(card, b.label)) {
      plot(card, b.label, `${b.label} ${b.lo}–${b.hi} Гц`, 56, legendXYZ(AXES));
      $('canvas', plotOf(card, b.label)).onclick = () => { zoomed[id + b.label] = !zoomed[id + b.label]; };
    }
    const box = plotOf(card, b.label), canvas = $('canvas', box);
    canvas.dataset.h = zoomed[id + b.label] ? 180 : 56;
    series(box, b.wave, {symmetric: true, fmt: v => v.toFixed(4)});
    $('.scale', box).textContent += ` · СКЗ ${mg(b.rms)} mg · ${b.sec < 1 ? Math.round(b.sec * 1000) + ' мс' : b.sec.toFixed(1) + ' с'}`;
  }
}

// ── Корреляция ──────────────────────────────────────────────────────────────
async function drawXcorr() {
  const pairs = await getJSON('/api/xcorr');
  const box = $('#xcorr');
  if (!pairs.length) { box.innerHTML = '<div class="card muted">Нужны минимум два датчика с данными</div>'; return; }
  if (box.firstElementChild && !box.firstElementChild.id) box.textContent = '';
  for (const p of pairs) {
    const key = `pair-${p.a}-${p.b}`;
    let card = $('#' + key);
    if (!card) {
      card = el('div', {class: 'card', id: key}, el('div', {class: 'head'}, el('h2', {}, `${NAMES[p.a] || p.a} ↔ ${NAMES[p.b] || p.b}`), el('span', {class: 'muted info'})));
      plot(card, 'cc', 'Нормированная корреляция сильнейших осей', 200, 'лаг от −32 до +32 мс');
      box.append(card);
    }
    // из почти равных пиков берём ближайший к нулевому лагу
    const top = Math.max(...p.corr);
    let best = -1;
    p.corr.forEach((v, i) => {
      const peak = v >= 0.98 * top && v >= (p.corr[i - 1] ?? 2) && v >= (p.corr[i + 1] ?? 2);
      if (peak && (best < 0 || Math.abs(p.lag[i]) < Math.abs(p.lag[best]))) best = i;
    });
    if (best < 0) best = p.corr.indexOf(top);
    // на одном тоне пики повторяются через период, поэтому лаг однозначен лишь в его пределах
    card.querySelector('.info').textContent = `пик ${p.corr[best].toFixed(2)} на ${p.lag[best].toFixed(2)} мс · на чистом тоне пики повторяются каждый период`;
    series(plotOf(card, 'cc'), [p.corr], {range: [-1, 1], colors: ['#41E0C3']});
  }
}

const VIEWS = {scope: drawScope, dyn: drawDyn, bands: drawBands};
async function refreshViews() {
  try {
    if (live && tab === 'xcorr') await drawXcorr();
    else if (live && VIEWS[tab]) {
      for (const card of [...$('#' + tab).children]) if (!live.sensors.some(s => card.id === `${tab}-${s.id}`)) card.remove();
      for (const s of live.sensors) await VIEWS[tab](s.id);
    }
  } catch (e) {
    console.error(e);
  }
  setTimeout(refreshViews, tab === 'bands' || tab === 'xcorr' ? 500 : 120);
}
refreshViews();
