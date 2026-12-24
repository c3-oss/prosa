(function () {
  const feedLink = ":is(.session-feed a.feed-row[href], .board-card:not([hidden], .is-out) > a.board-open)";
  const mobile = window.matchMedia("(max-width: 760px)");
  let opener;

  // On a phone the panel is the whole page. A card lies over its board.
  const covers = () => mobile.matches || !!document.querySelector('.app[data-beside="board"]');

  function syncBackground() {
    const panel = document.getElementById("side-panel");
    if (!panel) return;
    panel.inert = !panel.firstElementChild;
    const covered = covers() && !panel.inert;
    document.querySelectorAll(".skip, .app > :not(#side-panel)").forEach(el => {
      el.inert = covered && (mobile.matches || !el.matches(".top"));
    });
    if (covered && !panel.contains(document.activeElement)) panel.focus();
  }

  // What an address shows beside the list: a session, or a card of a board.
  function shownAt(href) {
    const url = new URL(href);
    return url.searchParams.get("session") || (url.pathname.match(/^\/boards\/[^/]+\/(\d+)$/) || [])[1];
  }

  function linkFor(id) {
    return id && Array.from(document.querySelectorAll(feedLink)).find(link => shownAt(link.href) === id);
  }

  // A subagent has no row of its own, so its parent's row stays marked.
  function markOpen(row) {
    document.querySelectorAll(feedLink + ".is-open").forEach(el => el.classList.remove("is-open"));
    row?.classList.add("is-open");
  }

  function restorePanel() {
    const id = shownAt(window.location.href);
    opener = linkFor(id);
    markOpen(opener);
    opener?.scrollIntoView({ block: "nearest" });
    syncBackground();
    const panel = document.getElementById("side-panel");
    if (id && panel?.firstElementChild) panel.focus({ preventScroll: true });
  }

  function inSight(row) {
    const box = row?.getBoundingClientRect();
    return box?.height > 0 && box.top >= 72 && box.bottom <= window.innerHeight;
  }

  // The rows change height when the list gets narrower or wider. Returns what
  // puts the row the reader sees back where it was. The top stays the top.
  function holdPlace(row) {
    if (!window.scrollY) return () => {};
    if (!inSight(row)) row = Array.from(document.querySelectorAll(feedLink)).find(inSight);
    const top = row?.getBoundingClientRect().top;
    return () => row?.isConnected && window.scrollBy(0, row.getBoundingClientRect().top - top);
  }

  function closeSidePanel(restoreFocus, preventScroll = false) {
    const panel = document.querySelector("#side-panel");
    if (!panel?.firstElementChild) return;
    const putBack = holdPlace(opener), { back } = panel.firstElementChild.dataset;
    panel.replaceChildren();
    window.failures?.settle(panel);
    window.failures?.sweep();
    putBack();
    markOpen(null);
    syncBackground();
    const url = new URL(window.location);
    if (back) url.pathname = back;
    url.searchParams.delete("session");
    window.history.replaceState({}, "", url);
    if (restoreFocus && !document.activeElement.matches(feedLink)) {
      if (opener?.isConnected) opener.focus({ preventScroll });
      opener = null;
    }
  }

  // The bar above leaves with the page. While the list is at its top, reading
  // the session beside it moves the bar too.
  // Going back replaces both, so they are looked up each time.
  const barHeight = () => document.querySelector(".top")?.offsetHeight || 0;
  function fitPanel() {
    document.getElementById("side-panel")?.style.setProperty("--bar", Math.max(0, barHeight() - window.scrollY) + "px");
  }
  fitPanel();
  window.addEventListener("scroll", fitPanel, { passive: true });
  window.addEventListener("resize", fitPanel, { passive: true });
  document.addEventListener("scroll", ev => {
    if (ev.target.id !== "side-panel" || mobile.matches || window.scrollY > barHeight()) return;
    window.scrollTo(0, Math.min(ev.target.scrollTop, barHeight()));
  }, { capture: true, passive: true });

  mobile.addEventListener("change", syncBackground);
  document.addEventListener("htmx:historyRestore", () => { fitPanel(); restorePanel(); });
  restorePanel();
  if (window.location.hash === "#search") document.getElementById("search")?.focus();

  document.addEventListener("keydown", function (ev) {
    if (ev.defaultPrevented || ev.isComposing || ev.metaKey) return;
    const altGraphSlash = ev.key === "/" && ev.getModifierState("AltGraph");
    if ((ev.ctrlKey || ev.altKey) && !altGraphSlash) return;
    const target = ev.target;
    if (target.isContentEditable || target.closest("input, textarea, select")) {
      if (ev.key === "Escape" && target.matches("input, textarea")) target.blur();
      return;
    }
    if (ev.key === "Escape") {
      closeSidePanel(true);
      return;
    }
    if (ev.key === "/") {
      ev.preventDefault();
      const search = Array.from(document.querySelectorAll("#search, #site-search")).find(el => el.checkVisibility());
      if (search) {
        if (mobile.matches) closeSidePanel(false);
        search.focus();
      } else {
        window.location.href = "/sessions#search";
      }
      return;
    }
    const key = ev.key.toLowerCase();
    if (ev.shiftKey || (key !== "j" && key !== "k")) return;
    const links = Array.from(document.querySelectorAll(feedLink));
    if (!links.length) return;
    ev.preventDefault();
    const index = links.indexOf(target.closest(feedLink) || opener);
    if (covers()) closeSidePanel(false);
    const next = key === "j" ? index + 1 : index - 1;
    const link = links[Math.max(0, Math.min(links.length - 1, next))];
    link.focus({ preventScroll: true });
    link.scrollIntoView({ block: "nearest" });
  });

  let putBack;
  document.addEventListener("htmx:beforeSwap", function (ev) {
    if (ev.target.id === "side-panel") putBack = holdPlace(ev.detail.requestConfig?.elt.closest(feedLink));
  });

  document.addEventListener("htmx:afterSwap", function (ev) {
    if (ev.target.id !== "side-panel") return;
    putBack?.();
    document.getElementById("missing-session")?.remove();
    const source = ev.detail.requestConfig?.elt;
    if (source?.matches(feedLink)) opener = source;
    else opener = linkFor(ev.detail.pathInfo?.requestPath.split("/").pop()) || opener;
    markOpen(opener);
    opener?.scrollIntoView({ block: "nearest" });
    syncBackground();
    ev.target.scrollTop = 0;
    if (mobile.matches || document.activeElement === source || document.activeElement === document.body) {
      ev.target.focus({ preventScroll: true });
    }
  });

  // Leave modified feed clicks to the browser before HTMX intercepts them.
  document.addEventListener("click", function (ev) {
    if ((ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) && ev.target.closest(feedLink)) {
      ev.stopPropagation();
    }
  }, true);

  document.addEventListener("click", function (ev) {
    const beside = ev.target.matches('.app[data-beside="board"]'); // the shade over the board
    if (beside || ev.target.closest(".sp-close")) closeSidePanel(true, ev.detail > 0);
  });
})();
