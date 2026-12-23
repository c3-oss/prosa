// The news from the server, on one connection. The bar counts the sessions that
// arrive or change while the page is open.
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
  const tell = (kind, id) => document.dispatchEvent(new CustomEvent("prosa:news", { detail: { kind, id } }));
  function listen() {
    events = new EventSource("/events");
    events.addEventListener("session.changed", event => {
      seen.add(event.data);
      paint();
      tell("session", event.data);
    });
    events.addEventListener("run.changed", event => tell("run", event.data));
    events.addEventListener("card.changed", event => tell("card", event.data));
  }
  listen();
  // A page that the browser keeps for the way back would hold its connection,
  // and a browser opens only six to one address.
  window.addEventListener("pagehide", () => events.close());
  window.addEventListener("pageshow", event => {
    if (!event.persisted) return;
    listen();
    tell("again", "");
  });
  document.addEventListener("htmx:historyRestore", paint);
})();
