// Pages that show runs keep up with them: when one changes, the page asks for
// itself again and puts in the parts that are different.
(function () {
  'use strict';

  // The parts of a page that ask for themselves: one, or a board and the card
  // beside it.
  const roots = () => [...document.querySelectorAll('[data-live]')];
  const parse = html => new DOMParser().parseFromString(html, 'text/html');

  // --- what the server sent, before other scripts touch it -----------------------
  const sent = new WeakMap(); // by part, or by child of a part that grows
  function remember(page) {
    page?.querySelectorAll('[data-part]').forEach(part => {
      sent.set(part, part.innerHTML);
      if ('grows' in part.dataset) for (const child of part.children) sent.set(child, child.outerHTML);
    });
  }
  roots().forEach(remember);
  document.addEventListener('htmx:afterSwap', ev => {
    if (ev.detail.requestConfig) ev.target.querySelectorAll('[data-live]').forEach(remember);
  });

  // --- parts -----------------------------------------------------------------------
  // select.js puts a button over each select. It has the keyboard, and the list.
  const isListOpen = select => !!select.closest('.pick')?.querySelector('[aria-expanded="true"]');

  // What someone is writing or has chosen.
  const touched = field => {
    if (field.type === 'hidden') return false;
    if (field.type === 'radio' || field.type === 'checkbox') return field.checked !== field.defaultChecked;
    if (field.tagName === 'SELECT') return isListOpen(field) || [...field.options].some(o => o.selected !== o.defaultSelected);
    return field === document.activeElement || field.value !== field.defaultValue;
  };
  const inUse = form => [...form.querySelectorAll('input, textarea, select')].some(touched);

  const childWith = (parent, node) => [...parent.childNodes].find(child => child.contains(node));

  // Gives old the content of now, around the nodes in kept. Those stay in the
  // page, because a field that is moved loses the keyboard of a phone.
  function renew(old, now, kept, update) {
    const pairs = new Map(); // by child of now: the child of old that stays for it
    kept.forEach((news, node) => {
      const mine = childWith(old, node), theirs = childWith(now, news);
      if (mine && theirs && ![...pairs.values()].includes(mine)) pairs.set(theirs, mine);
    });
    const stay = [...pairs.values()], all = [...now.childNodes].map(child => pairs.get(child) || child);
    [...old.childNodes].forEach(child => { if (!stay.includes(child)) child.remove(); });
    const still = stay.find(child => child.contains(document.activeElement)), at = all.indexOf(still);
    if (still) {
      still.before(...all.slice(0, at));
      still.after(...all.slice(at + 1));
    } else old.append(...all);
    pairs.forEach((mine, theirs) => {
      if (!kept.has(mine)) renew(mine, theirs, kept, update);
      else update?.(mine, theirs);
    });
  }

  const isOpen = group => group.querySelector('.tool-group-summary, .thinking-summary')?.getAttribute('aria-expanded') === 'true';

  // Opens in the new copy what was open in the old one.
  function keepOpen(old, now) {
    const before = [...old.querySelectorAll('details')];
    now.querySelectorAll('details').forEach((details, i) => { if (before[i]?.open) details.open = true; });
    if (isOpen(old) && !isOpen(now)) now.querySelector('.tool-group-summary, .thinking-summary')?.click();
    if (old.matches('.is-collapsed')) now.querySelector('.bubble-meta')?.click();
    const folds = 'summary, [aria-expanded]', at = [...old.querySelectorAll(folds)].indexOf(document.activeElement);
    if (at >= 0) now.querySelectorAll(folds)[at]?.focus({ preventScroll: true });
  }

  // What a control does, and for which question. Only the same one gets the
  // keyboard back, because Enter presses it.
  const purpose = el => [el.tagName, el.id, el.name, el.value, el.getAttribute('href'), el.getAttribute('formaction'),
    el.getAttribute('aria-controls'), el.form?.action, el.closest('[data-draft]')?.dataset.draft, el.textContent].join('\n');

  // Notes where the keyboard is and what its controls opened, before a part is
  // drawn again. The answer puts both back.
  function hold(part) {
    const active = part.contains(document.activeElement) && document.activeElement, was = active && purpose(active);
    const like = () => [...part.querySelectorAll(active.tagName)].filter(el => purpose(el) === was);
    const at = active ? like().indexOf(active) : -1;
    const opened = [...part.querySelectorAll('[aria-controls][aria-expanded="true"]')].map(el => el.getAttribute('aria-controls'));
    return () => {
      opened.forEach(id => part.querySelector('[aria-controls="' + CSS.escape(id) + '"]')?.setAttribute('aria-expanded', 'true'));
      if (!active || active.isConnected || part.contains(document.activeElement)) return;
      // The button over a select comes in a moment, and select.js gives it the keyboard.
      if (active.id && active.matches('.pick-open') && part.querySelector('select#' + CSS.escape(active.id.replace(/-pick$/, '')))) return;
      const same = like()[at];
      if (!same) part.tabIndex = -1;
      (same || part).focus({ preventScroll: true });
    };
  }

  function grow(part, next) {
    const now = [...next.children].map(child => [child, child.outerHTML]);
    const known = [...part.children].filter(child => sent.has(child));
    let same = 0;
    while (same < known.length && same < now.length && sent.get(known[same]) === now[same][1]) same += 1;
    const old = known.slice(same), giveBack = hold(part);
    now.slice(same).forEach(([child, html], i) => {
      sent.set(child, html);
      part.append(child);
      if (old[i]) keepOpen(old[i], child);
    });
    old.forEach(child => child.remove());
    giveBack();
    return old.length || now.length > same;
  }

  const older = new WeakSet(); // parts with a draft in them that the server draws differently by now

  // A default never gives an agent more than the one that somebody saw. On a card
  // it is no default, but what the card allows by now.
  const may = ['look', 'edit', 'full'], chosen = el => el.querySelector('.run-reply [name="freedom"]:checked')?.value;
  function settleFreedom(el, value) {
    el.querySelectorAll('[name="freedom"]').forEach(field => { field.checked = field.defaultChecked = field.value === value; });
  }

  // What somebody wrote stays when its form is not on the page any more, such as
  // after its machine was taken off the list. It cannot be sent from there.
  const wrote = form => [...form.querySelectorAll('textarea, [type="text"]')].some(field => field.value.trim() && field.value !== field.defaultValue);
  const isOver = form => !!form.querySelector('[data-over]');
  function setOver(form, over) {
    if (isOver(form) === over) return;
    form.querySelectorAll('button:not([type="button"], [hidden])').forEach(button => { button.disabled = over; });
    if (!over) return form.querySelector('[data-over]').remove();
    const p = document.createElement('p');
    p.className = 'notice';
    p.dataset.over = '';
    p.setAttribute('role', 'status');
    p.textContent = t('This cannot be sent from here any more. Copy what you wrote if you want to keep it.');
    (form.querySelector('.btn-row') || form.lastElementChild).before(p);
  }

  function replace(part, next) {
    const html = next.innerHTML, kept = new Map(), over = new Set();
    part.querySelectorAll('[data-draft]').forEach(form => {
      const news = inUse(form) && next.querySelector('[data-draft="' + CSS.escape(form.dataset.draft) + '"]');
      if (news) kept.set(form, news);
      else if (wrote(form)) over.add(form);
    });
    // One without a place gets one like the old, with what was around it.
    const around = new Map([[part, next]]);
    kept.forEach((news, form) => {
      for (let old = form.parentNode, now = news.parentNode; old !== part && now !== next; old = old.parentNode, now = now.parentNode) around.set(old, now);
    });
    const placeOf = old => {
      if (!around.has(old)) around.set(old, placeOf(old.parentNode).appendChild(old.cloneNode()));
      return around.get(old);
    };
    over.forEach(form => kept.set(form, placeOf(form.parentNode).appendChild(form.cloneNode())));
    if (sent.get(part) === html && (kept.size || !older.has(part))) return false;
    if (kept.size) older.add(part);
    else older.delete(part);
    const giveBack = hold(part), had = chosen(part);
    const open = [...part.querySelectorAll('details')].map(details => details.open);
    renew(part, next, kept);
    kept.forEach((_, form) => setOver(form, over.has(form)));
    part.querySelectorAll('details').forEach((details, i) => { if (open[i]) details.open = true; });
    if (had && may.indexOf(chosen(part)) > may.indexOf(had)) settleFreedom(part, had);
    sent.set(part, html);
    giveBack();
    return true;
  }

  // --- what comes under somebody's finger -------------------------------------------------
  // A button that came or moved a moment ago is not the one that was aimed at.
  const fresh = new WeakMap();
  const buttons = () => [...document.querySelectorAll(':is(form[data-send], .run-new) button:not([hidden], .pick-open)')].filter(b => !b.form.action.endsWith('/stop'));
  const places = () => new Map(buttons().map(button => [button, button.getBoundingClientRect()]));
  function guard(before) {
    buttons().forEach(button => {
      const was = before.get(button), is = button.getBoundingClientRect();
      if (was && Math.abs(was.top - is.top) + Math.abs(was.left - is.left) < 5) return;
      clearTimeout(fresh.get(button));
      button.classList.add('is-fresh');
      fresh.set(button, setTimeout(() => {
        fresh.delete(button);
        button.classList.remove('is-fresh');
      }, 700));
    });
  }
  document.addEventListener('click', ev => {
    if (!ev.detail || !fresh.has(ev.target.closest?.('button'))) return; // the keyboard has to get there first
    ev.preventDefault();
    ev.stopImmediatePropagation();
  }, true);

  // --- reading the page again ----------------------------------------------------------
  const asking = new WeakSet(), again = new WeakSet();
  let timer;

  // The end of the page, or the question when that would leave it out of sight.
  function toEnd() {
    const ask = document.querySelector('.run-page .need');
    const end = document.documentElement.scrollHeight - window.innerHeight;
    const top = ask ? ask.getBoundingClientRect().top + window.scrollY - 70 : end;
    window.scrollTo(0, Math.min(end, top));
  }

  const atEnd = () => window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 120;

  const refresh = () => Promise.all(roots().map(renewPage));

  async function renewPage(page) {
    // What somebody holds stays under their finger.
    if (asking.has(page) || page.querySelector('[data-held]')) { again.add(page); return; }
    asking.add(page);
    try {
      const url = new URL(page.dataset.live, location);
      const from = page.querySelector('[data-from]')?.dataset.from;
      if (from) url.searchParams.set('from', from);
      const answer = await fetch(url, { headers: { Accept: 'text/html' } });
      if (answer.status === 404) delete page.dataset.live; // it was deleted
      if (!answer.ok || answer.redirected || !page.isConnected) return;
      const came = parse(await answer.text());
      const next = came.querySelector('[data-live="' + CSS.escape(page.dataset.live) + '"]') || came.querySelector('[data-live]');
      if (!next) return;
      // The language changed on another page. A draft is worth more than that.
      const other = answer.headers.get('Content-Language') !== document.documentElement.lang;
      if (other && ![...document.querySelectorAll('form')].some(inUse)) return loadAgain();
      // The first machine brings the form, and that takes the whole page.
      if (next.querySelectorAll('[data-part]').length !== page.querySelectorAll('[data-part]').length) {
        if (![...document.querySelectorAll('form')].some(inUse)) return location.reload();
        // What somebody writes is worth more than a page that is up to date.
        failures.say('machines', t('Your machines changed since this page was opened. Copy what you wrote before you load it again.'), () => location.reload(), t('Reload'));
        return;
      }
      if (page.querySelector('[data-held]')) { again.add(page); return; }
      const follow = atEnd() && 'run' in page.dataset, before = places();
      page.dataset.session = next.dataset.session || '';
      let changed = false;
      next.querySelectorAll('[data-part]').forEach(news => {
        const part = page.querySelector('[data-part="' + news.dataset.part + '"]');
        if (!part) return;
        if (news.dataset.title) document.title = news.dataset.title;
        if (news.dataset.from) part.dataset.from = news.dataset.from;
        changed = ('grows' in part.dataset ? grow(part, news) : replace(part, news)) || changed;
      });
      if (!changed) return;
      page.dispatchEvent(new CustomEvent('htmx:afterSwap', { bubbles: true, detail: {} }));
      if (follow) toEnd();
      guard(before);
    } catch { // the next piece of news tries again
    } finally {
      asking.delete(page);
      if (!page.querySelector('[data-held]') && again.delete(page)) soon();
    }
  }

  // Another script changed something.
  document.addEventListener('prosa:stale', () => refresh());

  // Somebody let go of what they held.
  document.addEventListener('prosa:letgo', () => { if (roots().some(page => again.delete(page))) soon(); });

  function soon(wait = 120) {
    clearTimeout(timer);
    timer = setTimeout(refresh, wait);
  }

  async function count() {
    const bar = document.querySelector('.top-room');
    const answer = bar && await fetch('/inbox/count').catch(() => null);
    if (!answer?.ok || answer.redirected) return;
    const fresh = document.createElement('template'), old = bar.querySelector('.top-note');
    fresh.innerHTML = await answer.text();
    const note = fresh.content.querySelector('.top-note');
    if (note?.textContent === old?.textContent) return;
    const held = old?.matches(':focus');
    old?.remove();
    if (note) bar.prepend(note);
    if (held) note?.focus({ preventScroll: true });
  }

  let counting;
  document.addEventListener('prosa:news', ev => {
    const { kind, id } = ev.detail;
    if (kind === 'again') return catchUp(); // the browser kept this page for a while
    if (kind !== 'session') {
      clearTimeout(counting);
      counting = setTimeout(count, 400);
    }
    const concerns = page => {
      const { run, board, card, session } = page.dataset;
      if (kind === 'card') return board ? id.startsWith(board + '/') : card ? card === id : !run;
      if (board || card) return false; // the news of the card comes too
      return kind === 'run' ? !run || run === id : run && session === id;
    };
    if (roots().some(concerns)) soon();
  });

  // News may get lost on the way, and a machine that goes away sends none.
  const catchUp = () => {
    if (document.hidden) return;
    refresh();
    count();
  };
  setInterval(() => { if (!document.hidden) refresh(); }, 15000);
  setInterval(() => { if (!document.hidden) count(); }, 60000);
  document.addEventListener('visibilitychange', catchUp);

  // --- forms that stay on the page -------------------------------------------------------
  // What someone writes has a name, so that sending it twice is asking once.
  const newName = () => [...crypto.getRandomValues(new Uint8Array(16))].map(n => n.toString(16).padStart(2, '0')).join('');

  // Going back to a page the browser kept brings a form that was sent.
  window.addEventListener('pageshow', ev => {
    if (!ev.persisted) return;
    document.querySelectorAll('form [name="request"]').forEach(field => { field.value = newName(); });
  });

  // --- the form that starts a run --------------------------------------------------------
  // A choice changes what else can be chosen, and the server knows how. What
  // somebody chose while it answered is asked again, and never overwritten.
  const drawing = new WeakMap(), held = new WeakMap(); // held: the press that waits for the settings
  const stale = new WeakSet(); // forms with settings that belong to an earlier choice

  function choices(form) {
    const all = new FormData(form);
    ['csrf', 'request', 'prompt'].forEach(name => all.delete(name));
    // The terms are what the page says that an agent may do there. They change
    // nothing for one that only looks.
    if (all.get('freedom') === 'look') all.delete('terms');
    return new URLSearchParams(all).toString();
  }

  function tell(form, words) {
    form.querySelector('.run-told')?.remove();
    if (!words) return;
    const p = document.createElement('p');
    p.className = 'notice run-told';
    p.setAttribute('role', 'status');
    p.textContent = words;
    form.querySelector('.btn-row').before(p);
  }

  // The field that somebody is in stays, with what the server says about it.
  function takeOver(field, news) {
    field = field.matches('.pick, .number') ? field.querySelector('[name]') : field;
    if (field.tagName === 'SELECT') {
      const { value } = news;
      field.replaceChildren(...news.childNodes);
      field.value = value;
      return;
    }
    if (field.type === 'radio' || field.type === 'checkbox') field.checked = news.checked;
    else field.value = news.value;
    ['disabled', 'max', 'placeholder'].forEach(name => { if (name in news) field[name] = news[name]; });
  }

  const listsClosed = async form => {
    while (form.isConnected && [...form.querySelectorAll('select')].some(isListOpen)) await new Promise(done => { setTimeout(done, 60); });
  };

  // Draws the settings again, and says whether they fit the choices by now.
  async function draw(form) {
    stale.add(form);
    for (;;) {
      const asked = choices(form);
      const answer = await fetch('/agents/runs/settings?' + asked, { redirect: 'manual', headers: { 'HX-Request': 'true' } }).catch(() => null);
      const next = answer?.ok && parse(await answer.text()).getElementById('run-settings');
      if (!next) {
        failures.say('settings', t('The other settings did not load, so they may not fit what you chose.'), () => redraw(form));
        return false;
      }
      await listsClosed(form); // its options are the ones that somebody looks at
      if (choices(form) !== asked) continue;
      failures.settle('settings');
      const kept = new Map(), old = form.querySelector('#run-settings');
      const pick = document.activeElement.closest('.pick, .number'), field = pick?.querySelector('[name]') || document.activeElement;
      if (field.name && old.contains(field)) {
        const same = field.type === 'radio' ? '[value="' + CSS.escape(field.value) + '"]' : '';
        const news = next.querySelector('[name="' + CSS.escape(field.name) + '"]' + same);
        if (news) kept.set(pick || field, news);
      }
      const before = places(), open = [...old.querySelectorAll('details')].map(details => details.open);
      renew(old, next, kept, takeOver);
      old.querySelectorAll('details').forEach((details, i) => { details.open = open[i]; });
      guard(before);
      stale.delete(form);
      return true;
    }
  }

  function redraw(form) {
    if (!drawing.has(form)) drawing.set(form, draw(form).finally(() => drawing.delete(form)));
    return drawing.get(form);
  }

  document.addEventListener('change', ev => {
    const form = ev.target.form;
    if (!form?.querySelector('#run-settings')) return;
    if (['project', 'agent', 'in_place'].includes(ev.target.name)) redraw(form);
  });

  // What was told goes when somebody chooses, and not when they leave a field on
  // the way to a button, which would move away from under them.
  document.addEventListener('input', ev => { if (ev.target.name !== 'prompt' && ev.target.form) tell(ev.target.form); });

  // Starting waits for the settings, and only goes on with what was in sight and
  // written when the button was pressed. Without them it starts nothing. Of two
  // buttons, the one pressed last counts.
  async function startWhenDrawn(form, button) {
    tell(form);
    const text = form.elements.prompt, waits = held.get(form);
    waits?.button?.classList.remove('is-used');
    button?.classList.add('is-used');
    held.set(form, { button, chose: choices(form), wrote: text.value });
    if (waits) return;
    const drawn = await redraw(form), press = held.get(form);
    held.delete(form);
    press.button?.classList.remove('is-used');
    if (!drawn) return;
    if (choices(form) !== press.chose) tell(form, t('The settings changed with what you chose. Look at them, then press the button again.'));
    else if (text.value !== press.wrote) tell(form, t('You went on writing, so nothing was sent. Press the button again when you are done.'));
    else form.requestSubmit(press.button);
  }

  // --- an answer says all that it should -------------------------------------------------
  function wrong(field, words) {
    field.setCustomValidity(words);
    field.reportValidity();
    field.form.addEventListener('input', ev => {
      field.setCustomValidity('');
      if (ev.target !== field) field.dispatchEvent(new Event('input', { bubbles: true })); // takes the words below it away
    }, { once: true });
    return true;
  }

  function unclear(form, button) {
    if (!form.matches('.run-ask') || !button?.value || button.name !== 'allow') return false;
    const own = form.querySelector('.run-own [type="text"]');
    if (own) return !own.value.trim() && wrong(own, t('Choose an answer, or write your own.'));
    const note = form.elements.note;
    if (note?.value.trim()) return wrong(note, t('This only goes along when you don’t allow it. Take it away to allow this.'));
    const open = [...form.querySelectorAll('.run-choice')].find(one => !one.querySelector(':checked') && !one.querySelector('[type="text"]').value.trim());
    return !!open && wrong(open.querySelector('[type="text"]'), t('Choose an answer, or write your own.'));
  }

  const named = new WeakMap(); // by form: what was sent, and its name
  // Of a reply, what it may do is for the next one too, and says nothing about a draft.
  const written = (form, data) => {
    const all = new URLSearchParams(data);
    if (form.matches('.run-reply')) all.delete('freedom');
    return all.toString();
  };

  // Before dialog.js, which sends the form of a dialog.
  document.addEventListener('submit', ev => {
    const form = ev.target;
    if (!drawing.has(form) && !stale.has(form)) return;
    ev.preventDefault();
    ev.stopImmediatePropagation();
    startWhenDrawn(form, ev.submitter);
  }, true);

  document.addEventListener('submit', async ev => {
    const form = ev.target, button = ev.submitter;
    if (ev.defaultPrevented) return;
    if (isOver(form)) return ev.preventDefault();
    if (unclear(form, button)) return ev.preventDefault();
    if (!('send' in form.dataset)) return;
    ev.preventDefault();
    if (form.ariaBusy) return;
    form.ariaBusy = 'true';
    button?.classList.add('is-used');
    // The keyboard of a phone goes now. After the answer, the focus is where the
    // person went meanwhile, and that may be another draft.
    const field = document.activeElement?.matches('input, textarea') && form.contains(document.activeElement) && document.activeElement;
    if (field) field.blur();
    const body = new URLSearchParams(new FormData(form, button)), text = body.toString();
    if (form.dataset.send === 'clear') {
      if (named.get(form)?.text !== text) named.set(form, { text, name: newName() });
      body.set('request', named.get(form).name);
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
      named.delete(form);
      // What was written or chosen since then stays.
      const had = body.get('freedom'), now = form.matches('.run-reply') && chosen(form);
      const same = written(form, new FormData(form, button)) === written(form, text);
      if (same && !('now' in form.dataset)) {
        form.reset();
        if (field?.isConnected && 'stay' in form.dataset && document.activeElement === document.body) field.focus({ preventScroll: true });
      }
      // The next reply starts with what this one had, but never with Full.
      if (now && now !== had) form.querySelectorAll('[name="freedom"]').forEach(field => { field.checked = field.value === now; });
      else if (now) settleFreedom(form, had === 'full' ? 'edit' : had);
      if (same && 'folds' in form.dataset) form.closest('details').open = false;
      form.dispatchEvent(new CustomEvent('prosa:sent', { bubbles: true, detail: body }));
      refresh();
      return;
    }
    if (field?.isConnected && document.activeElement === document.body) field.focus({ preventScroll: true });
    const version = answer?.status === 409 && form.elements.version;
    if (version) {
      // Somebody else was faster. The page shows theirs above the draft, and
      // sending it again is meant.
      await refresh();
      version.value = form.closest('[data-part]').querySelector('[data-version]').dataset.version;
    }
    const words = (answer?.status === 409 ? await answer.text() : t('This was not sent. Your login may have changed, or the panel does not answer.')).trim();
    if ('now' in form.dataset) form.reset(); // back to what holds
    if (!form.dispatchEvent(new CustomEvent('prosa:refused', { bubbles: true, cancelable: true, detail: words }))) return;
    failures.say('send', words, () => location.reload(), t('Reload'));
  });

  document.addEventListener('keydown', ev => {
    if (ev.key !== 'Enter' || !(ev.ctrlKey || ev.metaKey) || !ev.target.matches?.('.run-new textarea, .card-page textarea')) return;
    ev.preventDefault();
    ev.target.form.requestSubmit(ev.target.form.querySelector('.btn-primary'));
  }, true); // a dialog keeps the keys to itself

  // The page of a run has no panel at its side, so a subagent opens in Sessions.
  document.addEventListener('click', ev => {
    if (ev.target.closest('.run-page a[hx-get]')) ev.stopPropagation();
  }, true);

  // A conversation that goes on opens at its end.
  if (document.querySelector('.run-page .run-pulse, .run-page .need')) toEnd();
})();
