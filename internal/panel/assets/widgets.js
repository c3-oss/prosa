// Menus, find-as-you-type lists, long-list folding, map tooltips and the
// device rename form. Every listener is delegated, so markup that HTMX swaps
// in or restores from history works without rebinding.
(function () {
  'use strict';

  // --- shared tooltip --------------------------------------------------------
  let tip;

  // rows is [[class, label, value], ...]
  window.showTip = function (title, rows, x, y) {
    if (!tip || !tip.isConnected) {
      tip = document.createElement('div');
      tip.className = 'tip';
      tip.setAttribute('role', 'status');
      document.body.appendChild(tip);
    }
    const head = document.createElement('strong');
    head.textContent = title;
    tip.replaceChildren(head, ...rows.map(([cls, label, value]) => {
      const row = document.createElement('div');
      const key = document.createElement('i');
      key.className = cls ? 'swatch ' + cls : '';
      const name = document.createElement('span');
      name.textContent = label;
      const num = document.createElement('b');
      num.textContent = value;
      row.append(key, name, num);
      return row;
    }));
    tip.hidden = false;
    const box = tip.getBoundingClientRect();
    const width = document.documentElement.clientWidth;
    let left = x + 14;
    if (left + box.width > width - 6) left = x - box.width - 14;
    let top = y - box.height - 12;
    if (top < 6) top = y + 18;
    tip.style.left = Math.max(6, left) + 'px';
    tip.style.top = Math.min(top, window.innerHeight - box.height - 6) + 'px';
  };

  window.hideTip = function () {
    if (tip) tip.hidden = true;
  };
  document.addEventListener('htmx:beforeHistorySave', hideTip);

  // --- relief cells ----------------------------------------------------------
  function showCell(cell) {
    const total = cell.dataset.total || '0';
    const rows = (cell.dataset.breakdown || '').split(';').filter(Boolean).map(part => {
      const cut = part.lastIndexOf(':');
      return ['', part.slice(0, cut), part.slice(cut + 1)];
    });
    const box = cell.getBoundingClientRect();
    showTip(cell.dataset.date + ', ' + total + (total === '1' ? ' session' : ' sessions'),
      rows, box.left + box.width / 2, box.top);
  }

  for (const type of ['mouseover', 'focusin']) {
    document.addEventListener(type, ev => {
      const cell = ev.target.closest?.('.heatmap-cell[data-date]');
      if (cell) showCell(cell);
    });
  }
  for (const type of ['mouseout', 'focusout']) {
    document.addEventListener(type, ev => {
      if (ev.target.closest?.('.heatmap-cell')) hideTip();
    });
  }

  // One cell takes the Tab key and the arrows move from there.
  document.addEventListener('keydown', ev => {
    const cell = ev.target.closest?.('[data-right] .relief');
    if (!cell || ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const grid = cell.closest('[data-right]');
    const cells = [...grid.querySelectorAll('.relief')];
    const right = Number(grid.dataset.right), down = Number(grid.dataset.down);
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
      button.textContent = 'Show ' + rest.length + ' more';
      (list.closest('table') || list).after(button);
    });
  }

  document.addEventListener('click', ev => {
    const button = ev.target.closest('.show-more');
    if (!button) return;
    const list = button.previousElementSibling;
    const items = Array.from((list.tBodies?.[0] || list).children);
    const first = items.find(item => item.hidden);
    items.forEach(item => { item.hidden = false; });
    button.remove();
    first?.querySelector('a')?.focus({ preventScroll: true });
  });

  foldLists(document);
  document.addEventListener('htmx:afterSwap', ev => foldLists(ev.target));

  // --- pick a day ----------------------------------------------------------------
  document.addEventListener('click', ev => {
    ev.target.closest('.day-pick .btn')?.form.querySelector('[type=date]').showPicker();
  });

  document.addEventListener('change', ev => {
    if (ev.target.matches('.day-pick input[type=date]') && ev.target.value) ev.target.form.requestSubmit();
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

  // --- mark the device in view ---------------------------------------------------
  const devices = [...document.querySelectorAll('.fleet-device')];
  const inView = new Set();
  const spy = new IntersectionObserver(entries => {
    entries.forEach(e => (e.isIntersecting ? inView.add(e.target) : inView.delete(e.target)));
    const current = devices.find(d => inView.has(d));
    if (!current) return;
    document.querySelectorAll('.page-devices .side-item').forEach(a => {
      if (a.hash === `#${current.id}`) a.setAttribute('aria-current', 'true');
      else a.removeAttribute('aria-current');
    });
  }, { rootMargin: '-20% 0px -60% 0px' });
  devices.forEach(d => spy.observe(d));

  // --- actions that cannot be undone ----------------------------------------------
  document.addEventListener('submit', ev => {
    const question = ev.target.dataset.confirm;
    if (question && !window.confirm(question)) ev.preventDefault();
  });

  // --- one saved setting ---------------------------------------------------------
  document.addEventListener('alpine:init', () => {
    Alpine.data('setting', (field, saved) => {
      let queue = Promise.resolve();
      let last = 0;
      const show = value => { if (field !== 'window') document.documentElement.dataset[field] = value; };
      const send = (value, csrf) => fetch('/settings/' + field, {
        method: 'POST',
        redirect: 'manual',
        headers: { 'HX-Request': 'true' },
        body: new URLSearchParams({ [field]: value, csrf }),
      }).then(response => {
        if (response.status === 204) return 'Saved';
        return response.type === 'opaqueredirect' ? 'Not saved. Reload the page to log in.' : 'Not saved. Try again.';
      }, () => 'Not saved. Try again.');

      return {
        status: '',
        save(value) {
          const turn = ++last;
          const root = this.$root;
          show(value);
          this.status = 'Saving…';
          // One at a time, so the server keeps the last choice.
          queue = queue.then(async () => {
            const status = await send(value, root.dataset.csrf);
            if (status === 'Saved') saved = value;
            if (turn !== last) return;
            this.status = status;
            if (status === 'Saved') return;
            show(saved);
            root.querySelector(`input[value="${saved}"]`).checked = true;
          });
        },
      };
    });
  });

  // --- device rename -------------------------------------------------------------
  function setRenaming(cell, on) {
    cell.querySelector('.rename-view').hidden = on;
    cell.querySelector('.rename-form').hidden = !on;
    const input = cell.querySelector('input[name=friendly_name]');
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
