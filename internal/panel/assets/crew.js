// The forms of agents and skills: the face shows what was chosen, and a folder
// can be looked at before it is sent.
(function () {
  'use strict';

  // --- the face ------------------------------------------------------------------
  function drawFace(form) {
    const { drawing, color, runs_on: on } = form.elements;
    const shown = form.querySelector('[data-face] .face-art');
    if (!shown || !drawing || !color) return;
    const paint = 'var(--chart-' + (Number(color.value) || 1) + ')';
    form.querySelectorAll('.face-art').forEach(svg => { svg.style.color = paint; });
    const chosen = form.querySelector('[name="drawing"]:checked')?.parentElement.querySelector('.face-art');
    if (chosen) shown.replaceChildren(...[...chosen.childNodes].map(node => node.cloneNode(true)));
    form.querySelector('[data-face] use')?.setAttribute('href', '#mark-' + on.value);
  }

  const forms = () => document.querySelectorAll('form[data-crew]');
  document.addEventListener('change', ev => {
    if (['drawing', 'color', 'runs_on'].includes(ev.target.name)) drawFace(ev.target.form);
  });
  // The browser may bring back what was chosen before.
  window.addEventListener('pageshow', () => forms().forEach(drawFace));

  // --- sending once ------------------------------------------------------------------
  document.addEventListener('submit', ev => {
    if (!ev.target.matches('form[data-crew]') || ev.defaultPrevented) return;
    if (ev.target.ariaBusy) ev.preventDefault();
    ev.target.ariaBusy = 'true';
  });
  window.addEventListener('pageshow', () => forms().forEach(form => { form.ariaBusy = null; }));

  // --- a skill that goes on or off ----------------------------------------------------
  document.addEventListener('prosa:sent', ev => {
    const said = ev.target.matches('.skill-list form') && document.getElementById('switch-said');
    if (!said) return;
    const on = ev.detail.has('on');
    said.textContent = on ? t('Saved. {skill} is on.', { skill: ev.target.dataset.name }) : t('Saved. {skill} is off.', { skill: ev.target.dataset.name });
  });

  // --- a folder ------------------------------------------------------------------------
  const most = 1 << 20, mostFiles = 60;
  const brought = new WeakMap(); // by form: [{path, file}]

  const hidden = path => path.split('/').some(part => part.startsWith('.'));
  const size = n => {
    let unit = 0;
    for (; n >= 1024 && unit < 2; unit++) n /= 1024;
    return new Intl.NumberFormat(document.documentElement.lang, { maximumFractionDigits: unit && n < 10 ? 1 : 0 }).format(n) + ' ' + ['B', 'KB', 'MB'][unit];
  };

  function problem(form, words) {
    const box = form.querySelector('[data-problem]');
    box.hidden = !words;
    box.textContent = words || '';
  }

  function wrongWith(files) {
    if (!files.length) return t('There is nothing in this folder that can be sent.');
    if (files.length > mostFiles || files.reduce((sum, { file }) => sum + file.size, 0) > most) return t('This is more than a skill can hold. It has up to 60 files and 1 MB in all.');
    if (!(files.length === 1 && /\.md$/i.test(files[0].path)) && !files.some(({ path }) => path.split('/').pop() === 'SKILL.md')) return t('There is no SKILL.md in it.');
    return '';
  }

  function take(form, all) {
    // The folder itself may be hidden, such as one that an agent has its skills in.
    const files = all.filter(({ path }) => !hidden(path.split('/').slice(1).join('/') || path)).sort((a, b) => a.path.localeCompare(b.path));
    brought.set(form, files);
    form.querySelectorAll('[type="file"]').forEach(field => { field.value = ''; });
    const box = form.querySelector('[data-chosen]');
    box.replaceChildren();
    problem(form, wrongWith(files));
    if (!files.length) return;
    const head = document.createElement('p'), list = document.createElement('ul');
    head.textContent = tn(files.length, '{n} file, {size}|{n} files, {size}', { size: size(files.reduce((sum, { file }) => sum + file.size, 0)) });
    list.className = 'skill-chosen';
    list.dataset.more = '10';
    files.slice(0, mostFiles).forEach(({ path, file }) => {
      const item = document.createElement('li'), small = document.createElement('small');
      small.textContent = size(file.size);
      item.append(path, ' ', small);
      list.append(item);
    });
    box.append(head, list);
    form.querySelector('[type="submit"]').focus({ preventScroll: true });
  }

  document.addEventListener('change', ev => {
    const form = ev.target.closest?.('form[data-bring]');
    if (!form || ev.target.type !== 'file' || !ev.target.files.length) return;
    take(form, [...ev.target.files].map(file => ({ path: file.webkitRelativePath || file.name, file })));
  });

  // --- dropping one ----------------------------------------------------------------------
  const ask = (entry, what) => new Promise((done, failed) => entry[what](done, failed));

  async function within(entry, path, out) {
    if (out.length > 1000) return; // this is no skill, and nobody waits for all of it
    if (entry.isFile) {
      out.push({ path: path + entry.name, file: await ask(entry, 'file') });
      return;
    }
    if (path && entry.name.startsWith('.')) return;
    const reader = entry.createReader();
    for (;;) {
      const some = await ask(reader, 'readEntries');
      if (!some.length) return;
      for (const one of some) await within(one, path + entry.name + '/', out);
    }
  }

  const over = () => document.querySelector('form[data-bring]');
  document.addEventListener('dragover', ev => {
    const form = ev.dataTransfer?.types.includes('Files') && over();
    document.querySelectorAll('form[data-bring]').forEach(one => one.classList.toggle('is-over', one === form));
    if (form) ev.preventDefault();
  });
  document.addEventListener('dragleave', ev => { if (!ev.relatedTarget) document.querySelectorAll('.is-over').forEach(form => form.classList.remove('is-over')); });
  document.addEventListener('drop', async ev => {
    const form = over();
    if (!form || !ev.dataTransfer.files.length) return;
    ev.preventDefault();
    form.classList.remove('is-over');
    const entries = [...ev.dataTransfer.items].map(item => item.webkitGetAsEntry?.()).filter(Boolean), files = [...ev.dataTransfer.files], out = [];
    try {
      for (const entry of entries) await within(entry, '', out);
      take(form, entries.length ? out : files.map(file => ({ path: file.name, file })));
    } catch {
      problem(form, t('This folder could not be read. Try to choose it with the button.'));
    }
  });

  document.addEventListener('submit', async ev => {
    const form = ev.target;
    if (!form.matches('form[data-bring]')) return;
    ev.preventDefault();
    if (form.ariaBusy) return;
    const files = brought.get(form);
    const wrong = files ? wrongWith(files) : t('Choose a folder first.');
    if (wrong) return problem(form, wrong);
    problem(form);
    form.ariaBusy = 'true';
    const button = form.querySelector('[type="submit"]'), body = new FormData();
    button.classList.add('is-used');
    ['csrf', 'version'].forEach(name => body.set(name, form.elements[name].value));
    files.forEach(({ path, file }) => body.append('files', file, path));
    const answer = await fetch(form.action, { method: 'POST', redirect: 'manual', headers: { 'HX-Request': 'true' }, body }).catch(() => null);
    form.ariaBusy = null;
    button.classList.remove('is-used');
    const to = answer?.status === 204 && answer.headers.get('HX-Redirect');
    if (to) return location.assign(to);
    problem(form, answer?.status === 409 ? (await answer.text()).trim() : t('This was not sent. Your login may have changed, or the panel does not answer.'));
  });
})();
