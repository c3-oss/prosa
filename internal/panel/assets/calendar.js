// The calendar's session lists open beside the block that was pressed.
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
})();
