// Counts the sessions that arrive while the page is open.
(function () {
  if (typeof EventSource === "undefined") return;
  let count = 0;

  function paint() {
    const badge = document.getElementById("new-sessions-count");
    if (!badge) return;
    badge.textContent = String(count);
    badge.classList.toggle("zero", count === 0);
  }

  new EventSource("/events").addEventListener("session.changed", () => {
    count += 1;
    paint();
  });
  document.addEventListener("htmx:historyRestore", paint);
})();
