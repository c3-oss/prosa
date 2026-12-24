// The calendar behind "Go to a day". The arrow keys move by day and week, Page Up
// and Page Down by month, and a day can be written too. .day-pick has the last day
// in data-max and the first day of the week in data-week.
(function () {
  'use strict';

  const lang = document.documentElement.lang;
  const write = options => day => new Intl.DateTimeFormat(lang, { timeZone: 'UTC', ...options }).format(day);
  const monthName = write({ month: 'long', year: 'numeric' });
  const wholeDay = write({ weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });
  const shortDay = write({ day: '2-digit', month: '2-digit', year: 'numeric' });
  const weekday = write({ weekday: 'long' }), initial = write({ weekday: 'narrow' });
  const order = new Intl.DateTimeFormat(lang, { timeZone: 'UTC', day: 'numeric', month: 'numeric', year: 'numeric' })
    .formatToParts(0).map(one => one.type).filter(type => type !== 'literal');

  const iso = ['year', 'month', 'day'];

  const read = text => new Date(text + 'T00:00:00Z');
  const code = day => day.toISOString().slice(0, 10);
  const plus = (day, n) => new Date(day.getTime() + n * 864e5);
  // The same day of another month, or its last one.
  const months = (day, n) => {
    const first = new Date(Date.UTC(day.getUTCFullYear(), day.getUTCMonth() + n, 1));
    const last = new Date(Date.UTC(first.getUTCFullYear(), first.getUTCMonth() + 1, 0)).getUTCDate();
    return plus(first, Math.min(day.getUTCDate(), last) - 1);
  };

  const earliest = read('1970-01-01');
  const within = (day, last) => day <= last ? (day < earliest ? earliest : day) : last; // no date is the last day

  let open = null; // { form, pop, at, last }

  const make = (tag, className, text) => {
    const el = document.createElement(tag);
    if (className) el.className = className;
    if (text) el.textContent = text;
    return el;
  };
  const iconButton = (form, label, by) => {
    const button = make('button', 'btn btn-quiet btn-icon');
    button.type = 'button';
    button.append(form.querySelector(`template[data-by="${by}"]`).content.cloneNode(true));
    button.ariaLabel = button.title = label;
    button.dataset.months = by;
    return button;
  };

  function draw() {
    const { form, pop, at, last } = open;
    const chosen = form.querySelector('[data-day]').value, today = form.dataset.max;
    pop.querySelector('h2').textContent = monthName(at);
    pop.querySelector('[data-months="-1"]').disabled = code(at).slice(0, 7) === code(earliest).slice(0, 7);
    pop.querySelector('[data-months="1"]').disabled = code(at).slice(0, 7) === code(last).slice(0, 7);
    const first = plus(at, 1 - at.getUTCDate());
    const start = plus(first, -((first.getUTCDay() - Number(form.dataset.week) + 7) % 7));
    const body = make('tbody');
    for (let week = start; week <= first || week.getUTCMonth() === at.getUTCMonth(); week = plus(week, 7)) {
      const row = body.insertRow();
      for (let i = 0; i < 7; i++) {
        const day = plus(week, i), cell = row.insertCell();
        if (day.getUTCMonth() !== at.getUTCMonth()) continue;
        const button = make('button', 'day-one', String(day.getUTCDate()));
        button.type = 'button';
        button.dataset.date = code(day);
        button.ariaLabel = wholeDay(day);
        button.tabIndex = code(day) === code(at) ? 0 : -1;
        button.disabled = day > last;
        if (code(day) === today) button.ariaCurrent = 'date';
        if (code(day) === chosen) cell.ariaSelected = 'true';
        cell.append(button);
      }
    }
    pop.querySelector('tbody').replaceWith(body);
  }

  function go(day, focus) {
    open.at = within(day, open.last);
    draw();
    if (focus || open.pop.querySelector('[data-months]:disabled:focus')) open.pop.querySelector('.day-one[tabindex="0"]').focus();
  }

  function build(form) {
    const pop = make('div', 'pop menu-pop day-pop');
    pop.popover = 'auto';
    pop.setAttribute('role', 'dialog');
    pop.ariaLabel = t('Choose a day');
    const head = make('header');
    const name = make('h2');
    name.ariaLive = 'polite';
    head.append(iconButton(form, t('Previous month'), -1), name, iconButton(form, t('Next month'), 1));
    const table = make('table');
    table.setAttribute('role', 'grid');
    const names = table.createTHead().insertRow();
    for (let i = 0; i < 7; i++) {
      const day = plus(read('2023-01-01'), Number(form.dataset.week) + i); // a Sunday
      const cell = make('th', '', initial(day));
      cell.scope = 'col';
      cell.abbr = weekday(day);
      names.append(cell);
    }
    table.append(make('tbody'));
    const field = make('label', 'field');
    const input = make('input', 'input');
    input.placeholder = shortDay(open.last);
    input.inputMode = 'numeric';
    input.autocomplete = 'off';
    input.addEventListener('input', () => {
      input.setCustomValidity('');
      const day = /^\d{8}$/.test(input.value) && written(input.value);
      if (day) input.value = shortDay(day);
    });
    field.append(make('span', '', t('Or write it')), input);
    pop.append(head, table, field);
    return pop;
  }

  function place() {
    const { button, pop } = open, at = button.getBoundingClientRect();
    const up = at.bottom + 4 + pop.offsetHeight > innerHeight && at.top - 4 > pop.offsetHeight;
    const y = up ? at.top - pop.offsetHeight - 4 : Math.max(8, Math.min(at.bottom + 4, innerHeight - pop.offsetHeight - 8));
    pop.style.setProperty('--x', Math.max(8, Math.min(at.left, document.documentElement.clientWidth - pop.offsetWidth - 8)) + 'px');
    pop.style.setProperty('--y', y + 'px');
  }

  function choose(date) {
    const { form, pop } = open;
    form.querySelector('[data-day]').value = date;
    pop.querySelector('input').setCustomValidity('');
    pop.hidePopover();
    form.requestSubmit();
  }

  const written = text => {
    const digits = text.match(/\d+/g) ?? [], size = digits[0]?.length;
    if (digits.length === 3) return dayOf(size === 4 ? iso : order, digits);
    if (digits.length !== 1 || (size !== 6 && size !== 8)) return null;
    // The keyboard of a phone may have digits alone: 12232026.
    const cut = types => {
      let at = 0;
      return types.map(type => digits[0].slice(at, at += type === 'year' ? size - 4 : 2));
    };
    return dayOf(order, cut(order)) ?? (size === 8 ? dayOf(iso, cut(iso)) : null);
  };
  function dayOf(types, digits) {
    const part = Object.fromEntries(types.map((type, i) => [type, Number(digits[i])]));
    if (digits[types.indexOf('year')].length <= 2) part.year += 2000;
    const day = new Date(Date.UTC(part.year, part.month - 1, part.day));
    return part.year >= 1970 && day.getUTCMonth() === part.month - 1 && day.getUTCDate() === part.day ? day : null;
  }

  function take(input) {
    const day = written(input.value);
    const problem = !day ? t('Write a day like {example}.', { example: shortDay(open.last) })
      : day > open.last ? t('That day is still to come.') : '';
    if (!problem) return choose(code(day));
    input.setCustomValidity(problem);
    input.reportValidity(); // fields.js writes it below the field
  }

  // Without the Popover API the form shows its field, and the button sends it.
  function plain(button) {
    const field = button.form.querySelector('[data-day]');
    Object.assign(field, { type: 'date', max: button.form.dataset.max, required: true, className: 'input', ariaLabel: t('Choose a day') });
    button.removeAttribute('aria-haspopup');
    button.removeAttribute('aria-expanded');
    button.form.classList.add('btn-row');
    button.type = 'submit';
    field.focus();
  }

  document.addEventListener('click', ev => {
    const button = ev.target.closest('.day-pick > .btn');
    if (button?.type === 'submit') return;
    if (button) {
      if (!button.showPopover) {
        ev.preventDefault(); // it sends from the next press on
        return plain(button);
      }
      if (open?.pop.matches(':popover-open')) return open.pop.hidePopover();
      const form = button.form, last = read(form.dataset.max), chosen = form.querySelector('[data-day]').value;
      open = { form, button, last, at: within(read(chosen), last) };
      const pop = open.pop = build(form);
      pop.addEventListener('toggle', state => {
        if (state.newState === 'open') return;
        button.ariaExpanded = 'false';
        pop.remove();
        if (open?.pop === pop) open = null;
      });
      form.append(pop);
      draw();
      pop.showPopover({ source: button });
      place();
      button.ariaExpanded = 'true';
      pop.querySelector('.day-one[tabindex="0"]').focus({ preventScroll: true });
      return;
    }
    if (!open?.pop.contains(ev.target)) return;
    const step = ev.target.closest('[data-months]'), day = ev.target.closest('.day-one');
    if (step) go(months(open.at, Number(step.dataset.months)));
    if (day) choose(day.dataset.date);
  });

  document.addEventListener('keydown', ev => {
    if (!open?.pop.contains(ev.target)) return;
    ev.stopPropagation(); // no shortcut of the page
    if (ev.target.matches('input')) {
      if (ev.key !== 'Enter') return;
      ev.preventDefault();
      return take(ev.target);
    }
    if (!ev.target.matches('.day-one') || ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const { at, form } = open, inWeek = (at.getUTCDay() - Number(form.dataset.week) + 7) % 7;
    const to = {
      ArrowLeft: () => plus(at, -1), ArrowRight: () => plus(at, 1), ArrowUp: () => plus(at, -7), ArrowDown: () => plus(at, 7),
      Home: () => plus(at, -inWeek), End: () => plus(at, 6 - inWeek),
      PageUp: () => months(at, ev.shiftKey ? -12 : -1), PageDown: () => months(at, ev.shiftKey ? 12 : 1),
    }[ev.key];
    if (!to) return;
    ev.preventDefault();
    go(to(), true);
  }, true);

  addEventListener('resize', () => { if (open) place(); });
  document.addEventListener('scroll', ev => {
    if (open && matchMedia('(min-width: 761px)').matches && !open.pop.contains(ev.target)) place();
  }, { capture: true, passive: true });
})();
