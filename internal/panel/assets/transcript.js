// Transcript interactions for the session side panel: per-bubble
// collapse, tool/thinking group disclosure, and collapse-all. All
// event-delegated — a transcript with thousands of turns installs a
// constant number of listeners instead of one component per message.

(function () {
  'use strict';

  function setBubbleCollapsed(bubble, collapsed) {
    bubble.classList.toggle('is-collapsed', collapsed);
    var meta = bubble.querySelector('.bubble-meta');
    if (meta) {
      meta.setAttribute('aria-expanded', String(!collapsed));
      meta.setAttribute('aria-label', collapsed ? t('Expand message') : t('Collapse message'));
    }
    var caret = bubble.querySelector('.bubble-caret');
    if (caret) caret.classList.toggle('is-open', !collapsed);
  }

  function setGroupOpen(group, open) {
    var entries = group.querySelector('.tool-group-entries, .thinking-entries');
    var summary = group.querySelector('.tool-group-summary, .thinking-summary');
    var caret = group.querySelector('.tool-group-caret, .thinking-caret');
    if (entries) {
      if (open) entries.removeAttribute('hidden');
      else entries.setAttribute('hidden', '');
    }
    if (summary) summary.setAttribute('aria-expanded', String(open));
    if (caret) caret.classList.toggle('is-open', open);
  }

  function toggleAllMessages(collapsed) {
    document.querySelectorAll('#side-panel .bubble').forEach(function (b) {
      setBubbleCollapsed(b, collapsed);
    });
    var btn = document.querySelector('#side-panel .sp-collapse-all');
    if (btn) {
      btn.setAttribute('aria-pressed', String(collapsed));
      btn.textContent = collapsed ? t('Expand all') : t('Collapse all');
      btn.title = collapsed ? t('Expand all messages') : t('Collapse all messages');
    }
  }

  // Prompts written by other agents run to several screens. They open short.
  const clampFrom = 560;

  function clampPrompts(root) {
    root.querySelectorAll('.bubble-user .bubble-body:not([data-measured])').forEach(function (body) {
      body.dataset.measured = '';
      if (body.scrollHeight < clampFrom) return;
      body.classList.add('is-clamped');
      const more = document.createElement('button');
      more.type = 'button';
      more.className = 'bubble-more';
      more.textContent = t('Show the whole message');
      body.after(more);
    });
  }

  function unclamp(body) {
    if (!body?.classList.contains('is-clamped')) return;
    body.classList.remove('is-clamped');
    body.parentElement.querySelector('.bubble-more')?.remove();
  }

  // Only a turn ID and its position, never transcript content. The server
  // sends the matching window again, including on a trip through history.
  const places = new Map();
  document.addEventListener('htmx:configRequest', ev => {
    const { elt, target, parameters } = ev.detail;
    if (target?.id !== 'side-panel') return;
    if (!target.contains(elt)) {
      places.clear();
      return;
    }
    const previous = places.get(new URL(elt.href).searchParams.get('session'));
    if (previous) parameters.turn = previous.turn;
  });

  document.addEventListener('htmx:beforeSwap', ev => {
    const panel = ev.target;
    if (panel.id !== 'side-panel' || !ev.detail.shouldSwap || !panel.contains(ev.detail.requestConfig.elt)) return;
    const session = panel.querySelector('.sp').dataset.session;
    const top = panel.getBoundingClientRect().top;
    const visible = top + (panel.querySelector('.sp-tools')?.offsetHeight || 0);
    const inView = el => {
      const box = el.getBoundingClientRect();
      return box.height && box.bottom > visible && box.top < top + panel.clientHeight;
    };
    const hit = panel.querySelector('[data-turn][aria-current=true]');
    const at = hit && inView(hit) ? hit : Array.from(panel.querySelectorAll('[data-turn]')).find(inView);
    if (!at || !panel.scrollTop) {
      places.delete(session);
      return;
    }
    const turn = at.dataset.turn;
    places.set(session, { turn, offset: at.getBoundingClientRect().top - top, hit: at === hit, open: at.open });
    const url = new URL(location.href);
    url.searchParams.set('turn', turn);
    history.replaceState(history.state, '', url);
  });

  function openTranscript() {
    clampPrompts(document);
    const panel = document.getElementById('side-panel');
    const sp = panel?.querySelector('.sp[data-anchor]');
    if (!sp) return;
    const { session, anchor } = sp.dataset;
    const turn = sp.querySelector('[data-turn="' + anchor + '"]');
    if (!turn) return;
    const group = turn.closest('.tool-group, .thinking-group');
    if (group) setGroupOpen(group, true);
    revealInList(turn);
    const saved = places.get(session);
    const returning = saved?.turn === anchor;
    if (returning) {
      const url = new URL(location.href);
      url.searchParams.set('turn', anchor);
      history.replaceState(history.state, '', url);
    }
    if (turn.matches('details')) turn.open = !returning || saved.open;
    if (!returning || saved.hit) {
      unclamp(turn.querySelector('.bubble-body'));
      turn.setAttribute('aria-current', 'true');
      turn.tabIndex = -1;
      turn.focus({ preventScroll: true });
    }
    const offset = returning ? saved.offset : Math.max(72, (panel.clientHeight - turn.offsetHeight) / 2);
    panel.scrollTop += turn.getBoundingClientRect().top - panel.getBoundingClientRect().top - offset;
  }
  openTranscript();
  document.addEventListener('htmx:historyRestore', openTranscript);
  document.addEventListener('htmx:afterSwap', ev => {
    if (ev.target.id === 'side-panel') openTranscript();
    else clampPrompts(document);
  });

  document.addEventListener('click', function (ev) {
    const more = ev.target.closest('.bubble-more');
    if (more) {
      unclamp(more.previousElementSibling);
      return;
    }
    var meta = ev.target.closest('.bubble-meta');
    if (meta) {
      var bubble = meta.closest('.bubble');
      if (bubble) setBubbleCollapsed(bubble, !bubble.classList.contains('is-collapsed'));
      return;
    }
    var summary = ev.target.closest('.tool-group-summary, .thinking-summary');
    if (summary) {
      var group = summary.closest('.tool-group, .thinking-group');
      if (group) setGroupOpen(group, summary.getAttribute('aria-expanded') !== 'true');
      return;
    }
    var all = ev.target.closest('.sp-collapse-all');
    if (all) toggleAllMessages(all.getAttribute('aria-pressed') !== 'true');
  });

  document.addEventListener('htmx:afterRequest', function (ev) {
    const button = ev.detail.target;
    if (!button?.matches('.raw-more') || document.activeElement !== document.body) return;
    const next = button.isConnected ? button : ev.target.querySelector('pre.raw:last-of-type');
    next?.focus({ preventScroll: true });
  });

  function highlightIn(el, re, matches) {
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT, {
      acceptNode: node => (node.parentElement && node.parentElement.tagName === 'MARK'
        ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT)
    });
    const nodes = [];
    while (walker.nextNode()) nodes.push(walker.currentNode);
    nodes.forEach(node => {
      const text = node.nodeValue;
      re.lastIndex = 0;
      if (!re.test(text)) return;
      re.lastIndex = 0;
      const frag = document.createDocumentFragment();
      let last = 0, m;
      while ((m = re.exec(text)) !== null) {
        if (m.index > last) frag.appendChild(document.createTextNode(text.slice(last, m.index)));
        const mark = document.createElement('mark');
        mark.className = 'search-match';
        mark.textContent = m[0];
        frag.appendChild(mark);
        matches.push(mark);
        last = re.lastIndex;
      }
      if (last < text.length) frag.appendChild(document.createTextNode(text.slice(last)));
      node.parentNode.replaceChild(frag, node);
    });
  }

  function findMatches(start, end, query) {
    const escaped = query.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const re = new RegExp(escaped, 'gi');
    const matches = [];
    for (let group = start; group && group !== end; group = group.nextElementSibling) {
      if (group.matches('.tool-group, .thinking-group')) setGroupOpen(group, true);
      group.querySelectorAll('details.tool-entry').forEach(d => { d.open = true; });
      group.querySelectorAll('.bubble-body, .tool-entry-body, .thinking-body, .spawn-reason[data-whole], .notice-entry .tool-entry-detail').forEach(el => highlightIn(el, re, matches));
    }
    return matches;
  }

  document.addEventListener('alpine:init', function () {
    Alpine.data('transcriptSearch', () => ({
      query: '',
      matches: [],
      activeIndex: -1,
      pending: false,
      partial: false,
      debounceId: null,

      init() {
        this.transcript = this.$root.closest('.sp-body').querySelector('section.transcript');
        this.firstGroup = this.transcript.querySelector(':scope > :not(.transcript-older)');
        this.lastGroup = this.transcript.querySelector('.transcript-newer')?.previousElementSibling || this.transcript.lastElementChild;
        this.partial = !!this.transcript.querySelector('.transcript-older, .transcript-newer');
        this.clearHighlights();
        this.$watch('query', () => {
          clearTimeout(this.debounceId);
          this.pending = !!this.query.trim();
          if (this.pending) this.debounceId = setTimeout(() => this.runSearch(), 200);
          else this.clearHighlights();
        });
      },

      destroy() {
        clearTimeout(this.debounceId);
      },

      get status() {
        if (!this.query.trim() || this.pending) return '';
        const values = { at: this.activeIndex + 1, all: this.matches.length };
        if (!values.all) return this.partial ? t('no matches in loaded turns') : t('no matches');
        return this.partial ? t('{at}/{all} in loaded turns // matches', values) : values.at + '/' + values.all;
      },

      pageLoaded(event) {
        if (event.target !== this.transcript || !event.detail.successful) return;
        const earlier = event.detail.target?.matches('.transcript-older');
        if (!earlier && !event.detail.target?.matches('.transcript-newer')) return;
        const older = this.transcript.querySelector('.transcript-older');
        const newer = this.transcript.querySelector('.transcript-newer');
        this.partial = !!(older || newer);
        if (document.activeElement === document.body) {
          ((earlier ? older : newer) || this.transcript).focus({ preventScroll: true });
        }
        const start = earlier ? older?.nextElementSibling || this.transcript.firstElementChild : this.lastGroup.nextElementSibling;
        const end = earlier ? this.firstGroup : newer;
        this.firstGroup = older?.nextElementSibling || this.transcript.firstElementChild;
        this.lastGroup = newer?.previousElementSibling || this.transcript.lastElementChild;
        if (!this.query.trim() || this.pending) return;
        const added = findMatches(start, end, this.query.trim());
        if (!added.length) return;
        this.matches = earlier ? added.concat(this.matches) : this.matches.concat(added);
        if (this.activeIndex < 0) this.select(0);
        else if (earlier) this.activeIndex += added.length;
      },

      runSearch() {
        if (!this.transcript.isConnected) return;
        this.clearHighlights();
        this.pending = false;
        const q = this.query.trim();
        if (!q) return;
        toggleAllMessages(false);
        this.matches = findMatches(this.firstGroup, null, q);
        if (this.matches.length) this.select(0);
      },

      clearHighlights() {
        this.matches = [];
        this.activeIndex = -1;
        const marks = this.transcript.querySelectorAll('mark.search-match');
        marks.forEach(mark => mark.replaceWith(document.createTextNode(mark.textContent)));
        if (marks.length) this.transcript.normalize();
      },

      select(index) {
        if (this.pending || !this.matches.length) return;
        this.matches[this.activeIndex]?.classList.remove('is-active');
        this.activeIndex = (index + this.matches.length) % this.matches.length;
        const current = this.matches[this.activeIndex];
        unclamp(current.closest('.bubble-body'));
        revealInList(current);
        current.classList.add('is-active');
        current.scrollIntoView({ block: 'center' });
      }
    }));
  });
})();
