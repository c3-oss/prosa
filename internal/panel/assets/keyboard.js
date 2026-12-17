(function () {
  const feedLink = ".session-feed a.feed-row[href]";
  let opener;

  function closeSidePanel(restoreFocus) {
    const panel = document.querySelector("#side-panel");
    if (!panel || !panel.innerHTML.trim()) return;
    panel.replaceChildren();
    const url = new URL(window.location);
    url.searchParams.delete("session");
    window.history.replaceState({}, "", url);
    if (restoreFocus && opener?.isConnected) opener.focus();
    opener = null;
  }

  document.addEventListener("keydown", function (ev) {
    if (ev.defaultPrevented || ev.isComposing || ev.ctrlKey || ev.altKey || ev.metaKey || ev.shiftKey) return;
    const target = ev.target;
    if (target.isContentEditable || target.closest("input, textarea, select")) {
      if (ev.key === "Escape" && target.matches("input, textarea")) target.blur();
      return;
    }
    if (ev.key === "Escape") {
      closeSidePanel(true);
      return;
    }
    if (target.closest("button, [role=button], #side-panel")) return;
    if (ev.key === "/") {
      ev.preventDefault();
      const search = document.querySelector("#search");
      if (search) search.focus();
      else window.location.href = "/sessions";
      return;
    }
    if (ev.key !== "j" && ev.key !== "k") return;
    const links = Array.from(document.querySelectorAll(feedLink));
    if (!links.length) return;
    ev.preventDefault();
    const index = links.indexOf(document.activeElement);
    const next = ev.key === "j" ? index + 1 : index - 1;
    const link = links[Math.max(0, Math.min(links.length - 1, next))];
    link.focus({ preventScroll: true });
    link.scrollIntoView({ block: "nearest" });
  });

  document.addEventListener("htmx:beforeRequest", function (ev) {
    if (ev.target.matches(feedLink)) opener = ev.target;
  });

  document.addEventListener("htmx:afterSwap", function (ev) {
    if (ev.target.id === "side-panel") ev.target.querySelector(".sp-close")?.focus();
  });

  document.addEventListener("click", function (ev) {
    if (ev.target.closest(".sp-close")) {
      closeSidePanel(true);
      return;
    }
    if (ev.target.closest('#side-panel, a[href*="session="]')) return;
    closeSidePanel(false);
  });
})();
