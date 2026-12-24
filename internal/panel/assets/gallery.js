// The gallery holds parts in a state, switches the look, copies markup and
// lets nothing out of an example. The bars of the panel work as anywhere.
(function () {
  'use strict';

  // --- nothing is sent ---------------------------------------------------------
  window.fetch = async () => new Response(null, { status: 204 });
  document.addEventListener('htmx:beforeRequest', ev => { if (ev.target.closest('.gal-box')) ev.preventDefault(); });
  document.addEventListener('submit', ev => {
    if (ev.target.closest('.gal-box')) ev.preventDefault();
  });
  document.addEventListener('click', ev => {
    const link = ev.target.closest('.gal-box a');
    if (link && link.origin === location.origin) ev.preventDefault();
  });

  // --- a state that stays ------------------------------------------------------
  // The rules for a pointed or focused element are repeated for a class, right
  // after themselves, so what is held here is what the style sheets say.
  const poses = { hover: ':hover', focus: ':focus-visible', active: ':active' };
  const posed = /:(hover|focus-visible|active)\b/;

  function repeat(sheet) {
    for (let i = sheet.cssRules.length - 1; i >= 0; i--) {
      const rule = sheet.cssRules[i];
      if (rule.styleSheet) repeat(rule.styleSheet);
      else if (!rule.selectorText) { if (rule.cssRules) repeat(rule); } else if (posed.test(rule.selectorText)) {
        let selector = rule.selectorText;
        for (const [name, pseudo] of Object.entries(poses)) selector = selector.replaceAll(pseudo, '.as-' + name);
        sheet.insertRule(selector + rule.cssText.slice(rule.selectorText.length), i + 1);
      }
    }
  }

  addEventListener('load', () => {
    document.querySelectorAll('[data-pose]').forEach(box => {
      const [names, ...at] = box.dataset.pose.split(' ');
      const held = at.length ? box.querySelector(at.join(' ')) : box.querySelector(':scope > :not(.gal-theme)');
      names.split('+').forEach(name => held?.classList.add('as-' + name));
    });
    for (const sheet of document.styleSheets) repeat(sheet);
  });

  // --- contrast ----------------------------------------------------------------
  // A canvas turns whatever a token says into the color on the screen.
  const canvas = document.createElement('canvas');
  canvas.width = canvas.height = 1;
  const pen = canvas.getContext('2d', { willReadFrequently: true });
  function light(color) {
    pen.fillStyle = color;
    pen.fillRect(0, 0, 1, 1);
    const [r, g, b] = [...pen.getImageData(0, 0, 1, 1).data].map(v => v / 255).map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  }
  document.querySelectorAll('.gal-on').forEach(box => {
    const { color, backgroundColor } = getComputedStyle(box);
    const [low, high] = [light(color), light(backgroundColor)].sort((a, b) => a - b);
    const ratio = (high + 0.05) / (low + 0.05);
    box.querySelector('output').textContent = ratio.toFixed(1);
    box.classList.toggle('is-low', ratio < Number(box.dataset.least));
  });

  // --- the look ----------------------------------------------------------------
  const spot = 'prosa.gallery'; // where the reader was before the page came again
  const [path, y] = (sessionStorage.getItem(spot) ?? '').split(' ');
  if (path === location.pathname) scrollTo(0, Number(y));
  sessionStorage.removeItem(spot);
  const list = document.querySelector('.fleet-list'), here = list?.querySelector('[aria-current]');
  if (here) list.scrollTop = here.offsetTop - list.offsetTop - list.clientHeight / 2;
  const stay = () => sessionStorage.setItem(spot, location.pathname + ' ' + Math.round(scrollY));

  document.addEventListener('change', ev => {
    const form = ev.target.closest('.gal-look');
    if (!form) return;
    stay();
    location.search = new URLSearchParams([...new FormData(form)].filter(([, value]) => value));
  });
  document.addEventListener('click', ev => { if (ev.target.closest('.gal-choice a')) stay(); });

  // --- the markup --------------------------------------------------------------
  document.addEventListener('click', async ev => {
    const button = ev.target.closest('.gal-copy');
    if (!button) return;
    await navigator.clipboard.writeText(button.previousElementSibling.textContent);
    button.textContent = 'Copied';
    setTimeout(() => { button.textContent = 'Copy'; }, 1500);
  });
})();
