// The balloon that says what a block, a figure or an icon stands for. It takes
// the place of the browser's tooltip on everything with a title. Every
// listener is delegated.
(function () {
  'use strict';

  const pause = 120; // for text, so a passing pointer opens nothing
  const rowPause = 400;
  const warmth = 300; // after one balloon the next opens at once
  const large = 130; // px

  let tip;

  function open(className, spoken) {
    if (!tip?.isConnected) {
      tip = document.createElement('div');
      tip.popover = 'manual';
      tip.setAttribute('role', 'status');
      document.body.appendChild(tip);
    }
    tip.className = 'tip ' + className;
    tip.setAttribute('aria-hidden', String(!spoken));
    if (tip.matches(':popover-open')) tip.hidePopover();
    tip.showPopover(); // over any popover already open
  }

  function el(tag, className, text) {
    const out = document.createElement(tag);
    if (className) out.className = className;
    if (text) out.textContent = text;
    return out;
  }

  // rows is [[class, label, value], ...]
  function table(rows) {
    return rows.map(([className, label, value]) => {
      const row = el('div');
      if (className) row.append(el('i', 'swatch ' + className));
      row.append(el('span', '', label), el('b', '', value));
      return row;
    });
  }

  // In a window lower than its words, a balloon is as wide as the window.
  function fill(...words) {
    tip.replaceChildren(...words);
    if (tip.offsetHeight > window.innerHeight - 12) tip.classList.add('is-wide');
  }

  window.showTip = function (title, rows, x, y) {
    open('', true);
    fill(el('strong', '', title), ...table(rows));
    const box = tip.getBoundingClientRect();
    const width = document.documentElement.clientWidth;
    let left = x + 14;
    if (left + box.width > width - 6) left = x - box.width - 14;
    let top = y - box.height - 12;
    if (top < 6) top = y + 18;
    tip.style.left = Math.max(6, left) + 'px';
    tip.style.top = Math.max(6, Math.min(top, window.innerHeight - box.height - 6)) + 'px';
  };

  window.hideTip = function () {
    if (tip?.matches(':popover-open')) tip.hidePopover();
  };

  // --- balloons --------------------------------------------------------------
  let held = null; // {block, text, at, opened, timer}
  let under = null; // {block, title}, what the pointer is on
  let cooled = 0;
  let stepped = false; // the focus moves by key

  const words = new MutationObserver(() => hold(held.block, held.at));
  const covered = new MutationObserver(() => {
    const title = under?.block.getAttribute('title');
    if (!title) return;
    under.title = title;
    under.block.setAttribute('title', '');
  });

  const landOf = block => [...block.classList].filter(c => /^[ft]\d+$/.test(c)).join(' ');
  const isColor = block => block.matches('.relief') || landOf(block) !== '';

  // Whether the text is already on the block, whole.
  function isShown(block, text) {
    const same = [block, ...block.querySelectorAll('*')].filter(n => n.textContent.replace(/\s+/g, ' ').trim() === text);
    return same.length > 0 && !same.some(n => n.scrollWidth > n.clientWidth + 1 && n.clientWidth > 0 || n.scrollHeight > n.clientHeight + 4 && n.clientHeight > 0);
  }

  // data-tip is the part of the text to set in bold. What follows its comma or
  // colon goes to a line of its own.
  function wordsOf(block, text) {
    const name = block.dataset.tip;
    if (name === undefined) return [el('p', '', text)];
    let head = name && text.startsWith(name) ? name : '';
    let cut = head && /^[,:] /.test(text.slice(head.length)) ? head.length : text.indexOf(': ', head.length);
    if (cut < 0) cut = text.length;
    head ||= text.slice(0, cut);
    const first = el('p');
    first.append(el('strong', '', head), text.slice(head.length, cut));
    const rest = text.slice(cut + 2);
    return rest ? [first, el('p', '', rest[0].toUpperCase() + rest.slice(1))] : [first];
  }

  function cellWords(cell) {
    const { date, total, breakdown } = cell.dataset;
    const count = el('p', 'tip-count');
    count.append(el('i', 'relief ' + [...cell.classList].find(c => c.startsWith('level-'))),
      (total || '0') + (total === '1' ? ' session' : ' sessions'));
    return [el('strong', '', date), count, ...table((breakdown || '').split(';').filter(Boolean).map(part => {
      const at = part.lastIndexOf(':');
      return ['', part.slice(0, at), part.slice(at + 1)];
    }))];
  }

  // Over a large block the balloon follows the pointer, over a small one it
  // stays in the middle.
  function place() {
    const area = held.block.getBoundingClientRect(), at = held.at, box = tip.getBoundingClientRect();
    const x = at && area.width > large ? at.x : area.left + area.width / 2;
    const [above, below] = at && area.height > large ? [at.y - 4, at.y + 18] : [area.top, area.bottom];
    const left = Math.max(6, Math.min(x - box.width / 2, document.documentElement.clientWidth - box.width - 6));
    const beneath = above - box.height - 9 < 0;
    tip.classList.toggle('is-under', beneath);
    tip.style.left = left + 'px';
    tip.style.top = Math.max(6, beneath ? Math.min(below + 9, window.innerHeight - box.height - 6) : above - box.height - 9) + 'px';
    tip.style.setProperty('--tail', Math.max(14, Math.min(x - left, box.width - 14)) + 'px');
  }

  function speak() {
    const { block, text } = held;
    if (!block.isConnected) return release();
    held.opened = true;
    const land = landOf(block);
    open('is-balloon ' + (land && 'is-land ' + land), !held.at);
    fill(...(block.dataset.date ? cellWords(block) : wordsOf(block, text)));
    place();
  }

  // Under the pointer the title is empty, so the browser shows neither it nor
  // the title of a parent. The focus may go elsewhere or come meanwhile.
  function cover(block) {
    const title = block.getAttribute('title');
    if (under?.block === block && title === '') return;
    uncover();
    under = { block, title };
    block.setAttribute('title', '');
    covered.observe(block, { attributeFilter: ['title'] });
  }

  function uncover() {
    covered.disconnect();
    if (under?.block.getAttribute('title') === '') {
      if (under.title === null) under.block.removeAttribute('title');
      else under.block.setAttribute('title', under.title);
    }
    under = null;
  }

  function take() {
    const { block, at } = held;
    if (at) cover(block);
    const title = under?.block === block && block.getAttribute('title') === '' ? under.title : block.getAttribute('title');
    held.text = (title ?? block.getAttribute('aria-label') ?? '').replace(/\s+/g, ' ').trim();
    words.observe(block, { attributeFilter: ['title', 'aria-label'] });
  }

  function hush() {
    if (!held) return;
    clearTimeout(held.timer);
    if (held.opened) {
      cooled = performance.now() + warmth;
      hideTip();
    }
    held.opened = false;
  }

  function release() {
    if (!held) return;
    hush();
    words.disconnect();
    held = null;
  }

  function leave() {
    release();
    uncover();
  }

  function hold(block, at) {
    release();
    held = { block, at };
    take();
    if (!held.text || isShown(block, held.text)) return;
    const row = block.offsetWidth > 400;
    if (isColor(block) || !at || !block.textContent.trim() || !row && performance.now() < cooled) return speak();
    held.timer = setTimeout(speak, row ? rowPause : pause);
  }

  const blockAt = target => {
    const found = target.closest?.('[title], [data-tip], .punchcard-cell[data-date]');
    return held?.block.contains(target) && !(found && held.block.contains(found)) ? held.block : found;
  };

  document.addEventListener('mouseover', ev => {
    const block = blockAt(ev.target);
    if (!block) leave();
    else if (block !== held?.block || !held.at) hold(block, { x: ev.clientX, y: ev.clientY });
  });
  document.addEventListener('mousemove', ev => {
    if (!held?.at) return;
    held.at = { x: ev.clientX, y: ev.clientY };
    if (held.opened) place();
  });
  document.documentElement.addEventListener('mouseleave', leave);
  document.addEventListener('focusin', ev => {
    const block = ev.target.closest?.('[title], [data-tip], .punchcard-cell[data-date]');
    if (block !== ev.target || !stepped || !block.matches(':focus-visible')) return;
    if (isColor(block) || block.dataset.tip !== undefined || !block.textContent.trim()) hold(block);
  });
  document.addEventListener('focusout', () => { if (held && !held.at) release(); });
  document.addEventListener('pointerdown', () => {
    stepped = false;
    hush();
  });
  document.addEventListener('keydown', ev => {
    stepped = /^(Tab|Arrow|Home|End)/.test(ev.key);
    if (ev.key !== 'Escape' || !held?.opened) return;
    if (!held.at) ev.preventDefault(); // the next one closes what is behind
    hush();
  }, true);
  document.addEventListener('scroll', () => {
    if (held?.opened) held.at ? hush() : place();
  }, { capture: true, passive: true });
  for (const type of ['htmx:afterSwap', 'htmx:historyRestore']) {
    document.addEventListener(type, () => {
      if (held && !held.block.isConnected) release();
      if (under && !under.block.isConnected) uncover();
    });
  }
})();
