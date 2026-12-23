// Pages that show runs keep up with them: when one changes, the page asks for
// itself again and puts in the parts that are different.
(function () {
  'use strict';

  const root = () => document.querySelector('[data-live]');
  const parse = html => new DOMParser().parseFromString(html, 'text/html');

  // --- what the server sent, before other scripts touch it -----------------------
  const sent = new WeakMap(); // by part, or by child of a part that grows
  function remember(page) {
    page?.querySelectorAll('[data-part]').forEach(part => {
      sent.set(part, part.innerHTML);
      if ('grows' in part.dataset) for (const child of part.children) sent.set(child, child.outerHTML);
    });
  }
  remember(root());

  // --- parts -----------------------------------------------------------------------
  // What someone is writing or has written stays.
  const inUse = part => [...part.querySelectorAll('input, textarea, select')].some(field => {
    if (field.type === 'hidden') return false;
    if (field.type === 'radio' || field.type === 'checkbox') return field.checked !== field.defaultChecked;
    return field === document.activeElement || (field.tagName !== 'SELECT' && field.value !== field.defaultValue);
  });

  const isOpen = group => group.querySelector('.tool-group-summary, .thinking-summary')?.getAttribute('aria-expanded') === 'true';

  // Opens in the new copy what was open in the old one.
  function keepOpen(old, now) {
    const before = [...old.querySelectorAll('details')];
    now.querySelectorAll('details').forEach((details, i) => { if (before[i]?.open) details.open = true; });
    if (isOpen(old) && !isOpen(now)) now.querySelector('.tool-group-summary, .thinking-summary')?.click();
  }

  function grow(part, next) {
    const now = [...next.children].map(child => [child, child.outerHTML]);
    const known = [...part.children].filter(child => sent.has(child));
    let same = 0;
    while (same < known.length && same < now.length && sent.get(known[same]) === now[same][1]) same += 1;
    const old = known.slice(same);
    now.slice(same).forEach(([child, html], i) => {
      sent.set(child, html);
      part.append(child);
      if (old[i]) keepOpen(old[i], child);
    });
    old.forEach(child => child.remove());
    return old.length || now.length > same;
  }

  function replace(part, next) {
    const html = next.innerHTML;
    if (sent.get(part) === html || inUse(part)) return false;
    const focused = part.contains(document.activeElement);
    const kept = document.createElement('div');
    kept.append(...part.childNodes);
    part.append(...next.childNodes);
    keepOpen(kept, part);
    sent.set(part, html);
    if (focused) {
      part.tabIndex = -1;
      part.focus({ preventScroll: true });
    }
    return true;
  }

  // --- reading the page again ----------------------------------------------------------
  let asking = false, again = false, timer;

  // The end of the page, or the question when that would leave it out of sight.
  function toEnd() {
    const ask = document.querySelector('.run-page .run-asks');
    const end = document.documentElement.scrollHeight - window.innerHeight;
    const top = ask ? ask.getBoundingClientRect().top + window.scrollY - 70 : end;
    window.scrollTo(0, Math.min(end, top));
  }

  const atEnd = () => window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 120;

  async function refresh() {
    const page = root();
    if (!page) return;
    if (asking) { again = true; return; }
    asking = true;
    try {
      const url = new URL(page.dataset.live, location);
      const from = page.querySelector('[data-from]')?.dataset.from;
      if (from) url.searchParams.set('from', from);
      const answer = await fetch(url, { headers: { Accept: 'text/html' } });
      if (answer.status === 404) delete page.dataset.live; // it was deleted
      if (!answer.ok || answer.redirected || !page.isConnected) return;
      const next = parse(await answer.text()).querySelector('[data-live]');
      if (!next) return;
      // The first machine brings the form, and that takes the whole page.
      if (next.querySelectorAll('[data-part]').length !== page.querySelectorAll('[data-part]').length) return location.reload();
      const follow = atEnd() && 'run' in page.dataset;
      page.dataset.session = next.dataset.session || '';
      let changed = false;
      next.querySelectorAll('[data-part]').forEach(news => {
        const part = page.querySelector('[data-part="' + news.dataset.part + '"]');
        if (!part) return;
        if (news.dataset.title) document.title = news.dataset.title + ' · prosa';
        changed = ('grows' in part.dataset ? grow(part, news) : replace(part, news)) || changed;
      });
      if (!changed) return;
      page.dispatchEvent(new CustomEvent('htmx:afterSwap', { bubbles: true, detail: {} }));
      if (follow) toEnd();
    } catch { // the next piece of news tries again
    } finally {
      asking = false;
      if (again) {
        again = false;
        soon();
      }
    }
  }

  function soon(wait = 120) {
    clearTimeout(timer);
    timer = setTimeout(refresh, wait);
  }

  async function count() {
    const badge = document.getElementById('needs-you');
    const answer = badge && await fetch('/agents/count').catch(() => null);
    if (!answer?.ok || answer.redirected) return;
    const n = Number(await answer.text()) || 0;
    badge.textContent = String(n);
    badge.classList.toggle('zero', !n);
  }

  let counting;
  document.addEventListener('prosa:news', ev => {
    const page = root(), { kind, id } = ev.detail;
    if (kind === 'run') {
      clearTimeout(counting);
      counting = setTimeout(count, 400);
    }
    if (!page) return;
    const mine = page.dataset.run;
    if (kind === 'run' ? !mine || mine === id : mine && page.dataset.session === id) soon();
  });

  // News may get lost on the way, and a machine that goes away sends none.
  setInterval(() => { if (!document.hidden) refresh(); }, 15000);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });

  // --- forms that stay on the page -------------------------------------------------------
  // What someone writes has a name, so that sending it twice is asking once.
  const newName = () => [...crypto.getRandomValues(new Uint8Array(16))].map(n => n.toString(16).padStart(2, '0')).join('');

  // Going back to a page the browser kept brings a form that was sent.
  window.addEventListener('pageshow', ev => {
    if (ev.persisted) document.querySelectorAll('.run-new [name="request"]').forEach(field => { field.value = newName(); });
  });

  const written = new WeakMap(); // by form: what was sent, and its name

  document.addEventListener('submit', async ev => {
    const form = ev.target, button = ev.submitter;
    if (ev.defaultPrevented) return;
    if (button?.dataset.sure && !window.confirm(button.dataset.sure)) return ev.preventDefault();
    if (!('send' in form.dataset)) return;
    ev.preventDefault();
    if (form.ariaBusy) return;
    form.ariaBusy = 'true';
    button?.classList.add('is-used');
    const body = new URLSearchParams(new FormData(form, button)), text = body.toString();
    if (form.dataset.send === 'clear') {
      if (written.get(form)?.text !== text) written.set(form, { text, name: newName() });
      body.set('request', written.get(form).name);
    }
    const answer = await fetch(button?.getAttribute('formaction') || form.action, {
      method: 'POST', redirect: 'manual', headers: { 'HX-Request': 'true' }, body,
    }).catch(() => null);
    form.ariaBusy = null;
    button?.classList.remove('is-used');
    if (answer?.status === 204) {
      failures.settle('send');
      const to = answer.headers.get('HX-Redirect');
      if (to) return location.assign(to);
      written.delete(form);
      // What was written since then stays.
      if (new URLSearchParams(new FormData(form, button)).toString() === text) {
        form.reset();
        document.activeElement?.blur?.();
      }
      refresh();
      return;
    }
    const words = answer?.status === 409 ? await answer.text() : 'This was not sent. Your login may have changed, or the panel does not answer.';
    failures.say('send', words.trim(), () => location.reload(), 'Reload');
  });

  document.addEventListener('keydown', ev => {
    if (ev.key !== 'Enter' || !(ev.ctrlKey || ev.metaKey) || !ev.target.matches?.('.run-new textarea')) return;
    ev.preventDefault();
    ev.target.form.requestSubmit(ev.target.form.querySelector('.btn-primary'));
  });

  // The page of a run has no panel at its side, so a subagent opens in Sessions.
  document.addEventListener('click', ev => {
    if (ev.target.closest('.run-page a[hx-get]')) ev.stopPropagation();
  }, true);

  // A conversation that goes on opens at its end.
  if (document.querySelector('.run-page .run-pulse, .run-page .run-ask')) toEnd();
})();
