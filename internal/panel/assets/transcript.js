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

  clampPrompts(document);
  document.addEventListener('htmx:afterSwap', () => clampPrompts(document));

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
        this.partial = !!this.transcript.querySelector('.transcript-older');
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
        if (!event.detail.target?.matches('.transcript-older')) return;
        const older = this.transcript.querySelector('.transcript-older');
        this.partial = !!older;
        if (document.activeElement === document.body) {
          (older || this.transcript).focus({ preventScroll: true });
        }
        // The new page ends just before the previous first turn.
        const end = this.firstGroup;
        this.firstGroup = older ? older.nextElementSibling : this.transcript.firstElementChild;
        if (!this.query.trim() || this.pending) return;
        const added = findMatches(this.firstGroup, end, this.query.trim());
        if (!added.length) return;
        this.matches = added.concat(this.matches);
        if (this.activeIndex < 0) this.select(0);
        else this.activeIndex += added.length;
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
