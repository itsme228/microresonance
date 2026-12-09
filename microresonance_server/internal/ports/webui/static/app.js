'use strict';
const $ = (s, el = document) => el.querySelector(s);
const NAMES = {2: 'датчик 2', 3: 'правая нога', 4: 'левая нога'};
const COLORS = {2: '#B39EF1', 3: '#41E0C3', 4: '#C4E77A'};
const AXES = ['X', 'Y', 'Z'];
const mg = g => (g * 1000 >= 100 ? (g * 1000).toFixed(0) : (g * 1000).toFixed(g * 1000 >= 10 ? 1 : 2));
const color = id => COLORS[id] || '#ddd';

const MODES = {
  tone:  ['Тон', 'Одна частота. Можно подать на один или оба излучателя и сдвинуть фазу правого.'],
  mix:   ['Микс', 'Несколько частот сразу. Каждую можно отдать левому, правому или обоим излучателям.'],
  am:    ['АМ', 'Несущая, громкость которой качается с частотой fm. На приёме видно, насколько глубоко и с какой задержкой качание доходит через тело.'],
  beat:  ['Биения', 'Левый играет F, правый F + Δ. В теле волны складываются и «пульсируют» с частотой Δ.'],
  mimo:  ['MIMO', 'Каждый излучатель на своей частоте: каждый датчик видит оба пути одновременно.'],
  focus: ['Наведение', 'Подбор фазы и громкости двух излучателей так, чтобы усилить или погасить волну там, где стоит датчик.'],
  sweep: ['Свип', 'Плавный проход по частотам. Кликни по графику, чтобы взять частоту.'],
};

const ui = {
  mode: 'tone',
  tone: {freq: 266.7, level: 20, side: 'both', phase: 0},
  mix: [{freq: 266.7, level: 15, side: 'L', phase: 0}, {freq: 366.7, level: 15, side: 'L', phase: 0}],
  am: {freq: 266.7, mod: 20, depth: 80, level: 20, side: 'both'},
  beat: {freq: 266.7, delta: 4, left: 20, right: 20},
  mimo: {fl: 266.7, fr: 366.7, left: 20, right: 20},
  focus: {freq: 266.7, level: 20, target: 3},
  sweep: {f0: 80, f1: 800, sec: 8},
};
Object.assign(ui, JSON.parse(localStorage.getItem('mr-ui') || '{}'));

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
  if (m === 'sweep') return {preset: 'chirp', tones: [tone(ui.tone.freq, ui.tone.level, ui.tone.level)], chirpF0: ui.sweep.f0, chirpF1: ui.sweep.f1, chirpMs: ui.sweep.sec * 1000};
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
    ui.sweep = {f0: d.chirpF0, f1: d.chirpF1, sec: d.chirpMs / 1000};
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
  return el('div', {class: 'field'}, el('label', {}, label, el('span', {}, 'Гц')),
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
const SIDES = [['L', 'Левый'], ['both', 'Оба'], ['R', 'Правый']];

function buildControls() {
  const box = $('#controls');
  box.textContent = '';
  $('#hint').textContent = MODES[ui.mode][1];
  const m = ui.mode;
  if (m === 'tone') {
    box.append(freqField('Частота', ui.tone, 'freq'), slider('Громкость', ui.tone, 'level', 0, 100, 1, '%'),
      choice(ui.tone, 'side', SIDES), slider('Фаза правого', ui.tone, 'phase', 0, 359, 1, '°'));
  } else if (m === 'mix') {
    ui.mix.forEach((t, i) => {
      const card = el('div', {class: 'tone'}, freqField('Тон ' + (i + 1), t, 'freq'), slider('Громкость', t, 'level', 0, 50, 1, '%'), choice(t, 'side', SIDES));
      if (ui.mix.length > 1) card.append(el('button', {class: 'btn small wide', onclick: () => { ui.mix.splice(i, 1); buildControls(); send(); }}, 'Убрать тон'));
      box.append(card);
    });
    if (ui.mix.length < 8) box.append(el('button', {class: 'btn wide', onclick: () => {
      ui.mix.push({freq: ui.mix[ui.mix.length - 1].freq + 50, level: 10, side: 'L', phase: 0}); buildControls(); send();
    }}, '+ Добавить тон'));
  } else if (m === 'am') {
    box.append(freqField('Несущая', ui.am, 'freq'), slider('fm — частота модуляции', ui.am, 'mod', 3, 60, 1, ' Гц'),
      slider('Глубина', ui.am, 'depth', 5, 100, 5, '%'), slider('Громкость несущей', ui.am, 'level', 0, 50, 1, '%'),
      choice(ui.am, 'side', SIDES));
  } else if (m === 'beat') {
    box.append(freqField('F (левый)', ui.beat, 'freq'), slider('Δ — частота биений', ui.beat, 'delta', 0.5, 20, 0.5, ' Гц'),
      slider('Громкость левого', ui.beat, 'left', 0, 100, 1, '%'), slider('Громкость правого', ui.beat, 'right', 0, 100, 1, '%'));
  } else if (m === 'mimo') {
    box.append(freqField('Левый излучатель', ui.mimo, 'fl'), slider('Громкость', ui.mimo, 'left', 0, 100, 1, '%'),
      freqField('Правый излучатель', ui.mimo, 'fr'), slider('Громкость', ui.mimo, 'right', 0, 100, 1, '%'));
  } else if (m === 'sweep') {
    box.append(slider('От', ui.sweep, 'f0', 40, 600, 10, ' Гц'), slider('До', ui.sweep, 'f1', 200, 1500, 10, ' Гц'),
      slider('Длительность прохода', ui.sweep, 'sec', 2, 30, 1, ' с'), slider('Громкость', ui.tone, 'level', 0, 100, 1, '%'),
      el('button', {class: 'btn primary wide', onclick: send}, 'Запустить свип'));
  } else buildFocus(box);
}

function buildFocus(box) {
  const f = live && live.focus;
  box.append(freqField('Частота', ui.focus, 'freq', save), slider('Максимальная громкость', ui.focus, 'level', 1, 100, 1, '%', save),
    el('button', {class: 'btn primary wide', id: 'measure', onclick: () => post('/api/focus', {action: 'measure', freq: ui.focus.freq, level: ui.focus.level})}, '1 · Измерить пути (8 с)'),
    el('p', {class: 'muted', id: 'focusNote'}, ''));
  const ids = f ? Object.keys(f.paths).map(Number) : [];
  if (!ids.length) return;
  if (!ids.includes(ui.focus.target)) ui.focus.target = ids[0];
  // насколько фаза способна менять амплитуду: отношение слабого пути к сильному
  const norm = v => Math.hypot(v[0][0], v[1][0], v[2][0]);
  box.append(el('table', {}, el('tr', {}, el('th', {}, 'mg на 1%'), el('th', {}, 'левый'), el('th', {}, 'правый'), el('th', {}, 'фазой ±')),
    ...ids.map(id => {
      const l = norm(f.paths[id].left), r = norm(f.paths[id].right), depth = Math.min(l, r) / Math.max(l, r, 1e-12) * 100;
      return el('tr', {}, el('td', {}, NAMES[id] || String(id)), el('td', {}, mg(l)), el('td', {}, mg(r)),
        el('td', {class: depth > 50 ? 'good' : depth > 20 ? 'warn' : 'bad'}, depth.toFixed(0) + '%'));
    })),
    el('p', {class: 'muted'}, 'Фаза рулит хорошо, когда оба излучателя доходят до датчика примерно одинаково.'));
  const aim = mode => () => post('/api/focus', {action: 'aim', target: ui.focus.target, mode});
  box.append(el('div', {class: 'field'}, el('label', {}, '2 · Цель')), choice(ui.focus, 'target', ids.map(i => [i, NAMES[i] || i]), () => { save(); buildControls(); }),
    el('div', {class: 'row field'}, el('button', {class: 'btn grow', onclick: aim('focus')}, 'Усилить'),
      el('button', {class: 'btn grow', onclick: aim('null')}, 'Погасить'), el('button', {class: 'btn grow', onclick: aim('contrast')}, 'Контраст')));
  const r = f.result;
  if (r) {
    const rows = Object.keys(r.predicted).map(id => el('tr', {}, el('td', {}, NAMES[id] || id), el('td', {}, mg(r.baseline[id])),
      el('td', {}, mg(r.predicted[id])), el('td', {}, r.measured[id] === undefined ? '—' : mg(r.measured[id]))));
    box.append(el('table', {}, el('tr', {}, el('th', {}, 'mg'), el('th', {}, 'в фазе'), el('th', {}, 'расчёт'), el('th', {}, 'измерено')), ...rows),
      el('p', {class: 'muted'}, `левый ${r.beam.left.toFixed(0)}% · правый ${r.beam.right.toFixed(0)}% · фаза ${r.beam.phase.toFixed(0)}°`));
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
    <div class="bar pedal lift"><span>ПОДЪЁМ</span><div class="track"><div class="fill"></div></div><b></b></div>
    <div class="bar pedal press"><span>НАЖИМ</span><div class="track"><div class="fill"></div></div><b></b></div>
    <p class="muted calib"></p><canvas class="islands" height="150"></canvas>
    <div class="row"><button class="btn small grow cal">Калибровать (42 с)</button><button class="btn small clr">Сбросить</button></div>`;
  $('h2', card).textContent = `${NAMES[id] || 'датчик'} · #${id}`;
  $('h2', card).style.color = color(id);
  $('.cal', card).onclick = () => post('/api/classifier', {sensor: id, action: 'calibrate'});
  $('.clr', card).onclick = () => confirm('Стереть калибровку этой ноги?') && post('/api/classifier', {sensor: id, action: 'clear'});
  const box = $('#sensors');
  box.append(card);
  [...box.children].sort((a, b) => order(a) - order(b)).forEach(c => box.append(c));
  return card;
}
const order = card => ({s4: 0, s3: 1}[card.id] ?? 2); // левая слева

const stat = (label, value, cls = '') => `<div class="stat"><span>${label}</span><b class="${cls}">${value}</b></div>`;
const bar = (label, share, text) => `<div class="bar"><span>${label}</span><div class="track"><div class="fill" style="width:${Math.min(100, share * 100)}%"></div></div><span>${text}</span></div>`;

function drawSensor(s) {
  const card = sensorCard(s.id), c = live.class[s.id];
  $('.info', card).textContent = s.ageMs > 1000 ? 'нет данных' : `${s.rate.toFixed(1)} Гц · потери ${s.lost} · движение ${s.motion.toFixed(1)}`;
  const alarm = $('.alarm', card);
  alarm.hidden = !(s.clip || s.ageMs > 1000);
  alarm.textContent = s.clip ? 'ПЕРЕГРУЗКА датчика: убавь громкость, цифры недостоверны' : 'Датчик молчит';
  const [cls, text] = lockInfo(s), badge = $('.lock', card);
  badge.className = 'lock ' + cls;
  badge.textContent = text + (cls === 'pose' ? `: ${live.newPose[s.id]}` : '') + (cls === 'off' || cls === 'pose' || s.ageMs > 1000 ? '' : ` · ${s.lockSec >= 29 ? '30+' : s.lockSec.toFixed(0)} с${s.losses ? ' · пропадал ' + s.losses + ' раз за 30 с' : ''}`);
  let html = '';
  const t = s.tones[0];
  if (t && (s.tones.length === 1 || s.am)) {
    const peak = Math.max(...t.axis, 1e-9);
    const heard = s.lock !== 0 && t.snr > 6, or = v => heard ? v : '—'; // без сигнала фаза и уход — случайные числа
    html = `<div class="big-num">${mg(t.amp)} <small>mg на ${t.freq} Гц</small></div><div class="stats">` +
      stat('сигнал/шум', t.snr.toFixed(0) + ' дБ', t.snr > 30 ? 'good' : t.snr > 15 ? 'warn' : 'bad') +
      stat('фаза ' + AXES[t.main], or(t.phase.toFixed(0) + '°')) +
      stat('уход', or(t.drift.toFixed(2) + '°/с'), !heard ? '' : Math.abs(t.drift) < 1 ? 'good' : Math.abs(t.drift) < 5 ? 'warn' : 'bad') +
      stat('дрожание', or(t.jitter.toFixed(1) + '°'), !heard ? '' : t.jitter < 5 ? 'good' : t.jitter < 15 ? 'warn' : 'bad') + '</div>' +
      AXES.map((a, i) => bar('ось ' + a, t.axis[i] / peak, mg(t.axis[i]) + ' mg')).join('');
    if (s.am) {
      const a = s.am, ok = a.snr > 10, show = v => ok ? v : '—';
      html += '<div class="stats">' + stat('глубина АМ', show((a.depth * 100).toFixed(0) + '%')) +
        stat('задержка', show(a.delay.toFixed(2) + ' мс')) + stat('перекос боковых', show(a.asym.toFixed(1) + ' дБ')) +
        stat('боковые с/ш', a.snr.toFixed(0) + ' дБ', a.snr > 30 ? 'good' : a.snr > 10 ? 'warn' : 'bad') + '</div>';
    }
  } else if (t) {
    html = '<table><tr><th>тон, Гц</th><th>mg</th><th>с/ш, дБ</th><th>фаза</th><th>уход °/с</th></tr>' +
      s.tones.map(t => `<tr><td>${t.freq}</td><td><b>${mg(t.amp)}</b></td><td>${t.snr.toFixed(0)}</td><td>${t.snr > 6 ? t.phase.toFixed(0) + '°' : '—'}</td><td>${t.snr > 6 ? t.drift.toFixed(2) : '—'}</td></tr>`).join('') + '</table>';
  }
  html += bar('запас', s.peak / 2, s.peak.toFixed(2) + ' g');
  $('.signal', card).innerHTML = html;
  drawTrace($('.trace', card), s.trace, color(s.id));

  if (!c) return;
  for (const [cls, value] of [['lift', c.lift], ['press', c.press]]) {
    $(`.${cls} .fill`, card).style.width = value * 100 + '%';
    $(`.${cls} b`, card).textContent = (value * 100).toFixed(0) + '%';
  }
  const cue = $('.cue', card);
  cue.hidden = !c.calibrating;
  if (c.calibrating) cue.textContent = `${{rest: 'РАССЛАБЬ', lift: 'ПОДНИМИ СТОПУ', press: 'ДАВИ В ПОЛ'}[c.cue]} · ${Math.ceil(c.cueLeft)} с · цикл ${c.cycle + 1}/${c.cycles}`;
  $('.calib', card).textContent = !c.calibrated ? 'педали не откалиброваны' :
    c.staleFreq ? `калибровка снята на ${c.staleFreq.toFixed(1)} Гц — на этой частоте не работает` :
    `самопроверка ${c.accuracy ? (c.accuracy * 100).toFixed(0) + '%' : '—'}${c.unknown ? ' · незнакомая поза' : ''}`;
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
  $('#chartTitle').textContent = sweep ? 'Отклик по частоте (свип)' : 'Спектр';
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
  if (s.ageMs > 1000) return ['bad', 'нет данных'];
  if (live.drive.stop) return ['off', 'излучатель остановлен'];
  if (s.lock < 0) return ['off', 'свип'];
  if (s.lock === 0) return ['bad', 'НЕТ СИГНАЛА'];
  if (live.newPose[s.id]) return ['pose', 'смена позы'];
  return {1: ['warn', 'фаза уходит'], 2: ['', 'захват'], 3: ['move', 'движение'], 4: ['react', 'реакция']}[s.lock];
}

function chips() {
  const tx = live.tx, items = [];
  const txOk = tx.ageMs >= 0 && tx.ageMs < 6000;
  // это только связь и часы платы: доходит ли волна, показывают чипы датчиков
  items.push([txOk ? (tx.lock ? 'off' : 'warn') : 'bad', txOk ? `часы ${tx.lock ? '±' + tx.errUs.toFixed(0) + ' мкс' : 'ловит'}` : 'излучатель молчит']);
  for (const s of live.sensors) {
    const [cls, text] = lockInfo(s);
    const short = {3: 'П', 4: 'Л'}[s.id] || '#' + s.id; // правая и левая нога
    items.push([s.clip && !cls ? 'warn' : cls, `${short}: ${text === 'излучатель остановлен' ? 'стоп' : text}${s.clip ? ' · перегруз' : ''}`]);
  }
  if (!live.sensors.length) items.push(['bad', 'датчики молчат']);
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
    $('#stop').textContent = stopped ? 'ПУСК' : 'СТОП';
    chips();
    const dump = live.dump;
    $('#dump').classList.toggle('on', dump.active);
    $('#dump').textContent = dump.active ? `● Дамп ${dump.mb.toFixed(1)} МБ · ${Math.floor(dump.sec)} с` : '● Сырой дамп';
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
$('#dump').onclick = () => post('/api/dump', {on: !live.dump.active});
buildModes();
refresh();
