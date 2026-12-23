(function () {
  const feedLink = ".session-feed a.feed-row[href]";
  const mobile = window.matchMedia("(max-width: 760px)");
  let opener;

  function syncBackground() {
    const panel = document.getElementById("side-panel");
    if (!panel) return;
    panel.inert = !panel.firstElementChild;
    const covered = mobile.matches && !panel.inert;
    document.querySelectorAll(".app > :not(#side-panel)").forEach(el => {
      el.inert = covered;
    });
    if (covered && !panel.contains(document.activeElement)) panel.focus();
  }

  function linkFor(id) {
    return id && Array.from(document.querySelectorAll(feedLink))
      .find(link => new URL(link.href).searchParams.get("session") === id);
  }

  // A subagent has no row of its own, so its parent's row stays marked.
  function markOpen(row) {
    document.querySelectorAll(feedLink + ".is-open").forEach(el => el.classList.remove("is-open"));
    row?.classList.add("is-open");
  }

  function restorePanel() {
    const id = new URLSearchParams(window.location.search).get("session");
    opener = linkFor(id);
    markOpen(opener);
    opener?.scrollIntoView({ block: "center" });
    syncBackground();
    const panel = document.getElementById("side-panel");
    if (id && panel?.firstElementChild) panel.focus();
  }

  function closeSidePanel(restoreFocus, preventScroll = false) {
    const panel = document.querySelector("#side-panel");
    if (!panel?.firstElementChild) return;
    panel.replaceChildren();
    markOpen(null);
    syncBackground();
    const url = new URL(window.location);
    url.searchParams.delete("session");
    window.history.replaceState({}, "", url);
    if (restoreFocus && !document.activeElement.matches(feedLink)) {
      if (opener?.isConnected) opener.focus({ preventScroll });
      opener = null;
    }
  }

  mobile.addEventListener("change", syncBackground);
  document.addEventListener("htmx:historyRestore", restorePanel);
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
    if (mobile.matches) closeSidePanel(false);
    const next = key === "j" ? index + 1 : index - 1;
    const link = links[Math.max(0, Math.min(links.length - 1, next))];
    link.focus({ preventScroll: true });
    link.scrollIntoView({ block: "nearest" });
  });

  document.addEventListener("htmx:afterSwap", function (ev) {
    if (ev.target.id !== "side-panel") return;
    const source = ev.detail.requestConfig?.elt;
    if (source?.matches(feedLink)) opener = source;
    else opener = linkFor(ev.detail.pathInfo?.requestPath.split("/").pop()) || opener;
    markOpen(opener);
    opener?.scrollIntoView({ block: "nearest" });
    syncBackground();
    ev.target.scrollTop = 0;
    if (mobile.matches || document.activeElement === source || document.activeElement === document.body) {
      ev.target.focus();
    }
  });

  // Leave modified feed clicks to the browser before HTMX intercepts them.
  document.addEventListener("click", function (ev) {
    if ((ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) && ev.target.closest(feedLink)) {
      ev.stopPropagation();
    }
  }, true);

  document.addEventListener("click", function (ev) {
    if (ev.target.closest(".sp-close")) closeSidePanel(true, ev.detail > 0);
  });
})();
