// A link with data-dialog leads to a page that holds a .form. Here that form comes in
// a dialog over the page, and is sent from there: a redirect is followed, and a page
// with a .form, such as the same one with what is wrong, takes its place.
(function () {
  'use strict';

  const read = html => new DOMParser().parseFromString(html, 'text/html').querySelector('#main .form');

  function fill(box, form) {
    const title = form.querySelector('h1');
    title.id = 'dialog-title';
    title.tabIndex = -1;
    box.setAttribute('aria-labelledby', title.id);
    box.replaceChildren(form);
    if (!box.open) box.showModal();
    queueMicrotask(() => { // when select.js has drawn the lists
      const first = form.querySelector('[aria-invalid="true"], [autofocus]') ?? title;
      (first.closest('.pick')?.querySelector('.pick-open') ?? first).focus();
    });
  }

  function newBox(link) {
    const box = document.createElement('dialog');
    box.className = 'pop form-dialog';
    box.addEventListener('keydown', ev => ev.stopPropagation()); // no shortcut of the page
    box.addEventListener('close', () => {
      const after = box.querySelector('.form')?.dataset.after;
      box.remove();
      if (after) location.assign(after);
    });
    // The focus comes back to the button, or to that of the menu, which folds.
    const menu = link.closest('details[data-popup]');
    if (menu) menu.open = false;
    (menu?.querySelector('summary') ?? link).focus({ preventScroll: true });
    floor(link).append(box);
    return box;
  }

  // The token is another one when a second tab went to another organization. A page of
  // its own then says which one the form is for.
  const isOfHere = form => {
    const here = document.querySelector('[name="csrf"]:not(dialog *)')?.value, there = form.querySelector('[name="csrf"]')?.value;
    return !here || !there || here === there;
  };

  async function open(link) {
    link.classList.add('is-used');
    const answer = await fetch(link.href).catch(() => null);
    let form = answer?.ok && !answer.redirected && read(await answer.text());
    if (form && !isOfHere(form)) form = null;
    link.classList.remove('is-used');
    if (form) fill(link.closest('.form-dialog') ?? newBox(link), form);
    else location.assign(link.href);
  }

  document.addEventListener('click', ev => {
    if (ev.defaultPrevented || ev.button || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return;
    const link = ev.target.closest('a[data-dialog]');
    if (link && !link.getAttribute('href').startsWith('#')) {
      ev.preventDefault();
      if (!link.matches('.is-used')) open(link);
    }
    const close = ev.target.closest('.form-dialog [data-close]');
    if (close) {
      ev.preventDefault();
      close.closest('dialog').close();
    }
  });

  document.addEventListener('submit', async ev => {
    const form = ev.target, box = form.closest('.form-dialog'), button = ev.submitter;
    if (!box || ev.defaultPrevented || form.method !== 'post') return;
    ev.preventDefault();
    if (box.ariaBusy === 'true') return;
    box.ariaBusy = 'true';
    button?.classList.add('is-used');
    const answer = await fetch(form.getAttribute('action'), { method: 'POST', body: new URLSearchParams(new FormData(form, button)) }).catch(() => null);
    if (answer?.redirected) {
      location.assign(answer.url);
      return;
    }
    const next = answer && read(await answer.text());
    if (!box.isConnected) { // closed meanwhile, and it may have been done
      location.reload();
      return;
    }
    box.ariaBusy = 'false';
    button?.classList.remove('is-used');
    if (next) {
      fill(box, next);
      return;
    }
    form.querySelector('.notice')?.remove();
    const notice = document.createElement('p');
    notice.className = 'notice is-bad';
    notice.setAttribute('role', 'alert');
    notice.textContent = t('Not saved. Try again.');
    form.prepend(notice);
  });
})();
