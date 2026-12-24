// Draws the list of a <select> as the menus of the site. The select keeps its
// value, its look and its place in the form. A button over it takes the pointer
// and the keys. Listeners are delegated, so markup from HTMX or history works.
(function () {
  'use strict';

  if (!HTMLElement.prototype.showPopover) return; // the browser's own list still works

  const LONG = 10; // a longer list gets a field to find an option
  const fold = text => text.toLowerCase().normalize('NFD').replace(/[\u0300-\u036f]/g, '');
  const part = name => document.getElementById('pick-parts').content.querySelector(name).cloneNode(true);
  const phone = matchMedia('(max-width: 760px)');

  const selectOf = button => button.parentElement.querySelector('select');
  const buttonOf = select => select.parentElement.querySelector('.pick-open');
  // A .chooser has a face for each option, in their order.
  const faceOf = option => option?.closest('.chooser')?.querySelector('template')?.content.children[option.index]?.firstElementChild?.cloneNode(true);
  const read = select => {
    const button = buttonOf(select), option = select.selectedOptions[0], face = faceOf(option);
    const before = button.textContent;
    button.textContent = option?.label ?? '';
    button.disabled = select.disabled;
    if (select.closest('.is-face') && button.textContent !== before) button.title = select.ariaLabel + ': ' + button.textContent;
    select.parentElement.querySelector('.pick-face')?.remove();
    if (!face) return;
    const at = document.createElement('span');
    at.className = 'pick-face';
    at.append(face);
    select.before(at);
  };

  // --- the button --------------------------------------------------------------
  let focused = ''; // the button that had the focus, for when its part of the page is drawn again

  function nameOf(select) {
    if (select.ariaLabel) return select.ariaLabel;
    const label = select.labels[0]?.cloneNode(true);
    label?.querySelectorAll('select,button,small').forEach(other => other.remove());
    return label?.textContent.trim() ?? '';
  }

  const changes = new MutationObserver(list => new Set(list.map(change => change.target.closest('select')))
    .forEach(select => { if (select?.closest('.pick')) read(select); }));

  function dress(select) {
    if (select.multiple || select.size > 1 || select.closest('.pick')) return;
    const labels = [...select.labels];
    const name = nameOf(select);
    const pick = part('.pick');
    pick.dataset.name = name;
    const button = pick.querySelector('.pick-open');
    if (select.id) button.id = select.id + '-pick';
    labels.forEach(label => { if (label.htmlFor) label.htmlFor = button.id; });
    if (!labels.length) button.ariaLabel = name;
    for (const about of ['aria-labelledby', 'aria-describedby']) {
      if (select.hasAttribute(about)) button.setAttribute(about, select.getAttribute(about));
    }
    select.replaceWith(pick);
    pick.append(select);
    select.tabIndex = -1;
    select.ariaHidden = 'true';
    read(select);
    changes.observe(select, { childList: true, subtree: true, attributes: true, attributeFilter: ['disabled', 'selected', 'label'] });
    if (button.id && button.id === focused && document.activeElement === document.body) button.focus({ preventScroll: true });
  }

  const dressAll = root => root.querySelectorAll('select').forEach(dress);

  // --- the list ----------------------------------------------------------------
  let open = null; // { button, select, pop, find, items, at }
  let typed = '', typedAt = 0, swallow = false;

  const shown = () => open.items.filter(item => !item.row.hidden);

  function point(item, byKeys) {
    open.at?.row.classList.remove('is-at');
    open.at = item;
    const field = open.find ?? open.button;
    if (!item) return field.removeAttribute('aria-activedescendant');
    item.row.classList.add('is-at');
    open.pop.classList.toggle('by-keys', byKeys);
    field.setAttribute('aria-activedescendant', item.row.id);
    if (byKeys) item.row.scrollIntoView({ block: 'nearest' });
  }

  function place() {
    const { button, pop } = open;
    const at = button.getBoundingClientRect();
    const below = innerHeight - at.bottom - 12, above = at.top - 12;
    pop.style.setProperty('--wide', at.width + 'px');
    pop.style.setProperty('--room', innerHeight + 'px');
    const up = pop.offsetHeight > below && above > below;
    pop.style.setProperty('--room', Math.max(120, up ? above : below) + 'px');
    pop.style.setProperty('--x', Math.max(8, Math.min(at.left, document.documentElement.clientWidth - pop.offsetWidth - 8)) + 'px');
    pop.style.setProperty('--y', (up ? at.top - pop.offsetHeight - 4 : at.bottom + 4) + 'px');
  }

  function show(button, byKeys) {
    if (open) hide();
    const select = selectOf(button);
    const items = [];
    const pop = part('.pick-pop'), list = pop.querySelector('.menu-list'), find = pop.querySelector('.pick-find');
    const name = button.parentElement.dataset.name;
    pop.querySelector('.pick-name').textContent = list.ariaLabel = name;
    find.ariaLabel = t('Find in {menu}', { menu: name });

    const row = option => {
      if (option.hidden || (select.required && !option.value)) return null;
      const item = { option, row: part('.menu-option') };
      item.row.id = 'pick-' + items.length;
      item.row.ariaSelected = String(option.selected);
      if (option.matches(':disabled')) item.row.ariaDisabled = 'true';
      const text = item.row.querySelector('span'), face = faceOf(option), { note } = option.dataset;
      text.textContent = option.label;
      if (note) text.append(Object.assign(document.createElement('small'), { textContent: note }));
      if (face) text.before(face);
      items.push(item);
      return item.row;
    };
    for (const entry of select.children) {
      if (entry.tagName !== 'OPTGROUP') {
        const one = row(entry);
        if (one) list.append(one);
        continue;
      }
      const group = part('[role=group]');
      group.querySelector('.pick-group').textContent = entry.label;
      group.ariaLabel = entry.label;
      group.append(...[...entry.children].map(row).filter(Boolean));
      list.append(group);
    }
    if (!items.length) return;

    open = { button, select, pop, items, at: null, top: button.getBoundingClientRect().top };
    if (items.length > LONG || 'find' in select.dataset) open.find = find; else find.remove();
    floor(button).append(pop);
    pop.showPopover();
    button.ariaExpanded = 'true';
    button.setAttribute('aria-controls', 'pick-list');
    place();
    point(items.find(item => item.option.selected) ?? items[0], true);
    pop.classList.remove('by-keys');
    // Safari gives a pressed button no focus, and the keys follow the focus.
    const search = open.find && (byKeys || matchMedia('(hover: hover)').matches);
    (search ? open.find : button).focus({ preventScroll: true });
  }

  function hide() {
    if (!open) return;
    const { button, pop } = open;
    const within = pop.contains(document.activeElement);
    open = null;
    typed = '';
    button.ariaExpanded = 'false';
    button.removeAttribute('aria-controls');
    button.removeAttribute('aria-activedescendant');
    if (within) button.focus({ preventScroll: true });
    pop.remove();
  }

  function choose(item) {
    if (!item || item.row.ariaDisabled) return;
    const { select } = open;
    const changed = !item.option.selected;
    hide();
    if (!changed) return;
    item.option.selected = true;
    read(select);
    select.dispatchEvent(new Event('input', { bubbles: true }));
    select.dispatchEvent(new Event('change', { bubbles: true }));
  }

  function narrow() {
    const query = fold(open.find.value.trim());
    open.items.forEach(item => { item.row.hidden = !fold(item.option.label + ' ' + (item.option.dataset.note ?? '')).includes(query); });
    open.pop.querySelectorAll('[role=group]').forEach(group => { group.hidden = !group.querySelector('[role=option]:not([hidden])'); });
    const left = shown();
    open.pop.querySelector('.menu-empty').hidden = left.length > 0;
    point(left[0], true);
  }

  // The letters typed in a row lead to the option that starts with them. The
  // same letter again goes to the next one.
  function type(letter) {
    typed = Date.now() - typedAt > 700 ? letter : typed + letter;
    typedAt = Date.now();
    const same = [...typed].every(one => one === typed[0]);
    const word = fold(same ? typed[0] : typed);
    const from = open.items.indexOf(open.at) + (same ? 1 : 0);
    const turn = [...open.items.slice(from), ...open.items.slice(0, from)];
    const found = turn.find(item => fold(item.option.label).startsWith(word));
    if (found) point(found, true);
  }

  // --- keys ----------------------------------------------------------------------
  // Before the other scripts, so a letter is no shortcut and Escape closes only the list.
  document.addEventListener('keydown', ev => {
    const button = ev.target.closest?.('.pick-open');
    if (!button && !(open && open.pop.contains(ev.target))) return;
    if (ev.ctrlKey || ev.metaKey || ev.isComposing) return;
    const letter = ev.key.length === 1 && !ev.altKey ? ev.key : '';
    const done = () => { ev.preventDefault(); ev.stopPropagation(); };

    if (!open) {
      if (!({ Enter: 1, ArrowDown: 1, ArrowUp: 1, F4: 1 })[ev.key] && !letter) return;
      done();
      show(button, true);
      if (!open || !letter || letter === ' ') return;
      if (!open.find) return type(letter);
      open.find.value = letter;
      return narrow();
    }

    const act = { Escape: 'leave', Enter: 'take', Tab: 'go' }[ev.key];
    const rows = shown();
    const at = rows.indexOf(open.at);
    const to = {
      ArrowDown: at + 1, ArrowUp: at - 1, PageDown: at + 8, PageUp: at - 8,
      ...(!open.find && { Home: 0, End: rows.length - 1 }),
    }[ev.key];
    if (to !== undefined) {
      done();
      point(rows[Math.max(0, Math.min(rows.length - 1, to))], true);
    } else if (act === 'leave') {
      done();
      hide();
    } else if (act === 'take' || (letter === ' ' && !open.find && Date.now() - typedAt > 700)) {
      done();
      choose(open.at);
    } else if (act === 'go') {
      const from = open.button;
      choose(open.at);
      hide();
      if (from.isConnected) from.focus({ preventScroll: true });
    } else if (letter) {
      ev.stopPropagation();
      if (ev.target === open.find) return;
      ev.preventDefault();
      if (!open.find) return type(letter);
      open.find.focus({ preventScroll: true });
      open.find.value += letter;
      narrow();
    }
  }, true);

  // --- pointer -------------------------------------------------------------------
  document.addEventListener('pointerdown', ev => {
    swallow = false;
    if (!open || open.pop.contains(ev.target) || open.button.contains(ev.target)) return;
    hide();
    swallow = true; // this press only puts the list away
  }, true);

  document.addEventListener('click', ev => {
    if (swallow && ev.detail) {
      swallow = false;
      ev.preventDefault();
      ev.stopPropagation();
      return;
    }
    const button = ev.target.closest('.pick-open');
    if (button) {
      ev.preventDefault();
      if (open?.button === button) hide(); else show(button);
      return;
    }
    if (open?.pop.contains(ev.target)) {
      const row = ev.target.closest('[role=option]');
      if (row) choose(open.items.find(item => item.row === row));
      return;
    }
    const label = ev.target.closest('label');
    if (label?.control?.matches('.pick-open') && !ev.target.closest('a, button, input')) {
      ev.preventDefault();
      label.control.focus();
    }
  }, true);

  // A press in the list leaves the focus where it is.
  document.addEventListener('mousedown', ev => {
    if (open?.pop.contains(ev.target) && !ev.target.closest('input')) ev.preventDefault();
  });

  document.addEventListener('pointermove', ev => {
    if (!open || ev.pointerType === 'touch') return;
    const row = ev.target.closest?.('[role=option]');
    if (row && row !== open.at?.row) point(open.items.find(item => item.row === row), false);
  });

  document.addEventListener('input', ev => { if (open && ev.target === open.find) narrow(); });

  document.addEventListener('focusin', ev => {
    if (ev.target.matches('.pick > select')) return buttonOf(ev.target).focus({ preventScroll: true });
    const button = ev.target.closest('.pick-open');
    focused = button?.id ?? '';
    if (button) read(selectOf(button));
    if (open && ev.target !== open.button && !open.pop.contains(ev.target)) hide();
  });

  document.addEventListener('scroll', ev => {
    // The scroll that brought the button into view ends after the list opened.
    if (open && !phone.matches && !open.pop.contains(ev.target) && open.button.getBoundingClientRect().top !== open.top) hide();
  }, { capture: true, passive: true });
  let width = innerWidth;
  addEventListener('resize', () => {
    if (width !== innerWidth) hide(); // a keyboard on the screen changes only the height
    width = innerWidth;
  });
  addEventListener('blur', hide);

  // --- the form --------------------------------------------------------------------
  document.addEventListener('change', ev => { if (ev.target.matches('.pick > select')) read(ev.target); }, true);
  document.addEventListener('change', ev => { if (ev.target.matches('.chooser[data-send] select')) ev.target.form.requestSubmit(); });
  document.addEventListener('reset', ev => {
    setTimeout(() => ev.target.querySelectorAll('.pick > select').forEach(read));
  });
  // A choice that is missing opens its list, if nothing before it is missing too.
  document.addEventListener('invalid', ev => {
    if (!ev.target.matches('.pick > select')) return;
    ev.preventDefault();
    if (ev.target.form && [...ev.target.form.elements].find(field => field.willValidate && !field.validity.valid) !== ev.target) return;
    const button = buttonOf(ev.target);
    button.focus();
    show(button);
  }, true);

  document.addEventListener('htmx:beforeHistorySave', hide);
  dressAll(document);
  new MutationObserver(list => {
    if (open && !open.button.isConnected) hide();
    list.forEach(change => change.addedNodes.forEach(node => {
      if (node.nodeType !== 1) return;
      if (node.tagName === 'SELECT') dress(node); else dressAll(node);
    }));
  }).observe(document.documentElement, { childList: true, subtree: true });
})();
