'use strict';
// Экран «Движение»: только LSM (наклон, события, позы); к звуку отношения не имеет.
const KIND = {move: 'movement', jolt: 'jolt', rhythm: 'repetitions', pose: 'pose change', walk: 'walking'};

function showTab(name) {
  tab = name;
  for (const b of $('#tabs').children) {
    $('#' + b.dataset.tab).hidden = b.dataset.tab !== name;
    b.classList.toggle('on', b.dataset.tab === name);
  }
}
$('#tabs').onclick = e => e.target.dataset.tab && showTab(e.target.dataset.tab);
if ($('#tabs [data-tab="' + location.hash.slice(1) + '"]')) showTab(location.hash.slice(1));
$('#mcal').onclick = e => post('/api/motion', {action: e.target.dataset.running ? 'cancel' : 'calibrate'});

function motionCard(s) {
  let card = $('#m' + s.id);
  if (!card) {
    card = el('div', {class: 'card', id: 'm' + s.id},
      el('div', {class: 'head'}, el('h2', {}, `${NAMES[s.id] || 'sensor'} · #${s.id}`), el('span', {class: 'muted info'})),
      el('div', {class: 'state'}), el('div', {class: 'stats'}), el('div', {class: 'poses'}),
      el('button', {class: 'btn small', onclick: () => confirm('Forget the poses and calibration of this sensor?') && post('/api/motion', {action: 'clear', sensor: s.id})}, 'Forget poses and calibration'));
    $('h2', card).style.color = color(s.id);
    $('#mcards').append(card);
    [...$('#mcards').children].sort((a, b) => (a.id === 'm' + LEFT_LEG ? -1 : b.id === 'm' + LEFT_LEG ? 1 : 0)).forEach(c => $('#mcards').append(c));
  }
  return card;
}

function drawMotionSensor(s) {
  const card = motionCard(s);
  $('.info', card).textContent = s.ageMs > 1000 ? 'no data' : `${s.rate.toFixed(1)} °/s`;
  const state = $('.state', card);
  state.textContent = s.moving ? `MOVING ${s.current.sec.toFixed(1)} s` : 'still';
  state.className = 'state ' + (s.moving ? 'warn' : 'good');
  const deg = v => s.calibrated ? v.toFixed(0) + '°' : '—';
  $('.stats', card).innerHTML = stat('fore/aft', deg(s.forward)) + stat('sideways', deg(s.side)) + stat('from zero', deg(s.tilt)) +
    stat('steps', s.pedometer ? s.steps : '—');
  $('.info', card).textContent += s.ignored ? ` · false steps ignored: ${s.ignored}` : '';
  // кнопки поз перестраиваются только при изменении, иначе по ним не кликнуть
  const key = JSON.stringify([s.pose, s.poses.map(p => [p.id, p.name])]);
  const box = $('.poses', card);
  if (box.dataset.key !== key) {
    box.dataset.key = key;
    box.textContent = '';
    for (const p of s.poses) {
      box.append(el('button', {class: 'btn small' + (p.id === s.pose ? ' on' : ''), title: 'rename', onclick: () => {
        const name = prompt('Pose name', p.name);
        if (name) post('/api/motion', {action: 'rename', sensor: s.id, pose: p.id, name});
      }}, p.name));
    }
  }
}

// две голени: вид сбоку (стопа вперёд — вправо) и спереди
function drawSkeleton(sensors) {
  const [g, w, h] = prepare($('#skeleton'));
  g.font = '12px Inter, sans-serif';
  const len = h * 0.52, knee = h * 0.24;
  const leg = (x, angleDeg, s, foot) => {
    const a = angleDeg * Math.PI / 180, ax = x + Math.sin(a) * len, ay = knee + Math.cos(a) * len;
    g.setLineDash([4, 5]); line(g, [[x, knee - h * 0.16], [x, knee]], '#9A9D8C66', 6); g.setLineDash([]);
    g.lineCap = 'round';
    line(g, [[x, knee], [ax, ay]], s.calibrated ? color(s.id) : '#424638', 9);
    if (foot) line(g, [[ax, ay], [ax + Math.cos(a) * 26, ay - Math.sin(a) * 26]], s.calibrated ? color(s.id) : '#424638', 7);
    g.beginPath(); g.arc(x, knee, 7, 0, 7); g.fillStyle = s.moving ? '#E98A2B' : '#F5F5F5'; g.fill();
  };
  g.fillStyle = '#9A9D8C';
  g.fillText('side view', w * 0.04, 16);
  g.fillText('front view', w * 0.56, 16);
  line(g, [[w * 0.5, 8], [w * 0.5, h - 8]], '#292D27', 1);
  for (const s of sensors) {
    const left = s.id === LEFT_LEG, name = NAMES[s.id] || '#' + s.id;
    leg(w * (left ? 0.13 : 0.33), s.calibrated ? s.forward : 0, s, true);
    // спереди левая нога человека справа на экране
    leg(w * (left ? 0.82 : 0.67), s.calibrated ? s.side : 0, s, false);
    g.fillStyle = color(s.id);
    g.fillText(name, w * (left ? 0.13 : 0.33) - 30, h - 6);
    g.fillText(name, w * (left ? 0.82 : 0.67) - 30, h - 6);
  }
}

function drawTimeline(sensors) {
  const [g, w, h] = prepare($('#timeline'));
  const max = Math.max(60, ...sensors.flatMap(s => s.trace));
  const y = v => h - 4 - v / max * (h - 16);
  g.font = '11px Inter, sans-serif'; g.fillStyle = '#9A9D8C';
  g.fillText(max.toFixed(0), 2, 10);
  g.setLineDash([4, 5]); line(g, [[0, y(12)], [w, y(12)]], '#424638', 1); g.setLineDash([]);
  for (const s of sensors) line(g, s.trace.map((v, i) => [w - (s.trace.length - 1 - i) / 999 * w, y(v)]), color(s.id));
}

function drawEvents(events) {
  const table = $('#events'), key = JSON.stringify(events[0] || null) + events.length;
  if (table.dataset.key === key) return;
  table.dataset.key = key;
  const row = (cells, tag = 'td') => el('tr', {}, ...cells.map(c => el(tag, {}, c)));
  table.textContent = '';
  table.append(row(['start', 'sensor', 'what', 'lasted', 'peak °/s', 'tilt change'], 'th'),
    ...events.map(e => row([new Date(e.time).toLocaleTimeString('en-GB'), NAMES[e.sensor] || String(e.sensor),
      e.kind === 'pose' ? `${e.from} → ${e.to}` : e.kind === 'walk' ? `walking, steps: ${e.steps}` : KIND[e.kind], e.kind === 'pose' ? '' : e.sec.toFixed(1) + ' s',
      e.kind === 'pose' || e.kind === 'walk' ? '' : e.peakDps.toFixed(0), e.kind === 'walk' ? '' : e.turnDeg.toFixed(0) + '°'])));
}

async function refreshMotion() {
  try {
    if (tab === 'motion') {
      const m = await (await fetch('/api/motion')).json();
      for (const card of [...$('#mcards').children]) if (!m.sensors.some(s => 'm' + s.id === card.id)) card.remove();
      m.sensors.forEach(drawMotionSensor);
      drawSkeleton(m.sensors);
      drawTimeline(m.sensors);
      drawEvents(m.events);
      const busy = m.sensors.find(s => s.step);
      $('#mcue').hidden = !busy;
      if (busy) $('#mcue').textContent = `${busy.step === 'zero' ? 'STAND / SIT STRAIGHT, DO NOT MOVE' : 'PUT BOTH FEET FORWARD AND HOLD'} · ${Math.ceil(busy.left)} s`;
      $('#mcal').dataset.running = busy ? '1' : '';
      $('#mcal').textContent = busy ? 'Stop calibration' : 'Calibrate zero and “forward” (9 s)';
      $('#mnote').textContent = m.sensors.map(s => s.note && `${NAMES[s.id] || s.id}: ${s.note}`).filter(Boolean).join(' · ') ||
        (m.sensors.length ? '' : 'no data from the LSM');
    }
  } catch (e) {
    console.error(e);
  }
  setTimeout(refreshMotion, 100);
}
refreshMotion();
