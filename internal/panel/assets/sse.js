// The news from the server, on one connection. The bar counts the sessions that
// arrive or change while the page is open.
(function () {
  if (typeof EventSource === "undefined") return;
  const seen = new Set();

  function paint() {
    const badge = document.getElementById("new-sessions-count");
    if (!badge) return;
    badge.textContent = String(seen.size);
    badge.classList.toggle("zero", seen.size === 0);
  }

  const news = new EventSource("/events");
  const tell = (kind, id) => document.dispatchEvent(new CustomEvent("prosa:news", { detail: { kind, id } }));
  news.addEventListener("session.changed", event => {
    seen.add(event.data);
    paint();
    tell("session", event.data);
  });
  news.addEventListener("run.changed", event => tell("run", event.data));
  document.addEventListener("htmx:historyRestore", paint);
})();
