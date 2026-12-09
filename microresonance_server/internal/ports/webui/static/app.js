'use strict';
const $ = (s, el = document) => el.querySelector(s);
const LEFT_LEG = 3, RIGHT_LEG = 4; // на какой ноге какой датчик
const NAMES = {2: 'sensor 2', [LEFT_LEG]: 'left leg', [RIGHT_LEG]: 'right leg'};
const COLORS = {2: '#B39EF1', 3: '#41E0C3', 4: '#C4E77A'};
const AXES = ['X', 'Y', 'Z'];
const mg = g => (g * 1000 >= 100 ? (g * 1000).toFixed(0) : (g * 1000).toFixed(g * 1000 >= 10 ? 1 : 2));
const color = id => COLORS[id] || '#ddd';

const MODES = {
  tone:  ['Tone', 'One frequency on one or both exciters, with a phase shift on the right one.'],
  mix:   ['Mix', 'Several frequencies at once, each on the left, right or both exciters.'],
  am:    ['AM', 'A carrier whose level swings at fm. The sensors show how deep and how late that swing arrives through the body.'],
  beat:  ['Beats', 'Left plays F, right F + Δ. The waves add up in the body and pulse at Δ.'],
  mimo:  ['MIMO', 'A frequency per exciter: every sensor sees both paths at once.'],
  focus: ['Aim', 'Finds the phase and levels of the two exciters that boost or cancel the wave where a sensor is.'],
  sweep: ['Sweep', 'A smooth pass through frequencies. Click the chart to pick one.'],
};

const ui = {
  mode: 'tone',
  tone: {freq: 266.7, level: 20, side: 'both', phase: 0},
  mix: [{freq: 266.7, level: 15, side: 'L', phase: 0}, {freq: 366.7, level: 15, side: 'L', phase: 0}],
  am: {freq: 266.7, mod: 20, depth: 80, level: 20, side: 'both'},
  beat: {freq: 266.7, delta: 4, left: 20, right: 20},
  mimo: {fl: 266.7, fr: 366.7, left: 20, right: 20},
  focus: {freq: 266.7, level: 20, target: 3},
  sweep: {f0: 80, f1: 800, ms: 500},
};
Object.assign(ui, JSON.parse(localStorage.getItem('mr-ui') || '{}'));
if (!ui.sweep.ms) ui.sweep.ms = 500; // сохранённое прежней версией

let tab = 'sound';
let adopted = false, live = null, stopped = false, spectra = {}, sendTimer = null, controlsKey = '';

async function post(url, body) {
  const r = await fetch(url, {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)});
  if (!r.ok) alert(await r.text());
}

const tone = (freq, left, right, extra = {}) => ({freq, leftLevel: left, rightLevel: right,
  leftEnabled: left > 0, rightEnabled: right > 0, ...extra});
const sided = (freq, level, side, phase) => tone(freq, side === 'R' ? 0 : level, side === 'L' ? 0 : level, {rightPhase: phase});

// АМ = несущая и две боковые по m/2: level·sin(ωt)·(1 + m·sin(ωm·t)).
// Порядок важен: первым идёт опорный тон, по нему работают педали.
function amTones({freq, mod, depth, level, side}) {
  const one = (f, lv, phase) => tone(+f.toFixed(2), side === 'R' ? 0 : lv, side === 'L' ? 0 : lv, {leftPhase: phase, rightPhase: phase});
  const sb = level * depth / 200;
  return [one(freq, level, 0), one(freq - mod, sb, 90), one(freq + mod, sb, 270)];
}

// что излучать в текущем режиме (кроме наведения: им управляет сервер)
function drive() {
  const m = ui.mode;
  if (m === 'tone') return {preset: 'manual', tones: [sided(ui.tone.freq, ui.tone.level, ui.tone.side, ui.tone.phase)]};
  if (m === 'am') return {preset: 'manual', tones: amTones(ui.am)};
  if (m === 'mix') return {preset: 'manual', tones: ui.mix.map(t => sided(t.freq, t.level, t.side, t.phase))};
  if (m === 'beat') return {preset: 'manual', tones: [tone(ui.beat.freq, ui.beat.left, 0), tone(+(ui.beat.freq + ui.beat.delta).toFixed(2), 0, ui.beat.right)]};
  if (m === 'mimo') return {preset: 'manual', tones: [tone(ui.mimo.fl, ui.mimo.left, 0), tone(ui.mimo.fr, 0, ui.mimo.right)]};
  if (m === 'sweep') return {preset: 'chirp', tones: [tone(ui.tone.freq, ui.tone.level, ui.tone.level)], chirpF0: ui.sweep.f0, chirpF1: ui.sweep.f1, chirpMs: ui.sweep.ms};
  return null;
}

function save() { localStorage.setItem('mr-ui', JSON.stringify(ui)); }

function send() {
  save();
  clearTimeout(sendTimer);
  sendTimer = setTimeout(() => { const d = drive(); if (d) post('/api/drive', {...d, stop: stopped}); }, 150);
}

function isAM(t) {
  const near = (a, b) => Math.abs(a - b) < 0.02;
  return t.length === 3 && t[2].freq > t[0].freq && near(t[2].freq - t[0].freq, t[0].freq - t[1].freq) &&
    near(t[1].leftPhase || 0, 90) && near(t[2].leftPhase || 0, 270);
}

// При открытии страницы показываем то, что излучается сейчас, а не прошлые значения
// браузера: иначе первое касание ползунка дало бы скачок громкости.
function adopt(d) {
  const on = (d.tones || []).filter(t => t.leftEnabled || t.rightEnabled);
  const lv = t => ({l: t.leftEnabled ? +t.leftLevel.toFixed(1) : 0, r: t.rightEnabled ? +t.rightLevel.toFixed(1) : 0});
  const asSide = t => {
    const {l, r} = lv(t);
    return {freq: t.freq, level: Math.max(l, r), side: l && r ? 'both' : r ? 'R' : 'L', phase: Math.round(t.rightPhase || 0)};
  };
  // чужие громкости из браузера не должны пережить перезагрузку ни в одном режиме
  const level = Math.max(0, ...on.map(t => Math.max(lv(t).l, lv(t).r)));
  ui.am.level = level;
  Object.assign(ui.beat, {left: level, right: level});
  Object.assign(ui.mimo, {left: level, right: level});
  ui.focus.level = Math.max(1, level);
  ui.tone.level = level;
  ui.mix.forEach(t => t.level = Math.min(t.level, level));
  if (d.preset === 'chirp') {
    ui.mode = 'sweep';
    ui.sweep = {f0: d.chirpF0, f1: d.chirpF1, ms: d.chirpMs};
  } else if (isAM(on)) {
    const [c, l] = on, a = lv(c), s = lv(l);
    ui.mode = 'am';
    ui.am = {freq: c.freq, mod: +(c.freq - l.freq).toFixed(2), level: Math.max(a.l, a.r), side: a.l && a.r ? 'both' : a.r ? 'R' : 'L',
      depth: Math.round(200 * Math.max(s.l, s.r) / Math.max(a.l, a.r))};
  } else if (on.length === 1) {
    ui.mode = 'tone';
    ui.tone = asSide(on[0]);
    ui.focus.freq = on[0].freq;
  } else if (on.length === 2 && !lv(on[0]).r && !lv(on[1]).l) {
    const [a, b] = on, delta = +(b.freq - a.freq).toFixed(2);
    if (delta >= 0.5 && delta <= 20) { ui.mode = 'beat'; ui.beat = {freq: a.freq, delta, left: lv(a).l, right: lv(b).r}; }
    else { ui.mode = 'mimo'; ui.mimo = {fl: a.freq, fr: b.freq, left: lv(a).l, right: lv(b).r}; }
  } else if (on.length > 1) {
    ui.mode = 'mix';
    ui.mix = on.map(asSide);
  }
  if (MODES[location.hash.slice(1)]) ui.mode = location.hash.slice(1); // ссылка вида /#focus
  save();
  buildModes();
  buildControls();
}

// ── элементы управления ─────────────────────────────────────────────────────
function el(tag, attrs = {}, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k.startsWith('on')) e[k] = v;
    else if (k === 'class') e.className = v;
    else e.setAttribute(k, v);
  }
  e.append(...kids);
  return e;
}

function slider(label, obj, key, min, max, step, unit, onchange = send) {
  const out = el('b', {}, obj[key] + unit);
  const input = el('input', {type: 'range', min, max, step, value: obj[key]});
  input.oninput = () => { obj[key] = +input.value; out.textContent = obj[key] + unit; onchange(); };
  return el('div', {class: 'field'}, el('label', {}, label, out), input);
}

function freqField(label, obj, key, onchange = send) {
  const num = el('input', {type: 'number', class: 'big', min: 20, max: 1900, step: 0.1, value: obj[key]});
  const range = el('input', {type: 'range', min: 60, max: 1000, step: 0.1, value: obj[key]});
  const set = v => { obj[key] = +Math.min(1900, Math.max(20, v)).toFixed(2); num.value = range.value = obj[key]; onchange(); };
  num.onchange = () => set(+num.value);
  range.oninput = () => set(+range.value);
  const step = d => el('button', {class: 'btn small', onclick: () => set(obj[key] + d)}, (d > 0 ? '+' : '−') + Math.abs(d));
  return el('div', {class: 'field'}, el('label', {}, label, el('span', {}, 'Hz')),
    el('div', {class: 'row'}, step(-10), step(-1), el('div', {class: 'grow'}, num), step(1), step(10)), range,
    el('div', {class: 'presets'}, ...[200, 266.7, 300, 366.7, 400].map(f => el('button', {class: 'btn small', onclick: () => set(f)}, String(f)))));
}

function choice(obj, key, options, onchange = send) {
  const box = el('div', {class: 'seg mini'});
  for (const [value, text] of options) {
    const b = el('button', {class: obj[key] === value ? 'on' : ''}, text);
    b.onclick = () => { obj[key] = value; [...box.children].forEach(c => c.classList.toggle('on', c === b)); onchange(); };
    box.append(b);
  }
  return el('div', {class: 'field'}, box);
}
const SIDES = [['L', 'Left'], ['both', 'Both'], ['R', 'Right']];

function buildControls() {
  const box = $('#controls');
  box.textContent = '';
  $('#hint').textContent = MODES[ui.mode][1];
  const m = ui.mode;
  if (m === 'tone') {
    box.append(freqField('Frequency', ui.tone, 'freq'), slider('Level', ui.tone, 'level', 0, 100, 1, '%'),
      choice(ui.tone, 'side', SIDES), slider('Right phase', ui.tone, 'phase', 0, 359, 1, '°'));
  } else if (m === 'mix') {
    ui.mix.forEach((t, i) => {
      const card = el('div', {class: 'tone'}, freqField('Tone ' + (i + 1), t, 'freq'), slider('Level', t, 'level', 0, 50, 1, '%'), choice(t, 'side', SIDES));
      if (ui.mix.length > 1) card.append(el('button', {class: 'btn small wide', onclick: () => { ui.mix.splice(i, 1); buildControls(); send(); }}, 'Remove tone'));
      box.append(card);
    });
    if (ui.mix.length < 8) box.append(el('button', {class: 'btn wide', onclick: () => {
      ui.mix.push({freq: ui.mix[ui.mix.length - 1].freq + 50, level: 10, side: 'L', phase: 0}); buildControls(); send();
    }}, '+ Add tone'));
  } else if (m === 'am') {
    box.append(freqField('Carrier', ui.am, 'freq'), slider('fm — modulation frequency', ui.am, 'mod', 3, 60, 1, ' Hz'),
      slider('Depth', ui.am, 'depth', 5, 100, 5, '%'), slider('Carrier level', ui.am, 'level', 0, 50, 1, '%'),
      choice(ui.am, 'side', SIDES));
  } else if (m === 'beat') {
    box.append(freqField('F (left)', ui.beat, 'freq'), slider('Δ — beat frequency', ui.beat, 'delta', 0.5, 20, 0.5, ' Hz'),
      slider('Left level', ui.beat, 'left', 0, 100, 1, '%'), slider('Right level', ui.beat, 'right', 0, 100, 1, '%'));
  } else if (m === 'mimo') {
    box.append(freqField('Left exciter', ui.mimo, 'fl'), slider('Level', ui.mimo, 'left', 0, 100, 1, '%'),
      freqField('Right exciter', ui.mimo, 'fr'), slider('Level', ui.mimo, 'right', 0, 100, 1, '%'));
  } else if (m === 'sweep') {
    box.append(slider('From', ui.sweep, 'f0', 40, 600, 10, ' Hz'), slider('To', ui.sweep, 'f1', 200, 1500, 10, ' Hz'),
      slider('Pass duration', ui.sweep, 'ms', 100, 5000, 100, ' ms'), slider('Level', ui.tone, 'level', 0, 100, 1, '%'),
      el('button', {class: 'btn primary wide', onclick: send}, 'Start sweep'));
  } else buildFocus(box);
}

function buildFocus(box) {
  const f = live && live.focus;
  box.append(freqField('Frequency', ui.focus, 'freq', save), slider('Maximum level', ui.focus, 'level', 1, 100, 1, '%', save),
    el('button', {class: 'btn primary wide', id: 'measure', onclick: () => post('/api/focus', {action: 'measure', freq: ui.focus.freq, level: ui.focus.level})}, '1 · Measure paths (8 s)'),
    el('p', {class: 'muted', id: 'focusNote'}, ''));
  const ids = f ? Object.keys(f.paths).map(Number) : [];
  if (!ids.length) return;
  if (!ids.includes(ui.focus.target)) ui.focus.target = ids[0];
  // насколько фаза способна менять амплитуду: отношение слабого пути к сильному
  const norm = v => Math.hypot(v[0][0], v[1][0], v[2][0]);
  box.append(el('table', {}, el('tr', {}, el('th', {}, 'mg per 1%'), el('th', {}, 'left'), el('th', {}, 'right'), el('th', {}, 'phase ±')),
    ...ids.map(id => {
      const l = norm(f.paths[id].left), r = norm(f.paths[id].right), depth = Math.min(l, r) / Math.max(l, r, 1e-12) * 100;
      return el('tr', {}, el('td', {}, NAMES[id] || String(id)), el('td', {}, mg(l)), el('td', {}, mg(r)),
        el('td', {class: depth > 50 ? 'good' : depth > 20 ? 'warn' : 'bad'}, depth.toFixed(0) + '%'));
    })),
    el('p', {class: 'muted'}, 'Phase steers well only when both exciters reach the sensor about equally.'));
  const aim = mode => () => post('/api/focus', {action: 'aim', target: ui.focus.target, mode});
  box.append(el('div', {class: 'field'}, el('label', {}, '2 · Target')), choice(ui.focus, 'target', ids.map(i => [i, NAMES[i] || i]), () => { save(); buildControls(); }),
    el('div', {class: 'row field'}, el('button', {class: 'btn grow', onclick: aim('focus')}, 'Boost'),
      el('button', {class: 'btn grow', onclick: aim('null')}, 'Cancel'), el('button', {class: 'btn grow', onclick: aim('contrast')}, 'Contrast')));
  const r = f.result;
  if (r) {
    const rows = Object.keys(r.predicted).map(id => el('tr', {}, el('td', {}, NAMES[id] || id), el('td', {}, mg(r.baseline[id])),
      el('td', {}, mg(r.predicted[id])), el('td', {}, r.measured[id] === undefined ? '—' : mg(r.measured[id]))));
    box.append(el('table', {}, el('tr', {}, el('th', {}, 'mg'), el('th', {}, 'in phase'), el('th', {}, 'predicted'), el('th', {}, 'measured')), ...rows),
      el('p', {class: 'muted'}, `left ${r.beam.left.toFixed(0)}% · right ${r.beam.right.toFixed(0)}% · phase ${r.beam.phase.toFixed(0)}°`));
  }
}

function buildModes() {
  const nav = $('#modes');
  nav.textContent = '';
  for (const [key, [title]] of Object.entries(MODES)) {
    nav.append(el('button', {class: ui.mode === key ? 'on' : '', onclick: () => {
      ui.mode = key; buildModes(); buildControls(); send();
    }}, title));
  }
}

// ── карточки датчиков ───────────────────────────────────────────────────────
function sensorCard(id) {
  let card = $('#s' + id);
  if (card) return card;
  card = el('div', {class: 'card', id: 's' + id});
  card.innerHTML = `<div class="head"><h2></h2><span class="muted info"></span></div>
    <div class="alarm" hidden></div><div class="lock"></div><div class="signal"></div><canvas class="trace" height="46"></canvas>
    <div class="cue" hidden></div>
    <div class="bar pedal lift"><span>LIFT</span><div class="track"><div class="fill"></div></div><b></b></div>
    <div class="bar pedal press"><span>PRESS</span><div class="track"><div class="fill"></div></div><b></b></div>
    <p class="muted calib"></p><canvas class="islands" height="150"></canvas>
    <div class="row"><button class="btn small grow cal">Calibrate (42 s)</button><button class="btn small clr">Clear</button></div>`;
  $('h2', card).textContent = `${NAMES[id] || 'sensor'} · #${id}`;
  $('h2', card).style.color = color(id);
  $('.cal', card).title = 'learns the pedals on the current single tone';
  $('.cal', card).onclick = e => post('/api/classifier', {sensor: id, action: e.target.dataset.running ? 'cancel' : 'calibrate'});
  $('.clr', card).onclick = () => confirm('Erase the calibration of this leg?') && post('/api/classifier', {sensor: id, action: 'clear'});
  const box = $('#sensors');
  box.append(card);
  [...box.children].sort((a, b) => order(a) - order(b)).forEach(c => box.append(c));
  return card;
}
const order = card => ({['s' + LEFT_LEG]: 0, ['s' + RIGHT_LEG]: 1}[card.id] ?? 2); // левая слева

const stat = (label, value, cls = '') => `<div class="stat"><span>${label}</span><b class="${cls}">${value}</b></div>`;
const bar = (label, share, text) => `<div class="bar"><span>${label}</span><div class="track"><div class="fill" style="width:${Math.min(100, share * 100)}%"></div></div><span>${text}</span></div>`;

function drawSensor(s) {
  const card = sensorCard(s.id), c = live.class[s.id];
  $('.info', card).textContent = s.ageMs > 1000 ? 'no data' : `${s.rate.toFixed(1)} Hz · lost ${s.lost} · motion ${s.motion.toFixed(1)}`;
  const alarm = $('.alarm', card);
  alarm.hidden = !(s.clip || s.ageMs > 1000);
  alarm.textContent = s.clip ? 'Sensor OVERLOAD: lower the level, the numbers are unreliable' : 'Sensor is silent';
  const [cls, text] = lockInfo(s), badge = $('.lock', card);
  badge.className = 'lock ' + cls;
  badge.textContent = text + (cls === 'pose' ? `: ${live.newPose[s.id]}` : '') + (cls === 'off' || cls === 'pose' || s.ageMs > 1000 ? '' : ` · ${s.lockSec >= 29 ? '30+' : s.lockSec.toFixed(0)} s${s.losses ? ' · lost ' + s.losses + '× in 30 s' : ''}`);
  let html = '';
  const t = s.tones[0];
  if (!t && live.drive.preset === 'chirp') {
    html = '<div class="stats">' + stat('pass-to-pass match', (s.coherence * 100).toFixed(1) + '%', s.coherence > 0.98 ? 'good' : s.coherence > 0.8 ? 'warn' : 'bad') +
      stat('passes per second', (1000 / live.drive.chirpMs).toFixed(1)) + '</div>';
  }
  if (t && (s.tones.length === 1 || s.am)) {
    const peak = Math.max(...t.axis, 1e-9);
    const heard = s.lock !== 0 && t.snr > 6, or = v => heard ? v : '—'; // без сигнала фаза и уход — случайные числа
    html = `<div class="big-num">${mg(t.amp)} <small>mg at ${t.freq} Hz</small></div><div class="stats">` +
      stat('SNR', t.snr.toFixed(0) + ' dB', t.snr > 30 ? 'good' : t.snr > 15 ? 'warn' : 'bad') +
      stat('phase ' + AXES[t.main], or(t.phase.toFixed(0) + '°')) +
      stat('drift', or(t.drift.toFixed(2) + '°/s'), !heard ? '' : Math.abs(t.drift) < 1 ? 'good' : Math.abs(t.drift) < 5 ? 'warn' : 'bad') +
      stat('jitter', or(t.jitter.toFixed(1) + '°'), !heard ? '' : t.jitter < 5 ? 'good' : t.jitter < 15 ? 'warn' : 'bad') + '</div>' +
      AXES.map((a, i) => bar('axis ' + a, t.axis[i] / peak, mg(t.axis[i]) + ' mg')).join('');
    if (s.am) {
      const a = s.am, ok = a.snr > 10, show = v => ok ? v : '—';
      html += '<div class="stats">' + stat('AM depth', show((a.depth * 100).toFixed(0) + '%')) +
        stat('delay', show(a.delay.toFixed(2) + ' ms')) + stat('sideband skew', show(a.asym.toFixed(1) + ' dB')) +
        stat('sideband SNR', a.snr.toFixed(0) + ' dB', a.snr > 30 ? 'good' : a.snr > 10 ? 'warn' : 'bad') + '</div>';
    }
  } else if (t) {
    html = '<table><tr><th>tone, Hz</th><th>mg</th><th>SNR, dB</th><th>phase</th><th>drift °/s</th></tr>' +
      s.tones.map(t => `<tr><td>${t.freq}</td><td><b>${mg(t.amp)}</b></td><td>${t.snr.toFixed(0)}</td><td>${t.snr > 6 ? t.phase.toFixed(0) + '°' : '—'}</td><td>${t.snr > 6 ? t.drift.toFixed(2) : '—'}</td></tr>`).join('') + '</table>';
  }
  html += bar('headroom', s.peak / 2, s.peak.toFixed(2) + ' g');
  $('.signal', card).innerHTML = html;
  drawTrace($('.trace', card), s.trace, color(s.id));

  if (!c) return;
  for (const [cls, value] of [['lift', c.lift], ['press', c.press]]) {
    $(`.${cls} .fill`, card).style.width = value * 100 + '%';
    $(`.${cls} b`, card).textContent = (value * 100).toFixed(0) + '%';
  }
  const cue = $('.cue', card);
  cue.hidden = !c.calibrating;
  const cal = $('.cal', card);
  cal.dataset.running = c.calibrating ? '1' : '';
  cal.textContent = c.calibrating ? 'Stop calibration' : 'Calibrate (42 s)';
  if (c.calibrating) cue.textContent = `${{rest: 'RELAX', lift: 'LIFT THE FOOT', press: 'PRESS INTO THE FLOOR'}[c.cue]} · ${Math.ceil(c.cueLeft)} s · cycle ${c.cycle + 1}/${c.cycles}`;
  $('.calib', card).textContent = live.drive.preset === 'chirp' ? 'pedal triggers work on a single tone only; use “Record labelled test” to try the sweep' : !c.calibrated ? 'pedals not calibrated' :
    c.staleFreq ? `calibrated at ${c.staleFreq.toFixed(1)} Hz — does not work at this frequency` :
    `self-check ${c.accuracy ? (c.accuracy * 100).toFixed(0) + '%' : '—'}${c.unknown ? ' · unknown pose' : ''}`;
  const islands = $('.islands', card);
  islands.hidden = !c.calibrating && (!c.calibrated || !!c.staleFreq);
  if (!islands.hidden) drawIslands(islands, c);
}

// ── графики ─────────────────────────────────────────────────────────────────
function prepare(canvas) {
  const ratio = window.devicePixelRatio || 1, w = canvas.clientWidth, h = +canvas.getAttribute('height');
  if (!canvas.dataset.h) canvas.dataset.h = h;
  const height = +canvas.dataset.h;
  canvas.width = w * ratio; canvas.height = height * ratio; canvas.style.height = height + 'px';
  const g = canvas.getContext('2d');
  g.setTransform(ratio, 0, 0, ratio, 0, 0);
  return [g, w, height];
}

function line(g, points, stroke, width = 1.5) {
  g.beginPath();
  points.forEach(([x, y], i) => i ? g.lineTo(x, y) : g.moveTo(x, y));
  g.strokeStyle = stroke; g.lineWidth = width; g.stroke();
}

function drawTrace(canvas, trace, stroke) {
  const [g, w, h] = prepare(canvas);
  if (trace.length < 2) return;
  const max = Math.max(...trace, 1e-6);
  line(g, trace.map((v, i) => [i / (trace.length - 1) * w, h - 2 - v / max * (h - 4)]), stroke);
}

function drawIslands(canvas, c) {
  const [g, w, h] = prepare(canvas);
  const all = c.islands.concat(c.trail);
  if (!all.length) return;
  const xs = all.map(p => p.x), ys = all.map(p => p.y);
  const x0 = Math.min(...xs), x1 = Math.max(...xs), y0 = Math.min(...ys), y1 = Math.max(...ys);
  const scale = Math.min((w - 16) / (x1 - x0 || 1), (h - 16) / (y1 - y0 || 1));
  const at = p => [w / 2 + (p.x - (x0 + x1) / 2) * scale, h / 2 - (p.y - (y0 + y1) / 2) * scale];
  const dot = (p, fill, r) => { g.beginPath(); g.arc(...at(p), r, 0, 7); g.fillStyle = fill; g.fill(); };
  c.islands.forEach(p => dot(p, {'-1': '#9A9D8C88', 0: '#C4E77A99', 1: '#B39EF199'}[p.c], 3));
  line(g, c.trail.map(at), '#ffffff55', 1);
  if (c.trail.length) dot(c.trail[c.trail.length - 1], '#fff', 5);
}

// оси и сетка; возвращает перевод (частота, амплитуда) в пиксели
function axes(g, w, h, f0, f1, max) {
  const x = f => 46 + (f - f0) / (f1 - f0) * (w - 66), y = v => h - 22 - v / max * (h - 34);
  g.font = '11px Inter, sans-serif'; g.fillStyle = '#9A9D8C'; g.strokeStyle = '#292D27'; g.lineWidth = 1;
  const step = f1 - f0 > 700 ? 200 : 100;
  for (let f = Math.ceil(f0 / step) * step; f <= f1; f += step) { line(g, [[x(f), 8], [x(f), h - 22]], '#292D27', 1); g.fillText(f, x(f) - 9, h - 8); }
  for (let i = 0; i <= 4; i++) { const v = max * i / 4; line(g, [[46, y(v)], [w - 20, y(v)]], '#292D27', 1); g.fillText(mg(v), 4, y(v) + 4); }
  g.fillText('mg', 4, h - 8);
  return [x, y];
}

function drawChart() {
  const canvas = $('#chart'), [g, w, h] = prepare(canvas);
  const sweep = live.drive.preset === 'chirp';
  $('#chartTitle').textContent = sweep ? 'Frequency response (sweep)' : 'Spectrum';
  const curves = sweep ? (live.sweep || []).map(c => ({id: c.id, pts: c.freq.map((f, i) => [f, c.amp[i]])}))
    : Object.entries(spectra).map(([id, s]) => ({id: +id, pts: s.amp.map((a, i) => [i * s.binHz, a]).filter(p => p[0] >= 20)}));
  const f0 = sweep ? live.drive.chirpF0 : 20, f1 = sweep ? live.drive.chirpF1 : 1200;
  const max = Math.max(1e-4, ...curves.flatMap(c => c.pts.map(p => p[1]))) * 1.08;
  const [x, y] = axes(g, w, h, f0, f1, max);
  if (!sweep) {
    g.setLineDash([4, 5]);
    for (const t of live.drive.tones || []) if (t.leftEnabled || t.rightEnabled) line(g, [[x(t.freq), 8], [x(t.freq), h - 22]], '#ffffff66', 1);
    g.setLineDash([]);
  }
  curves.forEach(c => line(g, c.pts.map(p => [x(p[0]), y(p[1])]), color(c.id)));
  $('#legend').innerHTML = curves.map(c => `<span style="color:${color(c.id)}">● ${NAMES[c.id] || c.id}</span>`).join('');
  canvas.onclick = e => {
    const f = f0 + (e.offsetX - 46) / (w - 66) * (f1 - f0);
    if (f < 20) return;
    ui.tone.freq = ui.focus.freq = +f.toFixed(1);
    if (ui.mode === 'sweep') { ui.mode = 'tone'; buildModes(); }
    buildControls(); send();
  };
}

// что с сигналом на датчике: [цвет, слова]
function lockInfo(s) {
  if (s.ageMs > 1000) return ['bad', 'no data'];
  if (live.drive.stop) return ['off', 'emitter stopped'];
  if (s.lock < 0) return ['off', 'waiting'];
  if (s.lock === 0) return ['bad', 'NO SIGNAL'];
  if (live.newPose[s.id]) return ['pose', 'pose change'];
  return {1: ['warn', 'phase drift'], 2: ['', 'lock'], 3: ['move', 'movement'], 4: ['react', 'reaction']}[s.lock];
}

function chips() {
  const tx = live.tx, items = [];
  const txOk = tx.ageMs >= 0 && tx.ageMs < 6000;
  // это только связь и часы платы: доходит ли волна, показывают чипы датчиков
  items.push([txOk ? (tx.lock ? 'off' : 'warn') : 'bad', txOk ? `clock ${tx.lock ? '±' + tx.errUs.toFixed(0) + ' µs' : 'syncing'}` : 'emitter silent']);
  for (const s of live.sensors) {
    const [cls, text] = lockInfo(s);
    const short = {[LEFT_LEG]: 'L', [RIGHT_LEG]: 'R'}[s.id] || '#' + s.id;
    items.push([s.clip && !cls ? 'warn' : cls, `${short}: ${text === 'emitter stopped' ? 'stop' : text}${s.clip ? ' · overload' : ''}`]);
  }
  if (!live.sensors.length) items.push(['bad', 'sensors silent']);
  $('#chips').innerHTML = items.map(([c, t]) => `<span class="chip ${c}">${t}</span>`).join('');
}

// ── цикл обновления ─────────────────────────────────────────────────────────
let tick = 0;
async function refresh() {
  try {
    live = await (await fetch('/api/live')).json();
    $('#offline').hidden = true;
    if (!adopted) { adopted = true; adopt(live.drive); }
    stopped = live.drive.stop;
    $('#stop').classList.toggle('on', stopped);
    $('#stop').textContent = stopped ? 'START' : 'STOP';
    chips();
    const test = live.test, banner = $('#testCue');
    banner.hidden = !test.cue;
    if (test.cue) banner.textContent = `${{ready: 'GET READY', rest: 'RELAX', lift: 'LIFT THE FEET', press: 'PRESS INTO THE FLOOR'}[test.cue]} · ${Math.ceil(test.left)} s${test.cue === 'ready' ? '' : ` · cycle ${test.cycle + 1}/${test.cycles}`}`;
    $('#test').dataset.running = test.cue ? '1' : '';
    $('#test').textContent = test.cue ? 'Stop test' : 'Record labelled test (1 min)';
    const dump = live.dump;
    $('#dump').classList.toggle('on', dump.active);
    $('#dump').textContent = dump.active ? `● Dump ${dump.mb.toFixed(1)} MB · ${Math.floor(dump.sec)} s` : '● Raw dump';
    for (const card of [...$('#sensors').children]) if (!live.sensors.some(s => 's' + s.id === card.id)) card.remove();
    live.sensors.forEach(drawSensor);
    if (tick++ % 4 === 0) {
      spectra = {};
      for (const s of live.sensors) {
        const sp = await (await fetch('/api/spectrum?sensor=' + s.id)).json();
        if (sp.amp.length) spectra[s.id] = sp;
      }
    }
    drawChart();
    if (ui.mode === 'focus') {
      const f = live.focus, key = JSON.stringify([Object.keys(f.paths), f.result && f.result.beam, f.result && f.result.mode, f.result && f.result.target]);
      if (key !== controlsKey) { controlsKey = key; buildControls(); }
      const note = $('#focusNote');
      if (note) note.textContent = f.busy ? '⏳ ' + f.busy + '…' : f.note;
      const button = $('#measure');
      if (button) button.disabled = !!f.busy;
    }
  } catch (e) {
    console.error(e);
    $('#offline').hidden = false;
  }
  setTimeout(refresh, 130);
}

$('#stop').onclick = () => {
  stopped = !stopped;
  const d = drive() || {preset: 'manual', tones: live.drive.tones};
  post('/api/drive', {...d, stop: stopped});
};
$('#test').onclick = e => post('/api/test', {cancel: !!e.target.dataset.running});
$('#dump').onclick = () => post('/api/dump', {on: !live.dump.active});
buildModes();
refresh();
