// What the page says while it waits for the server: a line across the top, the
// control that was used, and a notice when no answer came.
(function () {
  'use strict';

  const root = document.documentElement;
  const patience = 150; // ms, so a quick answer shows nothing
  let waits = 0, timer, used;

  function wait() {
    if (waits++) return;
    timer = setTimeout(() => root.classList.add('is-waiting'), patience);
  }

  function arrive() {
    waits = Math.max(0, waits - 1);
    if (waits) return;
    clearTimeout(timer);
    root.classList.remove('is-waiting');
  }

  const isFragment = ev => ev.detail.elt !== document.body;

  // --- parts of a page ---------------------------------------------------------
  document.addEventListener('htmx:beforeSend', ev => {
    if (!isFragment(ev)) return;
    wait();
    ev.detail.elt.classList.add('is-used');
    ev.detail.target?.setAttribute('aria-busy', 'true');
  });

  document.addEventListener('htmx:afterRequest', ev => {
    if (!isFragment(ev) || !ev.detail.xhr) return;
    arrive();
    ev.detail.elt.classList.remove('is-used');
    ev.detail.target?.removeAttribute('aria-busy');
    if (ev.detail.successful) document.querySelector('.failure')?.remove();
  });

  // --- whole pages ---------------------------------------------------------------
  document.addEventListener('click', ev => { used = ev.target.closest('a, button, label'); }, true);
  window.addEventListener('beforeunload', () => {
    wait();
    used?.classList.add('is-used');
  });
  window.addEventListener('pageshow', () => {
    waits = 0;
    arrive();
    document.querySelectorAll('.is-used').forEach(el => el.classList.remove('is-used'));
  });

  // --- no answer -------------------------------------------------------------------
  function fail(message, again) {
    document.querySelector('.failure')?.remove();
    const box = document.createElement('div');
    box.className = 'pop failure';
    box.setAttribute('role', 'alert');
    const words = document.createElement('p');
    words.textContent = message;
    const retry = document.createElement('button');
    const close = document.createElement('button');
    retry.type = close.type = 'button';
    retry.className = 'btn btn-primary';
    close.className = 'btn btn-quiet';
    retry.textContent = 'Try again';
    close.textContent = 'Dismiss';
    retry.addEventListener('click', () => { box.remove(); again(); });
    close.addEventListener('click', () => box.remove());
    box.append(words, retry, close);
    document.body.append(box);
  }

  function reason(status) {
    if (!status) return 'The panel did not answer. Check that it is running.';
    if (status === 404) return 'This is not here anymore.';
    if (status === 502) return 'The prosa server did not answer.';
    return 'This did not load (error ' + status + ').';
  }

  for (const type of ['htmx:responseError', 'htmx:sendError', 'htmx:timeout']) {
    document.addEventListener(type, ev => {
      const { elt, xhr, requestConfig: asked } = ev.detail;
      fail(reason(xhr?.status), () => {
        if (elt.isConnected) htmx.ajax(asked.verb.toUpperCase(), asked.path, { source: elt, event: asked.triggeringEvent });
        else location.reload();
      });
    });
  }
  document.addEventListener('htmx:historyCacheMissLoadError', () => location.reload());
})();
