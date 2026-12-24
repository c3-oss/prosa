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
  // The control may be gone when the answer comes, so the request itself says
  // when it ends.
  document.addEventListener('htmx:beforeSend', ev => {
    if (!isFragment(ev)) return;
    const { elt, target, xhr } = ev.detail;
    wait();
    elt.classList.add('is-used');
    target?.setAttribute('aria-busy', 'true');
    xhr.addEventListener('loadend', () => {
      arrive();
      elt.classList.remove('is-used');
      target?.removeAttribute('aria-busy');
      if (xhr.status >= 200 && xhr.status < 300) failures.settle(target);
    }, { once: true });
  });

  // --- whole pages ---------------------------------------------------------------
  document.addEventListener('click', ev => { used = ev.target.closest('a, button, label'); }, true);
  window.addEventListener('beforeunload', () => {
    wait();
    used?.classList.add('is-used');
  });
  // Without a map on both pages nothing moves, and the new one takes presses at once.
  window.addEventListener('pageswap', ev => {
    const to = ev.activation?.entry?.url;
    const map = document.querySelector('.map')?.checkVisibility();
    if (!map || !to || new URL(to).pathname !== location.pathname) ev.viewTransition?.skipTransition();
  });

  window.addEventListener('pageshow', () => {
    waits = 0;
    arrive();
    document.querySelectorAll('.is-used').forEach(el => el.classList.remove('is-used'));
  });

  // --- no answer -------------------------------------------------------------------
  const failed = new Map(); // by the part that did not load: message, retry, label
  let box;

  function draw() {
    box?.remove();
    if (!failed.size) return;
    const [message, , label = t('Try again')] = [...failed.values()].at(-1);
    box = document.createElement('div');
    box.className = 'pop failure';
    box.setAttribute('role', 'alert');
    const words = document.createElement('p');
    words.textContent = message;
    const retry = document.createElement('button');
    const close = document.createElement('button');
    retry.type = close.type = 'button';
    retry.className = 'btn btn-primary';
    close.className = 'btn btn-quiet';
    retry.textContent = label;
    close.textContent = t('Dismiss');
    const leave = () => {
      const all = [...failed.values()];
      failed.clear();
      box.remove();
      return all;
    };
    retry.addEventListener('click', () => leave().forEach(([, again]) => again()));
    close.addEventListener('click', leave);
    box.append(words, retry, close);
    document.body.append(box);
  }

  const failures = window.failures = {
    say(part, ...what) {
      failed.delete(part); // so that the last one comes last
      failed.set(part, what);
      draw();
    },
    settle(part) {
      if (failed.delete(part)) draw();
    },
    // What left the page does not need to load anymore.
    sweep() {
      const gone = [...failed.keys()].filter(part => part.isConnected === false);
      gone.forEach(part => failed.delete(part));
      if (gone.length) draw();
    },
  };
  document.addEventListener('htmx:afterSwap', failures.sweep);
  document.addEventListener('htmx:historyRestore', () => { failures.sweep(); draw(); });

  function reason(status) {
    if (!status) return t('The panel did not answer. Check that it is running.');
    if (status === 404) return t('This is not here anymore.');
    if (status === 502) return t('The prosa server did not answer.');
    return t('This did not load (error {status}).', { status });
  }

  for (const type of ['htmx:responseError', 'htmx:sendError', 'htmx:timeout']) {
    document.addEventListener(type, ev => {
      const { elt, target, xhr, requestConfig: asked } = ev.detail;
      if (!target?.isConnected) return;
      failures.say(target, reason(xhr?.status), () => {
        if (elt.isConnected) htmx.ajax(asked.verb.toUpperCase(), asked.path, { source: elt, event: asked.triggeringEvent });
        else location.reload();
      });
    });
  }
  document.addEventListener('htmx:historyCacheMissLoadError', () => location.reload());
})();
