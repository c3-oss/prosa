// The calendar's session lists open beside the block that was pressed, and
// the bar of hours by project points out where each one is.
(function () {
  'use strict';

  const phone = window.matchMedia('(max-width: 760px)');
  let opener;

  document.addEventListener('click', ev => {
    const button = ev.target.closest('[popovertarget]');
    if (button) opener = button;
  }, true);

  document.addEventListener('toggle', ev => {
    const list = ev.target;
    if (!list.matches?.('.cal-pop') || ev.newState !== 'open') return;
    list.scrollTop = 0;
    if (phone.matches || !opener) return;
    const from = opener.getBoundingClientRect(), box = list.getBoundingClientRect();
    const width = document.documentElement.clientWidth, height = window.innerHeight, gap = 6;
    let left = from.right + gap;
    if (left + box.width > width - gap) left = from.left - box.width - gap;
    if (left < gap) left = Math.min(Math.max(gap, from.left), width - box.width - gap);
    list.style.left = left + 'px';
    list.style.top = Math.max(60, Math.min(from.top, height - box.height - 12)) + 'px';
  }, true);

  const shares = document.querySelector('#days .aside');
  const cal = document.querySelector('.cal');
  if (!shares || !cal) return;

  function point(slug) {
    cal.classList.toggle('is-pointing', Boolean(slug));
    cal.querySelectorAll('.blk').forEach(block => {
      block.classList.toggle('is-pointed', block.dataset.place === slug);
    });
  }
  for (const type of ['mouseover', 'focusin']) {
    shares.addEventListener(type, ev => point(ev.target.closest('[data-place]')?.dataset.place));
  }
  shares.addEventListener('mouseleave', () => point());
  shares.addEventListener('focusout', () => point());
})();
