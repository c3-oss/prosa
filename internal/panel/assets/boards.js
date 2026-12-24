// A board: drag a card or an agent, move with the keys, write a card in a column, and
// show only the cards of one agent.
// What the server says about it comes in through agents.js.
(function () {
  'use strict';

  const board = () => document.querySelector('.board');
  const say = words => { document.getElementById('board-said').textContent = words; };
  const lists = () => [...board().querySelectorAll('.board-cards')];
  const cardsOf = list => [...list.querySelectorAll('.board-card:not([hidden], .is-out, .is-ghost)')];
  const nameOf = list => list.closest('.board-col').dataset.name;
  const titleOf = card => card.querySelector('.board-open').textContent;

  // --- one column at a time, on a phone --------------------------------------------
  function show(column) {
    if (!board()) return;
    if (column) board().dataset.column = column;
    board().querySelectorAll('[data-show]').forEach(tab => {
      if (tab.dataset.show !== board().dataset.column) return tab.removeAttribute('aria-current');
      tab.setAttribute('aria-current', 'true');
      const row = tab.parentElement;
      row.scrollLeft = tab.offsetLeft - row.offsetLeft - (row.clientWidth - tab.offsetWidth) / 2;
    });
  }

  document.addEventListener('click', ev => {
    const tab = ev.target.closest('[data-show]');
    if (tab) show(tab.dataset.show);
  });

  // --- moving ------------------------------------------------------------------------
  // The card is where it was put at once, and goes back when the server refuses.
  async function move(card, home) {
    const list = card.closest('.board-cards'), above = cardBefore(card);
    if (list === home.list && above === home.above) return;
    const body = new URLSearchParams({ csrf: board().querySelector('[name="csrf"]').value, column: list.dataset.list, after: above ? above.dataset.number : 0 });
    const answer = await fetch(card.querySelector('.board-open').getAttribute('href') + '/move', {
      method: 'POST', redirect: 'manual', headers: { 'HX-Request': 'true' }, body,
    }).catch(() => null);
    if (answer?.status === 204) {
      failures.settle('move');
      return;
    }
    if (card.isConnected) putBack(card, home);
    const words = answer?.status === 409 ? await answer.text() : t('The card did not move. Your login may have changed, or the panel does not answer.');
    failures.say('move', words.trim(), () => location.reload(), t('Reload'));
  }

  function cardBefore(card) {
    let at = card.previousElementSibling;
    while (at && (!at.matches('.board-card') || at.classList.contains('is-ghost'))) at = at.previousElementSibling;
    return at;
  }

  const homeOf = card => ({ list: card.closest('.board-cards'), above: cardBefore(card), next: card.nextElementSibling });
  function putBack(card, home) {
    if (home.next?.parentNode === home.list) home.next.before(card);
    else home.list.append(card);
  }

  // Into a list, above the card that is there, or below all of them.
  function put(card, list, before) {
    if (before) before.before(card);
    else {
      const last = cardsOf(list).filter(c => c !== card).at(-1);
      if (last) last.after(card);
      else list.prepend(card);
    }
  }

  const hold = card => { card.dataset.held = ''; };
  function letGo(card) {
    delete card.dataset.held;
    document.dispatchEvent(new CustomEvent('prosa:letgo'));
  }

  // --- with the mouse ------------------------------------------------------------------
  let drag;

  document.addEventListener('pointerdown', ev => {
    if (ev.button || ev.pointerType === 'touch') return;
    const face = ev.target.closest('.board-face'), card = ev.target.closest('.board-card');
    if (face) drag = { face, x: ev.clientX, y: ev.clientY, id: ev.pointerId };
    else if (card && !ev.target.closest('button, .face-pick')) drag = { card, x: ev.clientX, y: ev.clientY, id: ev.pointerId };
  });

  function lift(ev) {
    const { card } = drag, what = card ?? drag.face.querySelector('.avatar'), box = what.getBoundingClientRect();
    drag.on = true;
    drag.dx = drag.x - box.left;
    drag.dy = drag.y - box.top;
    drag.ghost = what.cloneNode(true);
    drag.ghost.removeAttribute('id');
    drag.ghost.classList.add('is-ghost');
    drag.ghost.style.width = box.width + 'px';
    drag.ghost.inert = true;
    if (!card) drag.ghost.style.setProperty('--size', box.width + 'px');
    document.body.append(drag.ghost);
    if (!card) return board().classList.add('is-moving');
    drag.home = homeOf(card);
    hold(card);
    card.classList.add('is-lifted');
    board().classList.add('is-moving');
    try { card.setPointerCapture(ev.pointerId); } catch { /* it was let go already */ }
  }

  function follow(ev) {
    drag.ghost.style.translate = ev.clientX - drag.dx + 'px ' + (ev.clientY - drag.dy) + 'px';
    if (drag.face) return aim(ev);
    const list = lists().find(one => {
      const col = one.closest('.board-col').getBoundingClientRect();
      return ev.clientX >= col.left && ev.clientX < col.right;
    });
    if (!list) return;
    const below = cardsOf(list).find(card => {
      const box = card.getBoundingClientRect();
      return card !== drag.card && ev.clientY < box.top + box.height / 2;
    });
    const last = cardsOf(list).at(-1);
    if (below ? below.previousElementSibling !== drag.card : last !== drag.card) put(drag.card, list, below);
  }

  // An agent goes on the card below it.
  function aim(ev) {
    const card = document.elementFromPoint(ev.clientX, ev.clientY)?.closest('.board-card');
    if (card === drag.takes) return;
    drag.takes?.classList.remove('takes');
    drag.takes = card;
    card?.classList.add('takes');
  }

  async function give({ face, takes: card }) {
    const body = new URLSearchParams({ csrf: board().querySelector('[name="csrf"]').value, agent: face.dataset.agent, on: 'yes' });
    const answer = await fetch(card.querySelector('.board-open').getAttribute('href') + '/assign', {
      method: 'POST', redirect: 'manual', headers: { 'HX-Request': 'true' }, body,
    }).catch(() => null);
    if (answer?.ok) {
      failures.settle('move');
      say(t('{agent} is assigned to {card}.', { agent: face.dataset.name, card: titleOf(card) }));
      return document.dispatchEvent(new CustomEvent('prosa:stale'));
    }
    const words = answer?.status === 409 ? await answer.text() : t('This was not saved. Your login may have changed, or the panel does not answer.');
    failures.say('move', words.trim(), () => location.reload(), t('Reload'));
  }

  // Near an edge, a column and the board go on scrolling.
  function scroll() {
    if (!drag?.on || drag.face) return;
    const { clientX: x, clientY: y } = drag.last, list = drag.card.closest('.board-cards'), cols = list.closest('.board-cols');
    const edge = (at, from, to) => (at < from + 48 ? at - from - 48 : at > to - 48 ? at - to + 48 : 0) / 5;
    const box = list.getBoundingClientRect(), all = cols.getBoundingClientRect();
    list.scrollTop += edge(y, box.top, box.bottom);
    cols.scrollLeft += edge(x, all.left, all.right);
    follow(drag.last);
    requestAnimationFrame(scroll);
  }

  document.addEventListener('pointermove', ev => {
    if (!drag || ev.pointerId !== drag.id) return;
    drag.last = ev;
    if (!drag.on) {
      if (Math.hypot(ev.clientX - drag.x, ev.clientY - drag.y) < 6 || !(drag.card ?? drag.face).isConnected) return;
      lift(ev);
      requestAnimationFrame(scroll);
    }
    follow(ev);
  });

  function drop(keep) {
    if (!drag) return;
    const was = drag, { on, card, ghost, home } = drag;
    drag = null;
    if (!on) return;
    ghost.remove();
    card?.classList.remove('is-lifted');
    was.takes?.classList.remove('takes');
    board()?.classList.remove('is-moving');
    // The click that ends a drag does not open the card.
    const quiet = ev => { ev.preventDefault(); ev.stopImmediatePropagation(); };
    document.addEventListener('click', quiet, { capture: true, once: true });
    setTimeout(() => document.removeEventListener('click', quiet, { capture: true }), 0);
    if (was.face) return keep && was.takes && give(was);
    if (!keep) {
      putBack(card, home);
      return letGo(card);
    }
    move(card, home).finally(() => letGo(card));
  }

  document.addEventListener('pointerup', ev => { if (ev.pointerId === drag?.id) drop(true); });
  document.addEventListener('pointercancel', () => drop(false));
  window.addEventListener('blur', () => drop(false));

  // --- with the keys ---------------------------------------------------------------------
  let lifted; // by the keys: the card and where it was

  function settle(keep) {
    const { card, home } = lifted;
    lifted = null;
    card.classList.remove('is-lifted');
    if (!keep) {
      putBack(card, home);
      card.querySelector('.board-open').focus();
      say(t('{card} is back where it was.', { card: titleOf(card) }));
      return letGo(card);
    }
    say(t('{card} is in {column} now.', { card: titleOf(card), column: nameOf(card.closest('.board-cards')) }));
    move(card, home).finally(() => letGo(card));
  }

  const upDown = { ArrowUp: -1, ArrowDown: 1 }, sideways = { ArrowLeft: -1, ArrowRight: 1 };

  function step(card, key) {
    const all = lists().filter(list => list.checkVisibility()), list = card.closest('.board-cards');
    const mates = cardsOf(list), at = mates.indexOf(card);
    if (key in upDown) return { list, card: mates[at + upDown[key]] };
    let next = all.indexOf(list);
    do next += sideways[key];
    while (all[next] && !lifted && !cardsOf(all[next]).length);
    if (!all[next]) return {};
    const others = cardsOf(all[next]);
    return { list: all[next], card: others[Math.min(at, others.length - 1)], over: true };
  }

  // Runs before keyboard.js, so Escape puts a card back and leaves another open.
  document.addEventListener('keydown', ev => {
    const link = ev.target.closest?.('.board-open');
    if (!link || ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const card = link.closest('.board-card'), { key } = ev;
    const done = () => { ev.preventDefault(); ev.stopImmediatePropagation(); };
    if (lifted && (key === ' ' || key === 'Enter' || key === 'Escape')) {
      done();
      return settle(key !== 'Escape');
    }
    if (key === ' ') {
      done();
      lifted = { card, home: homeOf(card) };
      hold(card);
      card.classList.add('is-lifted');
      return say(t('{card} is picked up. The arrows move it, Space puts it down, Escape puts it back.', { card: titleOf(card) }));
    }
    if (!(key in upDown) && !(key in sideways)) return;
    done();
    const to = step(card, key);
    if (!to.list) return;
    if (!lifted) return focusOn(to.card?.querySelector('.board-open'));
    if (upDown[key] > 0 && !to.card) return;
    if (upDown[key] > 0) to.card.after(card);
    else if (to.card) to.card.before(card);
    else if (to.over) to.list.prepend(card);
    focusOn(link);
    const mates = cardsOf(to.list);
    say(t('{column}, {n} of {all}', { column: nameOf(to.list), n: mates.indexOf(card) + 1, all: mates.length }));
  }, true);

  function focusOn(link) {
    link?.focus({ preventScroll: true });
    link?.closest('.board-card').scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }

  document.addEventListener('focusout', ev => {
    if (lifted?.card.contains(ev.target) && ev.relatedTarget && !lifted.card.contains(ev.relatedTarget)) settle(true);
  });

  // A card that goes to another column takes the keyboard along.
  let last;
  document.addEventListener('focusin', ev => {
    const card = ev.target.closest('.board-card');
    if (card) last = { id: card.id, on: ev.target.matches('.face-pick') ? '.face-pick' : '.board-open' };
    else if (last && ev.target.matches('.board-cards')) {
      const { id, on } = last, list = ev.target;
      setTimeout(() => { if (document.activeElement === list) document.getElementById(id)?.querySelector(on)?.focus({ preventScroll: true }); });
    }
    if (!card) last = undefined;
  });

  // --- only the cards of one agent ----------------------------------------------------------
  let only = '';

  function narrow() {
    board().querySelectorAll('.board-face').forEach(face => { face.ariaPressed = String(face.dataset.agent === only); });
    board().querySelectorAll('.board-card').forEach(card => { card.classList.toggle('is-out', !!only && !card.dataset.who.split(' ').includes(only)); });
  }

  document.addEventListener('click', ev => {
    const face = ev.target.closest('.board-face');
    if (!face) return;
    only = only === face.dataset.agent ? '' : face.dataset.agent;
    narrow();
    say(only ? t('Only the cards of {agent}.', { agent: face.dataset.name }) : t('All cards.'));
  });

  // --- a new card, in its column ---------------------------------------------------------------
  const formOf = column => board().querySelector(`[data-col="${column}"] .board-new`);

  function write(column) {
    const form = formOf(column);
    form.hidden = false;
    form.elements.title.focus();
  }

  document.addEventListener('click', ev => {
    const plus = ev.target.closest('[data-write]');
    if (!plus || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return;
    ev.preventDefault();
    write(plus.dataset.write);
  });

  document.addEventListener('keydown', ev => {
    const form = ev.key === 'Escape' && ev.target.closest?.('.board-new');
    if (!form) return;
    ev.stopPropagation();
    form.reset();
    form.hidden = true;
    form.closest('.board-col').querySelector('[data-write]').focus();
  }, true);

  document.addEventListener('focusout', ev => {
    const form = ev.target.closest?.('.board-new');
    if (form && !form.elements.title.value && !form.ariaBusy && document.hasFocus() && board()?.querySelector('.board-card')) setTimeout(() => {
      if (!form.contains(document.activeElement) && !form.elements.title.value && !form.ariaBusy) form.hidden = true;
    }, 200);
  });

  // The field is below "…" on a phone.
  document.addEventListener('click', ev => {
    const link = ev.target.closest('a[href="#board-find"]');
    if (!link) return;
    ev.preventDefault();
    link.closest('details').open = false;
    board().classList.add('is-finding');
    document.getElementById('board-find').focus();
  });

  // --- what comes in ------------------------------------------------------------------------------
  let where; // the open card, and the column that it was in
  document.addEventListener('htmx:afterSwap', () => {
    if (!board()) return;
    show();
    document.querySelectorAll('[data-live]').forEach(page => htmx.process(page));
    const find = document.getElementById('board-find');
    if (find?.value) find.dispatchEvent(new Event('input', { bubbles: true }));
    narrow();
    mark();
  });
  function mark() {
    const open = location.pathname.split('/')[3];
    board().querySelectorAll('.board-card').forEach(card => {
      const is = card.dataset.number === open, column = card.closest('.board-cards').dataset.list;
      card.classList.toggle('is-open', is);
      if (is && where !== open + column) card.scrollIntoView({ block: 'nearest', inline: 'center' });
      if (is) where = open + column;
    });
  }
  document.addEventListener('htmx:historyRestore', () => show());
  show();
  if (board()) mark();

  // N opens the form of a new card, from anywhere on the board.
  document.addEventListener('keydown', ev => {
    if (ev.key !== 'n' || ev.ctrlKey || ev.metaKey || ev.altKey || !board() || board().closest('[inert]') || ev.target.closest('input, textarea, select')) return;
    ev.preventDefault();
    document.querySelector('.board-add').click();
  });
})();
