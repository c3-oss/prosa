// Menus, find-as-you-type lists, long-list folding, relief cells and the
// device rename form. Every listener is delegated, so markup that HTMX swaps
// in or restores from history works without rebinding.
(function () {
  'use strict';

  // --- relief cells ----------------------------------------------------------
  // One cell takes the Tab key and the arrows move from there.
  document.addEventListener('keydown', ev => {
    const cell = ev.target.closest?.('[data-right] .relief');
    if (!cell || ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const grid = cell.closest('[data-right]');
    const cells = [...grid.querySelectorAll('.relief')];
    let right = Number(grid.dataset.right), down = Number(grid.dataset.down);
    if (getComputedStyle(grid).getPropertyValue('--upright') === '1') [right, down] = [down, -right];
    const step = {
      ArrowRight: right, ArrowLeft: -right, ArrowDown: down, ArrowUp: -down, Home: -cells.length, End: cells.length,
    }[ev.key];
    if (!step) return;
    ev.preventDefault();
    const at = cells.indexOf(cell);
    const next = cells[ev.key.startsWith('Arrow') ? at + step : Math.min(cells.length - 1, Math.max(0, at + step))];
    if (!next) return;
    cell.tabIndex = -1;
    next.tabIndex = 0;
    next.focus();
  });

  // --- menus -----------------------------------------------------------------
  const chosen = menu => Array.from(menu.querySelectorAll('input[type=checkbox]'), box => box.checked).join();

  document.addEventListener('toggle', ev => {
    const menu = ev.target;
    if (!menu.matches?.('details[data-popup]')) return;
    if (menu.open) {
      document.querySelectorAll('details[data-popup][open]').forEach(other => {
        if (other !== menu) other.open = false;
      });
      menu.dataset.before = chosen(menu);
      const pop = menu.querySelector('.menu-pop');
      if (pop) {
        pop.style.left = '';
        const over = pop.getBoundingClientRect().right - document.documentElement.clientWidth + 12;
        if (over > 0 && getComputedStyle(pop).position === 'absolute') pop.style.left = -over + 'px';
      }
      if (matchMedia('(hover: hover)').matches) menu.querySelector('.menu-find')?.focus();
      return;
    }
    if (menu.dataset.param && menu.dataset.before !== chosen(menu)) menu.closest('form').requestSubmit();
  }, true);

  document.addEventListener('click', ev => {
    const inside = ev.target.closest('details[data-popup]');
    document.querySelectorAll('details[data-popup][open]').forEach(menu => {
      if (menu !== inside) menu.open = false;
    });
    const clear = ev.target.closest('.menu-clear');
    if (clear) {
      clear.closest('.menu').querySelectorAll('input[type=checkbox]').forEach(box => { box.checked = false; });
    }
  });

  // A menu in a form of People names what is ticked.
  document.addEventListener('change', ev => {
    const menu = ev.target.closest?.('.pick-many');
    if (!menu) return;
    const names = Array.from(menu.querySelectorAll(':checked'), box => box.parentElement.textContent.trim());
    menu.querySelector('.menu-value').textContent = names.join(', ') || menu.dataset.none;
  });

  // Runs before keyboard.js so Escape closes a menu and leaves the session open.
  document.addEventListener('keydown', ev => {
    if (ev.key !== 'Escape') return;
    const menu = document.querySelector('details[data-popup][open]');
    if (!menu) return;
    ev.preventDefault();
    menu.open = false;
    menu.querySelector('summary').focus();
  }, true);

  // --- find as you type --------------------------------------------------------
  const fold = text => text.toLowerCase().normalize('NFD').replace(/[\u0300-\u036f]/g, '');

  function find(input) {
    const query = fold(input.value.trim());
    if (input.matches('.menu-find')) {
      input.closest('.menu').querySelectorAll('.menu-option').forEach(option => {
        option.hidden = !fold(option.textContent).includes(query);
      });
      return;
    }
    const list = document.querySelector(input.dataset.findIn);
    if (!list) return;
    list.querySelectorAll('.show-more').forEach(button => button.remove());
    let found = 0;
    list.querySelectorAll('[data-find]').forEach(item => {
      item.hidden = !fold(item.dataset.find).includes(query);
      if (!item.hidden) found += 1;
    });
    list.querySelectorAll('[data-find-group]').forEach(group => {
      group.hidden = !group.querySelector('[data-find]:not([hidden])');
    });
    const none = list.parentElement.querySelector('.find-empty');
    if (none) none.hidden = found > 0;
  }

  document.addEventListener('input', ev => {
    if (ev.target.matches('.menu-find, [data-find-in]')) find(ev.target);
  });
  document.addEventListener('keydown', ev => {
    if (ev.key !== 'Enter' || !ev.target.matches?.('.menu-find, [data-find-in]')) return;
    ev.preventDefault();
    if (ev.target.matches('.menu-find')) {
      const only = ev.target.closest('.menu').querySelectorAll('.menu-option:not([hidden]) input');
      if (only.length === 1) only[0].checked = !only[0].checked;
      return;
    }
    if (ev.target.value.trim()) {
      document.querySelector(ev.target.dataset.findIn)?.querySelector('[data-find]:not([hidden]) a')?.click();
    }
  });

  // --- long lists --------------------------------------------------------------
  function foldLists(root) {
    root.querySelectorAll('[data-more]').forEach(list => {
      const limit = Number(list.dataset.more);
      list.removeAttribute('data-more');
      const rest = Array.from(list.children).slice(limit);
      if (rest.length < 2) return;
      rest.forEach(item => { item.hidden = true; });
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'btn show-more';
      button.textContent = tn(rest.length, 'Show {n} more|Show {n} more');
      (list.closest('table') || list).after(button);
    });
  }

  function unfold(button) {
    const list = button.previousElementSibling;
    const items = Array.from((list.tBodies?.[0] || list).children);
    const first = items.find(item => item.hidden);
    items.forEach(item => { item.hidden = false; });
    button.remove();
    return first;
  }

  // Shows the rest of the list that el is folded away in.
  window.revealInList = el => {
    const button = el.closest('[hidden]')?.closest('ol, ul, table')?.nextElementSibling;
    if (button?.matches('.show-more')) unfold(button);
  };

  document.addEventListener('click', ev => {
    const button = ev.target.closest('.show-more');
    if (button) unfold(button)?.querySelector('a')?.focus({ preventScroll: true });
  });

  foldLists(document);
  document.addEventListener('htmx:afterSwap', ev => foldLists(ev.target));

  // --- tables in the order of a column -----------------------------------------
  // What a cell is worth. data-worth has the amount where the text rounds it, and
  // is empty for n/a, which comes last. Other texts are whole numbers, whatever
  // the language puts between their digits.
  function worth(cell) {
    return parseFloat(cell.dataset.worth ?? cell.textContent.replace(/\D/g, ''));
  }

  // Bars that stand beside the numbers show the column that gives the order.
  function drawBars(rows, at) {
    const values = rows.map(row => worth(row.cells[at]) || 0), most = Math.max(...values);
    rows.forEach((row, i) => {
      const bar = row.querySelector('.bar:only-child');
      if (!bar) return;
      bar.hidden = !most;
      if (most) bar.style.width = 100 * values[i] / most + '%';
    });
  }

  function sortBy(head) {
    const table = head.closest('table'), body = table.tBodies[0], at = head.cellIndex;
    const byNumber = head.matches('.n') || at > 0;
    const down = head.ariaSort ? head.ariaSort !== 'descending' : byNumber;
    const rows = [...body.rows], shown = rows.filter(row => !row.hidden).length;
    rows.sort((a, b) => {
      const [x, y] = [a, b].map(row => (byNumber ? worth(row.cells[at]) : row.cells[at].textContent.trim()));
      if (!byNumber) return (down ? -1 : 1) * x.localeCompare(y, document.documentElement.lang);
      return Number.isNaN(x) - Number.isNaN(y) || (down ? y - x : x - y);
    });
    rows.forEach((row, i) => { row.hidden = i >= shown; });
    body.append(...rows);
    if (byNumber) drawBars(rows, at);
    table.querySelectorAll('[aria-sort]').forEach(other => other.removeAttribute('aria-sort'));
    head.ariaSort = down ? 'descending' : 'ascending';
  }

  // The server's order is by the first column whose numbers only go down.
  function sortable(root) {
    root.querySelectorAll('table[data-sort]').forEach(table => {
      table.removeAttribute('data-sort');
      const rows = [...table.tBodies[0].rows];
      if (rows.length < 2) return;
      let found = false;
      [...table.tHead.rows[0].cells].forEach((head, at) => {
        if (!head.textContent) return;
        const button = document.createElement('button');
        button.type = 'button';
        button.className = 'th-sort';
        button.append(...head.childNodes);
        head.append(button);
        if (found || at === 0) return;
        const values = rows.map(row => worth(row.cells[at]));
        found = values.every((v, i) => !i || !(v > values[i - 1]));
        if (found) head.ariaSort = 'descending';
      });
    });
  }

  document.addEventListener('click', ev => {
    const button = ev.target.closest('.th-sort');
    if (button) sortBy(button.parentElement);
  });

  sortable(document);

  // --- pick a day ----------------------------------------------------------------
  document.addEventListener('click', ev => {
    const button = ev.target.closest('.day-pick .btn');
    if (!button || button.type === 'submit') return;
    const field = button.form.querySelector('[type=date]');
    try {
      field.showPicker();
    } catch { // no picker here: the date is typed
      ev.preventDefault();
      button.form.classList.add('is-plain');
      button.type = 'submit';
      field.tabIndex = 0;
      field.focus();
    }
  });

  document.addEventListener('change', ev => {
    const field = ev.target;
    if (field.matches('.day-pick:not(.is-plain) [type=date]') && field.value) field.form.requestSubmit();
  });

  // --- how a page is shown -------------------------------------------------------
  // One at a time for each kind, so the last choice wins.
  const wanted = {}, saving = {};

  async function save(name, value) {
    if (wanted[name] !== value) return;
    const csrf = document.querySelector('input[name=csrf]')?.value || '';
    const answer = await fetch('/settings/keep', {
      method: 'POST', keepalive: true, redirect: 'manual', body: new URLSearchParams({ name, value, csrf }),
    }).catch(() => null);
    if (answer?.status === 204) return failures.settle(name);
    if (wanted[name] !== value) return;
    if (answer?.type === 'opaqueredirect' || answer?.status === 403) {
      failures.say(name, t('This was not saved, because your login changed.'), () => location.reload(), t('Reload'));
    } else failures.say(name, t('This was not saved.'), () => keep(name, value));
  }

  function keep(name, value) {
    wanted[name] = value;
    failures.settle(name);
    saving[name] = (saving[name] || Promise.resolve()).then(() => save(name, value));
  }

  document.addEventListener('click', ev => {
    const chosen = ev.target.closest('[data-keep]');
    if (chosen) keep(...chosen.dataset.keep.split('='));
    const fold = ev.target.closest('[data-fold]');
    if (!fold) return;
    const open = fold.getAttribute('aria-expanded') !== 'true';
    fold.setAttribute('aria-expanded', String(open));
    document.getElementById(fold.getAttribute('aria-controls')).classList.toggle('is-folded', !open);
    keep(fold.dataset.fold, open ? 'open' : 'folded');
  });

  // --- parts folded away on narrow screens -------------------------------------
  document.addEventListener('click', ev => {
    const toggle = ev.target.closest('.sp-about-toggle, .feed-toggle');
    if (!toggle) return;
    const open = toggle.matches('.feed-toggle')
      ? toggle.closest('.feed-head').classList.toggle('is-filtering')
      : toggle.closest('.sp').classList.toggle('is-about');
    toggle.setAttribute('aria-expanded', String(open));
  });

  // --- actions that cannot be undone ----------------------------------------------
  document.addEventListener('submit', ev => {
    const question = ev.target.dataset.confirm;
    if (question && !window.confirm(question)) ev.preventDefault();
  });

  // --- one saved setting ---------------------------------------------------------
  document.addEventListener('alpine:init', () => {
    const changed = 'prosa.language-changed'; // the page reloads in the new language
    Alpine.data('setting', (field, saved) => {
      let queue = Promise.resolve();
      let last = 0;
      const show = value => { if (field === 'theme' || field === 'shape') document.documentElement.dataset[field] = value; };
      const send = (value, csrf) => fetch('/settings/' + field, {
        method: 'POST',
        redirect: 'manual',
        headers: { 'HX-Request': 'true' },
        body: new URLSearchParams({ [field]: value, csrf }),
      }).then(response => {
        if (response.status === 204) return '';
        if (response.status === 403) return t('Not saved. Reload the page.');
        return response.type === 'opaqueredirect' ? t('Not saved. Reload the page to log in.') : t('Not saved. Try again.');
      }, () => t('Not saved. Try again.'));

      // A new language loads the page, so the arrow keys only look around: Enter
      // or the space bar chooses.
      let looking = false;
      const check = (root, value) => { root.querySelector(`input[value="${value}"]`).checked = true; };

      return {
        status: '',
        explore(ev) {
          if (ev.key.startsWith('Arrow')) looking = true;
          else if (looking && (ev.key === 'Enter' || ev.key === ' ')) {
            ev.preventDefault();
            looking = false;
            if (ev.target.value !== saved) this.save(ev.target.value);
          }
        },
        leave(ev) {
          if (!looking || this.$root.contains(ev.relatedTarget)) return;
          this.stay();
        },
        stay() {
          if (looking) check(this.$root, saved);
          looking = false;
          this.status = '';
        },
        init() {
          if (field !== 'language' || !takeNote(changed)) return;
          this.status = t('Saved');
          this.$root.querySelector('input:checked').focus({ preventScroll: true });
        },
        save(value) {
          if (looking) {
            this.status = value === saved ? '' : t('Press Enter to choose it.');
            return;
          }
          const turn = ++last;
          const root = this.$root;
          show(value);
          this.status = t('Saving…');
          // One at a time, so the server keeps the last choice.
          queue = queue.catch(() => {}).then(async () => {
            const problem = await send(value, root.dataset.csrf);
            if (!problem) saved = value;
            if (turn !== last) return;
            this.status = problem || t('Saved');
            if (!problem && field === 'language') {
              if (document.querySelector('.secret')) {
                this.status = t('Saved. This page waits, because it shows your new token. The next one changes.');
                return;
              }
              leaveNote(changed);
              loadAgain();
            }
            if (!problem) return;
            show(saved);
            check(root, saved);
          });
        },
      };
    });
  });

  // --- device rename -------------------------------------------------------------
  function setRenaming(cell, on) {
    cell.querySelector('.rename-view').hidden = on;
    cell.querySelector('.rename-form').hidden = !on;
    const input = cell.querySelector('.rename-form .input');
    if (on) input.select();
    else cell.querySelector('.rename-edit').focus();
  }

  document.addEventListener('click', ev => {
    const button = ev.target.closest('.rename-edit, .rename-cancel');
    if (button) setRenaming(button.closest('.rename-cell'), button.matches('.rename-edit'));
  });
  document.addEventListener('keydown', ev => {
    if (ev.key !== 'Escape' || !ev.target.matches?.('.rename-form input')) return;
    ev.preventDefault();
    setRenaming(ev.target.closest('.rename-cell'), false);
  });
})();
