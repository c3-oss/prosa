// Counts the sessions that arrive or change while the page is open.
(function () {
  if (typeof EventSource === "undefined") return;
  const seen = new Set();

  function paint() {
    const badge = document.getElementById("new-sessions-count");
    if (!badge) return;
    badge.textContent = grouped(seen.size);
    document.getElementById("new-sessions-word").textContent = tn(seen.size, 'new|new // sessions, after their number');
    badge.classList.toggle("zero", seen.size === 0);
  }

  let events;
  function listen() {
    events = new EventSource("/events");
    events.addEventListener("session.changed", event => {
      seen.add(event.data);
      paint();
    });
  }
  listen();
  // A page that the browser keeps for the way back would hold its connection,
  // and a browser opens only six to one address.
  window.addEventListener("pagehide", () => events.close());
  window.addEventListener("pageshow", event => { if (event.persisted) listen(); });
  document.addEventListener("htmx:historyRestore", paint);
})();
