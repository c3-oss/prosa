// What a browser would draw around forms, drawn by the site: the question before
// something that cannot be undone, what is wrong with a field, the steps of a
// number and copying. Listeners are delegated, so markup from HTMX works.
(function () {
  'use strict';

  const make = (tag, className, text) => {
    const el = document.createElement(tag);
    el.className = className;
    if (text) el.textContent = text;
    return el;
  };

  // What floats has the theme of what it came from. Outside an open dialog nothing
  // can be pressed.
  window.floor = from => {
    const box = from?.closest('dialog');
    if (box) return box;
    const themed = from?.closest('[data-theme]');
    return themed && themed !== document.documentElement ? themed : document.body;
  };

  // --- a question ----------------------------------------------------------------
  // ask('Revoke it? It stops working.', 'Revoke') answers true or false. The first
  // sentence is the question and the rest says what happens.
  window.ask = (question, yes, danger = true, from = document.activeElement) => new Promise(resolve => {
    const [, first, rest] = question.match(/^(.*?[?？])\s+(.+)$/s) ?? [null, question, ''];
    const box = make('dialog', 'pop ask');
    box.setAttribute('role', 'alertdialog');
    const title = make('h2', '', first), text = make('p', '', rest);
    title.id = 'ask-title';
    text.id = 'ask-text';
    box.setAttribute('aria-labelledby', title.id);
    box.append(title);
    if (rest) {
      box.append(text);
      box.setAttribute('aria-describedby', text.id);
    }
    const buttons = make('div', 'btn-row');
    const no = make('button', 'btn', t('Cancel'));
    const go = make('button', danger ? 'btn btn-danger' : 'btn btn-primary', yes || t('Yes, go on'));
    no.type = go.type = 'button';
    no.autofocus = true;
    buttons.append(go, no);
    box.append(buttons);
    let answer = false;
    go.addEventListener('click', () => { answer = true; box.close(); });
    no.addEventListener('click', () => box.close());
    box.addEventListener('click', ev => { if (ev.target === box) box.close(); }); // beside it
    box.addEventListener('keydown', ev => ev.stopPropagation()); // no shortcut of the page
    box.addEventListener('close', () => { box.remove(); resolve(answer); });
    floor(from).append(box);
    box.showModal();
  });

  let agreed = null; // the form whose question was answered with yes
  document.addEventListener('submit', async ev => {
    const form = ev.target, button = ev.submitter;
    const question = button?.dataset.confirm ?? form.dataset.confirm;
    if (!question || agreed === form) {
      agreed = null;
      return;
    }
    ev.preventDefault();
    ev.stopImmediatePropagation();
    if (!await ask(question, button?.textContent.trim(), true, form) || !form.isConnected) return;
    agreed = form;
    form.requestSubmit(button?.isConnected ? button : undefined);
    agreed = null;
  }, true);

  // --- what is wrong with a field --------------------------------------------------
  let count = 0, heard;

  // For a field that already has the focus, so nothing else is read aloud.
  function say(words) {
    if (!heard?.isConnected) {
      heard = make('p', 'sr-only');
      heard.setAttribute('role', 'alert');
      document.body.append(heard);
    }
    heard.textContent = '';
    requestAnimationFrame(() => { heard.textContent = words; });
  }

  function why(field) {
    const v = field.validity;
    if (v.customError) return field.validationMessage;
    if (v.valueMissing) return field.matches('[type=radio], [type=checkbox], select') ? t('Choose one.') : t('Fill this in.');
    if (field.type === 'date') return v.rangeOverflow ? t('That day is still to come.') : t('Fill this in.');
    if (v.typeMismatch && field.type === 'email') return t('Write an email address, like name@example.com.');
    if (v.typeMismatch) return t('Write a whole address, like https://example.com.');
    if (v.rangeUnderflow) return t('Write {number} or more.', { number: grouped(field.min) });
    if (v.rangeOverflow) return t('Write {number} or less.', { number: grouped(field.max) });
    if (v.stepMismatch && Number(field.step || 1) === 1) return t('Write a whole number.');
    if (v.stepMismatch) return t('The nearest number that fits is {number}.', { number: grouped(nearest(field)) });
    if (v.badInput) return t('Write a number.');
    if (v.tooShort) return tn(field.minLength, 'Write at least {n} letter.|Write at least {n} letters.');
    if (v.tooLong) return tn(field.maxLength, 'Write at most {n} letter.|Write at most {n} letters.');
    return field.title || t('Check what you wrote here.');
  }

  function nearest(field) {
    const by = Number(field.step), from = Number(field.min || field.defaultValue);
    const near = Number((from + Math.round((field.value - from) / by) * by).toFixed(6));
    return field.max !== '' && near > Number(field.max) ? Number((near - by).toFixed(6)) : near;
  }

  const problemOf = field => document.getElementById(field.dataset.problemId);

  function settle(field) {
    const problem = problemOf(field);
    if (!problem) return;
    const others = (field.getAttribute('aria-describedby') ?? '').split(' ').filter(id => id && id !== problem.id);
    if (others.length) field.setAttribute('aria-describedby', others.join(' ')); else field.removeAttribute('aria-describedby');
    field.removeAttribute('aria-invalid');
    delete field.dataset.problemId;
    problem.remove();
  }

  // The words go below the field. They describe it, and are no part of its name.
  function complain(field) {
    settle(field);
    const problem = make('small', 'problem', why(field));
    problem.id = 'problem-' + ++count;
    problem.ariaHidden = 'true';
    const home = field.closest('.field, fieldset');
    (home ?? field.form ?? field.parentElement).append(problem);
    field.dataset.problemId = problem.id;
    field.ariaInvalid = 'true';
    field.setAttribute('aria-describedby', [field.getAttribute('aria-describedby'), problem.id].filter(Boolean).join(' '));
  }

  const isMine = field => !field.matches('.pick > select'); // a dropdown opens its list instead

  document.addEventListener('invalid', ev => {
    const field = ev.target;
    if (!isMine(field)) return;
    ev.preventDefault();
    const same = field.type === 'radio' ? field.form?.elements[field.name][0] ?? field : field;
    if (same === field) complain(field);
    if (field.form && [...field.form.elements].find(one => one.willValidate && !one.validity.valid) !== field) return;
    if (field === document.activeElement) say(why(field)); else field.focus();
  }, true);

  document.addEventListener('input', ev => {
    const field = ev.target;
    const one = field.type === 'radio' ? field.form?.elements[field.name][0] ?? field : field;
    if (!one.dataset?.problemId) return;
    if (one.validity.valid) settle(one); else problemOf(one).textContent = why(one);
  });
  document.addEventListener('reset', ev => [...ev.target.elements].forEach(field => { if (field.dataset.problemId) settle(field); }));

  // --- a number ----------------------------------------------------------------------
  // Two buttons in place of the small arrows. The keys of the field do the same, so
  // Tab passes them by. data-by is how much one press adds.
  function dress(field) {
    if (field.closest('.number')) return;
    const box = make('span', 'number');
    field.replaceWith(box);
    box.append(field);
    for (const [sign, word, by] of [['−', t('Less'), -1], ['+', t('More // of a number'), 1]]) {
      const button = make('button', 'btn btn-quiet btn-icon', sign);
      button.type = 'button';
      button.tabIndex = -1;
      button.ariaLabel = word;
      button.dataset.step = by;
      box.append(button);
    }
  }

  function step(button) {
    const field = button.parentElement.querySelector('input');
    if (field.disabled || field.readOnly) return;
    const before = field.value, by = Number(field.step) || 1;
    const times = Math.max(1, Math.round((Number(field.dataset.by) || by) / by));
    if (field.step === 'any') field.step = by; // stepUp needs one
    if (button.dataset.step > 0) field.stepUp(times); else field.stepDown(times);
    if (field.value === before) return;
    field.dispatchEvent(new Event('input', { bubbles: true }));
    field.dispatchEvent(new Event('change', { bubbles: true }));
  }

  document.addEventListener('click', ev => {
    const button = ev.target.closest('.number [data-step]');
    if (button) step(button);
  });
  // The wheel scrolls the page and leaves the number alone.
  document.addEventListener('wheel', ev => {
    if (ev.target.type === 'number' && ev.target === document.activeElement) ev.target.blur();
  }, { passive: true });

  const numbers = 'input[type=number]';
  const dressAll = root => root.matches?.(numbers) ? dress(root) : root.querySelectorAll(numbers).forEach(dress);
  dressAll(document);
  new MutationObserver(list => list.forEach(change => change.addedNodes.forEach(node => {
    if (node.nodeType === 1) dressAll(node);
  }))).observe(document.documentElement, { childList: true, subtree: true });

  // --- copy --------------------------------------------------------------------------
  // A page without https has no clipboard, and a browser may refuse. The text is then
  // selected for the person to copy.
  document.addEventListener('click', async ev => {
    const button = ev.target.closest('[data-copy]');
    if (!button) return;
    const box = button.parentElement, from = box.querySelector('code');
    let help = box.querySelector('.note');
    try {
      await navigator.clipboard.writeText(from.textContent.trim());
    } catch {
      from.hidden = false; // one that only the button stood for
      getSelection().selectAllChildren(from);
      let words = matchMedia('(pointer: coarse)').matches
        ? t('The browser did not let this page copy. Hold the text and choose Copy.')
        : t('The browser did not let this page copy. The text is selected: press Ctrl+C.');
      if (/^Mac/.test(navigator.platform)) words = words.replace(/Ctrl./, '⌘');
      if (!help) box.append(help = make('p', 'note'));
      help.textContent = words;
      say(words);
      return;
    }
    help?.remove();
    say(t('Copied'));
    if (button.dataset.said) return;
    const words = button.textContent;
    button.dataset.said = 'yes';
    button.textContent = t('Copied');
    setTimeout(() => { button.textContent = words; delete button.dataset.said; }, 1600);
  });
})();
