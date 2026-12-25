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
  let moment = ""; // up to which this page has all changes
  function listen() {
    events = new EventSource(moment ? `/events?after=${encodeURIComponent(moment)}` : "/events");
    events.addEventListener("moment", event => { moment = event.data; });
    events.addEventListener("session.changed", event => {
      seen.add(event.data);
      paint();
    });
  }
  listen();
  // A page that the browser keeps for the way back would hold its connection,
  // and a browser opens only six to one address. Back here, it asks for what
  // came meanwhile.
  window.addEventListener("pagehide", () => events.close());
  window.addEventListener("pageshow", event => { if (event.persisted) listen(); });
  document.addEventListener("htmx:historyRestore", paint);
})();
