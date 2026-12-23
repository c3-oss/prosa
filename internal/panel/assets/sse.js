// Counts the sessions that arrive or change while the page is open.
(function () {
  if (typeof EventSource === "undefined") return;
  const seen = new Set();

  function paint() {
    const badge = document.getElementById("new-sessions-count");
    if (!badge) return;
    badge.textContent = String(seen.size);
    badge.classList.toggle("zero", seen.size === 0);
  }

  new EventSource("/events").addEventListener("session.changed", event => {
    seen.add(event.data);
    paint();
  });
  document.addEventListener("htmx:historyRestore", paint);
})();
