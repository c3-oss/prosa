// Opens every page of a running panel in every language, at six widths and in
// both shapes, and measures what does not fit. It uses the settings of the dev
// login meanwhile, and puts them back. It needs Google Chrome or Chromium
// (CHROME=path):
//
//   node scripts/layout.mjs http://localhost:7070 [languages] [page filter]
//
// The language en-XA is English a third longer: it shows where there is little
// room for a new one.
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const [base, languages = 'en-US,pt-BR,es-ES', filter = ''] = process.argv.slice(2);
if (!base) throw new Error('usage: node scripts/layout.mjs <address of the panel> [languages] [page filter]');
const widths = [320, 360, 390, 768, 1024, 1440];
const shapes = ['sharp', 'round'];
const tested = languages.split(',');
const tabs = 4;

// --- the pages --------------------------------------------------------------------
const jar = new Map();
async function get(path, options = {}) {
  const res = await fetch(base + path, { redirect: 'manual', ...options, headers: { cookie: [...jar].map(([k, v]) => `${k}=${v}`).join('; '), ...options.headers } });
  for (const line of res.headers.getSetCookie()) jar.set(...line.split(';')[0].split(/=(.*)/s, 2));
  return res;
}
async function read(path) {
  const res = await get(path);
  if (res.status !== 200) throw new Error(`${path} answers with the status ${res.status}.`);
  return res.text();
}
const login = await read('/login?switch=1');
const csrf = login.match(/name="csrf" value="([^"]*)"/)?.[1] ?? '';
await get('/dev-login', { method: 'POST', body: new URLSearchParams({ csrf }), headers: { origin: base } });
await get('/?view=log'); // the first page names the organization in the cookie

// A page keeps the window it was last opened with, so every address says one.
let pages = [];
async function findPages() {
  const first = async (path, pattern) => {
    const link = (await read(path)).match(pattern)?.[1];
    if (!link) console.error(`${path} has no link to follow, so the page behind it is not measured.`);
    return link?.replaceAll('&amp;', '&');
  };
  // Someone alone has no pages about others.
  const settings = await read('/settings');
  const shared = settings.includes('href="/settings/access"');
  const inOne = settings.includes('href="/settings/general"');
  const people = shared ? ['/settings/privacy', '/settings/teams', '/settings/teams/new', '/settings/access', '/settings/activity', '/?view=log&last=30d&who=everyone', '/sessions?last=30d&who=everyone', '/projects?last=30d&who=everyone', '/insights?last=30d&who=everyone', '/insights/issues?last=30d&who=everyone'] : [];
  pages = [
    '/login', '/login?switch=1', '/join/none', '/welcome/computer', '/?view=log&last=30d', '/?view=log&last=all&by=tokens', '/?view=day', '/?view=week', '/?view=month', '/?view=year', '/?view=log&last=30d&agent=nobody',
    '/sessions?last=30d', '/sessions?last=30d&q=payment', '/sessions?last=30d&q=nothing-has-this', '/projects?last=30d', '/projects?last=all&by=tokens', '/projects?last=12h',
    ...['', '/time', '/spend', '/models', '/tools', '/delegation', '/issues'].map(page => `/insights${page}?last=30d`), '/insights/spend?last=12h', '/insights/spend?last=all',
    '/profiles?last=30d', noDevices ? '/devices' : '/devices?last=30d', '/settings', '/settings/appearance', '/settings/app-tokens', '/settings/app-tokens/new', '/settings/account', '/settings/storage', '/settings/storage/change', '/settings/storage/change?kind=s3&of=cloudflare', '/settings/storage/change?kind=folder', '/settings/storage/checks', '/nowhere', '/cli/authorize?request_id=none',
    await first('/projects?last=30d', /class="tile [^>]*href="([^"]+)"/), await first('/projects?last=30d', /class="map-region" href="([^"]+)"/),
    await first('/profiles?last=30d', /href="(\/profiles\?agent[^"]+)"/), !noDevices && await first('/devices?last=30d', /href="(\/devices[/?][^"]+)"/),
    await first('/settings/storage/change', /href="(\/settings\/storage\/change\?to=[^"]+)"/),
    await first('/sessions?last=30d', /class="[^"]*feed-row[^"]*"[^>]*href="([^"]+)"/),
    ...inOne ? ['/settings/general', '/settings/general/new', '/settings/general/rename', '/settings/members', '/settings/members/invite', '/settings/members/former', '/settings/account/name', '/welcome/people'] : [],
    shared && await first('/settings/teams', /href="(\/settings\/teams\/(?!new)[^"]+)"/),
    ...people,
  ].filter(page => page && page.includes(filter));
  if (!pages.length) throw new Error('no page has ' + filter);
}
// The pages that answer with an error, and those that nobody has chosen a shape for.
const statuses = { '/nowhere': 404, '/join/none': 404 };
const plain = /^\/login/;

// --- what is measured, in the page --------------------------------------------------
function measure(wide) {
  const found = [];
  const root = document.documentElement;
  const unseen = el => el && (getComputedStyle(el).clipPath === 'inset(50%)' || unseen(el.parentElement)); // only for a screen reader
  const shown = el => el.checkVisibility({ opacityProperty: true, visibilityProperty: true }) && !unseen(el);
  const name = el => {
    const own = el.classList?.length ? '.' + [...el.classList].slice(0, 2).join('.') : '';
    return (el.parentElement?.className?.split?.(' ')[0] ?? '') + ' > ' + el.tagName.toLowerCase() + own;
  };
  const say = (kind, el, text) => found.push({ kind, where: name(el), text: (text ?? el.textContent).trim().replace(/\s+/g, ' ').slice(0, 70) });
  // What people wrote may be cut, with the whole of it a click away.
  const written = '.switcher .menu-value, .cal-date, .cal-bar, .line-title, .feed-title, .plate, .bubble, .tool-entry, [title], .blk, .tile, .menu-option, .mono, pre, code, .bars-name, .legend, .day-place, td, .cal-tile, .map-region, .branch-name';

  if (root.scrollWidth > wide) {
    const past = [...document.body.querySelectorAll('*')].filter(el => shown(el) && el.getBoundingClientRect().right > wide + 1);
    say('scrolls sideways', past.at(-1) ?? root);
  }
  // The nearest element that cuts what leaves it or scrolls it, and the layer
  // that lies over the page.
  const known = new Map([[document.body, {}]]);
  const around = el => {
    if (!el) return {};
    if (known.has(el)) return known.get(el);
    const style = getComputedStyle(el), flow = style.overflowX + style.overflowY, above = around(el.parentElement);
    const over = /fixed|sticky/.test(style.position) || el.matches('.pop, [popover], dialog');
    const out = over ? { layer: el } : { ...above };
    if (/auto|scroll/.test(flow)) Object.assign(out, { scrolls: true, clip: null });
    else if (/hidden|clip/.test(flow)) Object.assign(out, { scrolls: false, clip: el });
    known.set(el, out);
    return out;
  };
  const margin = Math.min(...[...document.querySelectorAll('.top .brand, h1')].map(el => el.getBoundingClientRect().left)); // of the page
  // Whose session it is has a line of its own on a phone.
  for (const row of document.querySelectorAll('.line-meta, .cal-date-head > span')) {
    const parts = [...row.children].filter(el => !el.matches('.line-person')).map(el => [...el.getClientRects()].filter(r => r.width > 1 && r.height > 1)).filter(rects => rects.length);
    const middles = parts.flat().map(r => r.top + r.height / 2);
    if (shown(row) && Math.max(...middles) - Math.min(...middles) > 8) say('breaks its row', row);
  }
  for (const title of document.querySelectorAll('.line-title, .feed-title, .project-name .plate')) {
    if (shown(title) && title.scrollWidth > title.clientWidth + 1 && title.clientWidth < 90) say('no room', title);
  }
  const pen = document.createElement('canvas').getContext('2d');
  for (const field of document.querySelectorAll('input[placeholder]')) {
    const style = getComputedStyle(field);
    pen.font = style.font;
    if (shown(field) && pen.measureText(field.placeholder).width > field.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight) + 1) say('cut hint', field, field.placeholder);
  }
  const boxes = [];
  const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  const range = document.createRange();
  for (let node = walk.nextNode(); node; node = walk.nextNode()) {
    const el = node.parentElement;
    if (!node.data.trim() || !el || el.closest('script, style, noscript') || !shown(el)) continue;
    range.selectNodeContents(node);
    const rects = [...range.getClientRects()].filter(r => r.width > 1 && r.height > 1);
    if (!rects.length) continue;
    const box = range.getBoundingClientRect();
    const { clip, scrolls, layer } = around(el);
    if (clip) {
      if (getComputedStyle(clip).clipPath === 'inset(50%)') continue; // for screen readers
      const edge = clip.getBoundingClientRect();
      if (box.left >= edge.right || box.top >= edge.bottom || box.bottom <= edge.top || box.right <= edge.left) continue; // folded away
      if ((box.right > edge.right + 1.5 || box.left < edge.left - 1.5 || box.bottom > edge.bottom + 4) && !el.closest(written)) say('cut', el);
    } else if (!scrolls && (box.right > wide + 1 || !layer && box.left < margin - 1.5)) say('outside', el);
    const button = el.closest('.btn, .tab, .seg a, .seg button, summary, .th-sort, .tag, th, .kind, li > time');
    if (button && !button.closest('.bubble') && !button.matches('.plate')) {
      const lines = new Set(rects.map(r => Math.round(r.top / 6)));
      if (lines.size > 1 && !button.matches('th, .door-actions .btn, .door-people .btn')) say('wrapped', button);
      const edge = button.getBoundingClientRect();
      if (!clip && (box.right > edge.right + 1 || box.left < edge.left - 1)) say('leaves its box', button);
    }
    if (/^\S{2,18}$/.test(node.data.trim()) && !el.closest(written + ', code') && new Set(rects.map(r => Math.round(r.top))).size > 1) say('broken word', el);
    // The box of a line is taller than its letters.
    for (const { top, bottom, left, right, height } of rects) boxes.push({ el, r: { top: top + height / 5, bottom: bottom - height / 5, left, right }, layer, clip: clip?.getBoundingClientRect() });
  }
  boxes.sort((a, b) => a.r.top - b.r.top);
  for (let i = 0; i < boxes.length; i++) {
    const a = boxes[i];
    for (let k = i + 1; k < boxes.length && boxes[k].r.top < a.r.bottom; k++) {
      const b = boxes[k];
      if (a.el === b.el || a.layer !== b.layer || a.el.contains(b.el) || b.el.contains(a.el)) continue;
      const right = Math.min(a.r.right, b.r.right, a.clip?.right ?? 1e9, b.clip?.right ?? 1e9);
      const left = Math.max(a.r.left, b.r.left);
      const bottom = Math.min(a.r.bottom, b.r.bottom, a.clip?.bottom ?? 1e9, b.clip?.bottom ?? 1e9);
      if (right - left > 2 && bottom - b.r.top > 3) say('overlaps', a.el, a.el.textContent + ' × ' + b.el.textContent);
    }
  }
  return found;
}

// --- the browser --------------------------------------------------------------------
// What the run changes is put back at the end, the last thing first.
const undo = [];
let send, waiting, gone;
async function openBrowser() {
  const profile = mkdtempSync(join(tmpdir(), 'prosa-layout-'));
  undo.push(() => rmSync(profile, { recursive: true, force: true, maxRetries: 5 }));
  const chrome = spawn(process.env.CHROME ?? 'google-chrome', ['--headless=new', '--remote-debugging-port=0', '--disable-extensions', '--disable-component-extensions-with-background-pages', '--disable-features=BackForwardCache', '--hide-scrollbars', '--no-first-run', '--disable-background-timer-throttling', '--disable-backgrounding-occluded-windows', '--disable-renderer-backgrounding', `--user-data-dir=${profile}`, 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
  const over = new Promise(resolve => { chrome.on('close', resolve); chrome.on('error', resolve); });
  undo.push(() => { chrome.kill(); return over; });
  const address = await new Promise((resolve, reject) => {
    let out = '';
    chrome.stderr.on('data', data => { out += data; const m = out.match(/ws:\/\/\S+/); if (m) resolve(m[0]); });
    chrome.on('exit', () => reject(new Error('Chrome did not start:\n' + out)));
    chrome.on('error', reject);
  });
  const socket = new WebSocket(address);
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = () => reject(new Error('Chrome does not answer.')); });
  gone = new Promise((_, reject) => { socket.onclose = () => reject(new Error('Chrome closed before the end.')); });
  gone.catch(() => {}); // at the end it closes too
  let id = 0;
  const answers = new Map();
  waiting = new Map();
  socket.onmessage = ({ data }) => {
    const msg = JSON.parse(data);
    if (msg.id) answers.get(msg.id)(msg);
    else waiting.get(msg.sessionId + msg.method)?.();
  };
  send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
    answers.set(++id, msg => { answers.delete(msg.id); msg.error ? reject(new Error(method + ': ' + msg.error.message)) : resolve(msg.result); });
    socket.send(JSON.stringify({ id, method, params, sessionId }));
  });
}

// The shape and the language are chosen in Settings.
let token = '', saving = Promise.resolve(), over = false;
function choose(field, value) {
  saving = save(field, value);
  return saving;
}
async function save(field, value) {
  const res = await get('/settings/' + field, { method: 'POST', body: new URLSearchParams({ csrf: token, [field]: value }), headers: { origin: base } });
  if (res.headers.get('location') !== '/settings/appearance') throw new Error(`The panel did not save the ${field} ${value} (status ${res.status}).`);
}
// Each page keeps a window of its own, or follows the one chosen in Settings. A
// project's page has it at any address.
const windowed = ['/?view=log', '/sessions', '/projects', '/insights', '/profiles', '/devices', '/projects/no-project'];
const windowOf = async path => (await read(path)).match(/last=(\w+)[^>]*aria-current="true"/)?.[1];
const probes = ['12h', '7d', 'all'];
// The windows that pages have of their own: null follows Settings, and a page
// that is missing here is empty and shows none.
async function ownWindows() {
  const seen = [];
  for (const probe of probes.slice(0, 2)) {
    await save('window', probe);
    seen.push(await Promise.all(windowed.map(windowOf)));
  }
  return new Map(windowed.map((path, i) => {
    const [one, other] = seen.map(windows => windows[i]);
    if (one === probes[0] && other === probes[1]) return [path, null];
    if (one && one === other) return [path, one];
    if (path === '/devices' && !one && !other) return [];
    throw new Error(`${path} shows the window ${one}, then ${other}.`);
  }).filter(entry => entry.length));
}
async function restoreWindow(path, own) {
  const [before, after] = probes.filter(probe => probe !== own);
  await save('window', before); // a window like that of Settings is not kept
  await read(path + (path.includes('?') ? '&' : '?') + 'last=' + (own ?? '')); // an empty one is forgotten
  await save('window', after);
  if (await windowOf(path) !== (own ?? after)) throw new Error(`The panel did not save the window of ${path}.`);
}
let noDevices = false;
async function readSettings() {
  const page = await read('/settings');
  const chosen = name => page.match(new RegExp(name === 'language' ? 'value="([^"]+)"[^>]* selected' : `name="${name}" value="([^"]+)" checked`))?.[1];
  token = page.match(/name="csrf" value="([^"]*)"/)?.[1];
  const [shape, language, window] = ['shape', 'language', 'window'].map(chosen);
  if (!token || !shape || !language || !window) throw new Error('Settings does not say what is chosen.');
  undo.push(() => save('shape', shape), () => save('language', language), () => save('window', window));
  const own = await ownWindows();
  noDevices = !own.has('/devices');
  for (const [path, last] of own) undo.push(() => restoreWindow(path, last));
  await save('window', window);
}

let work = [], shape = '';
const report = new Map();
async function openTab() {
  // One context for each tab, so the login page can do without the cookies.
  const { browserContextId } = await send('Target.createBrowserContext');
  const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId });
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  const say = (method, params) => send(method, params, sessionId);
  const run = async expression => {
    const { result, exceptionDetails } = await say('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
    return result.value;
  };
  const open = async url => {
    const loaded = new Promise(resolve => waiting.set(sessionId + 'Page.loadEventFired', resolve));
    await say('Page.navigate', { url });
    await loaded;
  };
  await say('Page.enable');
  await say('Emulation.setFocusEmulationEnabled', { enabled: true });
  let last = '';
  return async () => { for (let job = work.shift(); job; job = work.shift()) {
    if (job.lang !== last) await open('about:blank'); // an open page would reload itself
    last = job.lang;
    if (job.page.startsWith('/login')) await say('Network.clearBrowserCookies');
    for (const [name, value] of [...(job.page.startsWith('/login') ? [] : jar), ['prosa_panel_lang', job.lang]]) await say('Network.setCookie', { name, value, url: base });
    await say('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false });
    const began = Date.now();
    await open(base + job.page);
    const seen = await run(`({ status: performance.getEntriesByType('navigation')[0].responseStatus, address: location.pathname + location.search, lang: document.documentElement.lang, shape: document.documentElement.dataset.shape })`);
    const wanted = { status: statuses[job.page] ?? 200, address: job.page, lang: job.lang, shape: plain.test(job.page) ? 'sharp' : shape };
    for (const what in wanted) if (seen[what] !== wanted[what]) throw new Error(`${job.page} in ${job.lang}: the ${what} is ${seen[what]}, not ${wanted[what]}`);
    await run('document.fonts.ready.then(() => 1)');
    const ready = Date.now();
    for (const width of widths) {
      await say('Emulation.setDeviceMetricsOverride', { width, height: 900, deviceScaleFactor: 1, mobile: width < 768 });
      const found = await run(`new Promise(done => requestAnimationFrame(() => requestAnimationFrame(() => done((${measure})(${width})))))`);
      for (const { kind, where, text } of found) {
        const key = [kind, where, text].join('\t');
        const at = report.get(key) ?? { pages: new Set(), langs: new Set(), widths: new Set(), shapes: new Set() };
        at.pages.add(job.page); at.langs.add(job.lang); at.widths.add(width); at.shapes.add(shape);
        report.set(key, at);
      }
    }
    if (process.env.TIMES) console.error(job.lang, job.page, ready - began, Date.now() - ready);
  } };
}
async function look() {
  const open = await Promise.all(Array.from({ length: tabs }, openTab));
  for (shape of shapes) {
    if (over) return;
    await choose('shape', shape);
    for (const lang of tested) {
      if (over) return;
      await choose('language', lang);
      work = pages.map(page => ({ lang, page }));
      await Promise.all(open.map(run => run()));
    }
  }
}
const stopped = new Promise((_, reject) => {
  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.once(signal, () => reject(new Error('Stopped before the end.')));
});
stopped.catch(() => {});
try {
  await readSettings();
  await findPages();
  await Promise.race([openBrowser(), stopped]);
  await Promise.race([look(), gone, stopped]);
} finally {
  over = true;
  work = [];
  await saving.catch(() => {}); // a choice on its way would land after the last one
  for (const step of undo.reverse()) {
    try { await step(); } catch (err) { console.error('Not put back: ' + err.message); process.exitCode = 1; }
  }
}
for (const [key, at] of [...report].sort()) {
  const [kind, where, text] = key.split('\t');
  console.log(`${kind}: ${where} "${text}"\n    ${[...at.langs].join(' ')}, ${[...at.widths].join(' ')} px, ${[...at.shapes].join(' and ')}, ${[...at.pages].slice(0, 3).join(' ')}`);
}
console.log(`${report.size} findings in ${pages.length} pages, ${tested.length} languages, ${widths.length} widths and ${shapes.length} shapes.`);
if (report.size) process.exitCode = 1;
