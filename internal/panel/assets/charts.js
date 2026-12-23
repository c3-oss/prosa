// Reads a value off a server-drawn chart: a line follows the pointer, the
// arrow keys move it, and a tooltip lists every series at that point.
(function () {
  'use strict';

  const cache = new WeakMap();
  let active;

  function dataOf(plot) {
    if (!cache.has(plot)) {
      cache.set(plot, JSON.parse(plot.closest('.chart').querySelector('script[type="application/json"]').textContent));
    }
    return cache.get(plot);
  }

  function show(plot, index) {
    const data = dataOf(plot);
    const last = data.labels.length - 1;
    index = Math.max(0, Math.min(last, index));
    plot.dataset.index = index;
    const at = data.columns ? (index + 0.5) / (last + 1) : (last ? index / last : 0.5);
    const cross = plot.querySelector('.chart-cross');
    cross.style.left = at * 100 + '%';
    cross.hidden = false;
    active = plot;
    const box = plot.getBoundingClientRect();
    // Top of the stack first, the order the eye reads the areas in.
    const rows = data.series.map(s => [s.class, s.name, s.values[index]])
      .filter(row => data.series.length < 3 || !/^\$?0(\.0+)?%?$/.test(row[2])).reverse();
    const total = data.totals ? ': ' + data.totals[index] : '';
    showTip(data.labels[index] + total + (data.unit ? ' ' + data.unit : ''), rows, box.left + at * box.width, box.top + 40);
  }

  function hide() {
    if (!active) return;
    active.querySelector('.chart-cross').hidden = true;
    active = null;
    hideTip();
  }

  function track(ev) {
    const plot = ev.target.closest?.('.chart-plot');
    if (!plot) return hide();
    const box = plot.getBoundingClientRect();
    const data = dataOf(plot);
    const part = (ev.clientX - box.left) / box.width;
    show(plot, data.columns ? Math.floor(part * data.labels.length) : Math.round(part * (data.labels.length - 1)));
  }

  // --- one series of several ---------------------------------------------------
  // The pointer picks a series out for as long as it is on its name, and the
  // swatch keeps it.
  const chartOf = item => item.closest('.sheet, .topic')?.querySelector('.chart-plot svg, .mini-plot svg');
  const keptIn = legend => legend.querySelector('[aria-pressed="true"]')?.parentElement;

  function pickOut(item, svg) {
    svg?.querySelectorAll('.series').forEach(path => {
      path.classList.toggle('is-dim', !!item && path.getAttribute('class').replace(' is-dim', '') !== 'series ' + item.dataset.series);
    });
  }

  document.addEventListener('pointerover', ev => {
    const item = ev.target.closest?.('.legend [data-series]');
    const left = ev.relatedTarget?.closest?.('.legend [data-series]');
    if (item === left) return;
    if (item) pickOut(item, chartOf(item));
    else if (left) pickOut(keptIn(left.parentElement), chartOf(left));
  });
  document.addEventListener('click', ev => {
    const pick = ev.target.closest?.('.legend-pick');
    if (!pick) return;
    const item = pick.parentElement, on = pick.getAttribute('aria-pressed') !== 'true';
    item.parentElement.querySelectorAll('.legend-pick').forEach(other => other.setAttribute('aria-pressed', String(on && other === pick)));
    pickOut(on ? item : null, chartOf(item));
  });

  document.addEventListener('pointermove', track);
  document.addEventListener('pointerdown', track);
  document.addEventListener('focusout', ev => { if (ev.target.matches?.('.chart-plot')) hide(); });
  document.addEventListener('keydown', ev => {
    const inside = ev.target.matches?.('.chart-plot');
    if (ev.key === 'Escape' && active) {
      if (inside) ev.preventDefault(); // the next one closes what is behind
      return hide();
    }
    if (!inside) return;
    const step = { ArrowLeft: -1, ArrowRight: 1 }[ev.key];
    if (!step) return;
    ev.preventDefault();
    show(ev.target, ev.target.dataset.index ? Number(ev.target.dataset.index) + step : 0);
  });
})();
