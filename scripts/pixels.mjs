// Compares every page of two running panels by pixels: the one of a branch and
// the one it started from. Both need the dev login and the same server. It uses
// the shape of the dev login meanwhile, and puts it back. It needs Google Chrome
// or Chromium (CHROME=path):
//
//   node scripts/pixels.mjs http://localhost:7070 http://localhost:7071 [folder] [page filter]
//
// Pages that differ are written to the folder: before, after, and what changed.
import { spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const [before, after, folder = join(tmpdir(), 'prosa-pixels'), filter = ''] = process.argv.slice(2);
if (!after) throw new Error('usage: node scripts/pixels.mjs <panel before> <panel after> [folder] [page filter]');
const sizes = [[1440, 900], [390, 844]], themes = ['atlas', 'gruvbox'], shapes = ['sharp', 'round'], tabs = 4;
// The link to the gallery is new on purpose. Nothing moves while it is drawn.
const still = '*, ::before, ::after { animation: none !important; transition: none !important; caret-color: transparent !important; } a[href="/design"] { display: none !important; }';

// --- the panels ----------------------------------------------------------------------
async function enter(base) {
  const jar = new Map();
  const get = async (path, options = {}) => {
    const res = await fetch(base + path, { redirect: 'manual', ...options, headers: { cookie: [...jar].map(one => one.join('=')).join('; '), ...options.headers } });
    for (const line of res.headers.getSetCookie()) jar.set(...line.split(';')[0].split(/=(.*)/s, 2));
    return res;
  };
  const post = async (path, fields) => {
    const csrf = (await (await get(path.startsWith('/dev') ? '/login' : '/settings')).text()).match(/name="csrf" value="([^"]*)"/)[1];
    return get(path, { method: 'POST', body: new URLSearchParams({ csrf, ...fields }), headers: { origin: base } });
  };
  await post('/dev-login', {});
  return { base, jar, post, read: async path => (await get(path)).text() };
}
const sides = await Promise.all([before, after].map(enter));
const link = async (path, pattern) => (await sides[0].read(path)).match(pattern)?.[1]?.replaceAll('&amp;', '&');
const pages = [
  '/?view=log&last=30d', '/?view=log&last=30d&agent=codex', '/?view=day', '/?view=week', '/?view=month', '/?view=year', '/?view=log&last=30d&agent=nobody',
  '/sessions?last=30d', '/sessions?last=30d&q=payment', '/sessions?last=30d&q=nothing-has-this', '/projects?last=30d', '/projects?last=30d&sort=name',
  ...['', '/time', '/spend', '/models', '/tools', '/delegation', '/issues'].map(page => `/insights${page}?last=30d`),
  '/profiles?last=30d', '/devices?last=30d', '/settings', '/nowhere',
  await link('/projects?last=30d', /class="tile [^>]*href="([^"]+)"/), await link('/projects?last=30d', /class="map-region" href="([^"]+)"/),
  await link('/profiles?last=30d', /href="(\/profiles\?agent[^"]+)"/), await link('/sessions?last=30d', /class="[^"]*feed-row[^"]*"[^>]*href="([^"]+)"/),
].filter(page => page?.includes(filter));

// --- the browser ------------------------------------------------------------------------
const profile = mkdtempSync(join(tmpdir(), 'prosa-pixels-'));
const chrome = spawn(process.env.CHROME ?? 'google-chrome', ['--headless=new', '--remote-debugging-port=0', '--hide-scrollbars', '--no-first-run', '--disable-renderer-backgrounding', '--disable-backgrounding-occluded-windows', `--user-data-dir=${profile}`, 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
const closed = new Promise(resolve => chrome.on('close', resolve));
const address = await new Promise((resolve, reject) => {
  let out = '';
  chrome.stderr.on('data', data => { out += data; const m = out.match(/ws:\/\/\S+/); if (m) resolve(m[0]); });
  chrome.on('error', reject);
  chrome.on('exit', () => reject(new Error('Chrome did not start:\n' + out)));
});
const socket = new WebSocket(address);
await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
let id = 0;
const answers = new Map(), waiting = new Map();
socket.onmessage = ({ data }) => {
  const msg = JSON.parse(data);
  if (msg.id) answers.get(msg.id)(msg); else waiting.get(msg.sessionId + msg.method)?.();
};
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  answers.set(++id, msg => { answers.delete(msg.id); msg.error ? reject(new Error(method + ': ' + msg.error.message)) : resolve(msg.result); });
  socket.send(JSON.stringify({ id, method, params, sessionId }));
});

async function openTab({ base, jar }) {
  // A window for each tab, because one behind another draws nothing.
  const { browserContextId } = await send('Target.createBrowserContext');
  const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId });
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  const say = (method, params) => send(method, params, sessionId);
  await say('Page.enable');
  await say('Emulation.setFocusEmulationEnabled', { enabled: true });
  for (const [name, value] of jar) await say('Network.setCookie', { name, value, url: base });
  const run = async expression => {
    const { result, exceptionDetails } = await say('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
    return result.value;
  };
  return {
    run,
    async open(page) {
      for (const url of ['about:blank', base + page]) { // an open page may load itself again
        const loaded = new Promise(resolve => waiting.set(sessionId + 'Page.loadEventFired', resolve));
        await say('Page.navigate', { url });
        await loaded;
      }
      // Home asks for the year once it is in view.
      await run(`(async () => {
        document.head.append(Object.assign(document.createElement('style'), { textContent: ${JSON.stringify(still)} }));
        await document.fonts.ready;
        for (let i = 0; i < 100 && document.querySelector('.is-loading, .htmx-request'); i++) await new Promise(r => setTimeout(r, 50));
      })()`);
    },
    async shoot(theme, [width, height]) {
      await say('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: width < 768 });
      const tall = await run(`(async () => {
        document.documentElement.dataset.theme = '${theme}';
        for (let i = 0; i < 2; i++) await new Promise(requestAnimationFrame);
        return Math.min(6000, document.documentElement.scrollHeight);
      })()`);
      return (await say('Page.captureScreenshot', { captureBeyondViewport: true, optimizeForSpeed: true, clip: { x: 0, y: 0, width, height: tall, scale: 1 } })).data;
    },
  };
}

// Runs in a page. Gives the share of pixels that differ and where they are.
async function compare(a, b) {
  const read = async data => createImageBitmap(await (await fetch('data:image/png;base64,' + data)).blob());
  const [one, two] = [await read(a), await read(b)];
  const width = Math.max(one.width, two.width), height = Math.max(one.height, two.height);
  const canvas = Object.assign(document.createElement('canvas'), { width, height }), pen = canvas.getContext('2d', { willReadFrequently: true });
  const pixels = image => { pen.clearRect(0, 0, width, height); pen.drawImage(image, 0, 0); return pen.getImageData(0, 0, width, height); };
  const p = pixels(one), q = pixels(two);
  let count = 0, top = height, bottom = 0, left = width, right = 0;
  for (let i = 0; i < p.data.length; i += 4) {
    if (p.data[i] === q.data[i] && p.data[i + 1] === q.data[i + 1] && p.data[i + 2] === q.data[i + 2] && p.data[i + 3] === q.data[i + 3]) continue;
    const x = (i / 4) % width, y = Math.floor(i / 4 / width);
    count++; top = Math.min(top, y); bottom = Math.max(bottom, y); left = Math.min(left, x); right = Math.max(right, x);
    q.data.set([255, 0, 80, 255], i);
  }
  pen.putImageData(q, 0, 0);
  return { count, box: [left, top, right + 1, bottom + 1], heights: [one.height, two.height], marked: canvas.toDataURL('image/png').split(',')[1] };
}

const found = [];
let work = [], pairs = 0;
async function worker() {
  const [old, now] = await Promise.all(sides.map(openTab));
  const judge = await openTab({ base: before, jar: new Map() });
  return async () => {
    for (let job = work.shift(); job; job = work.shift()) {
      const began = Date.now();
      let differ = [], times = [];
      // What differs is looked at twice: "3m ago" may turn into 4 between two pages.
      for (let look = 0; look < 2 && (look === 0 || differ.length); look++) {
        differ = [];
        await Promise.all([old.open(job.page), now.open(job.page)]);
        times.push(Date.now() - began);
        for (const size of sizes) for (const theme of themes) {
          const [a, b] = await Promise.all([old.shoot(theme, size), now.shoot(theme, size)]);
          times.push(Date.now() - began);
          if (a === b) continue;
          const result = await judge.run(`(${compare})(${JSON.stringify(a)}, ${JSON.stringify(b)})`);
          if (result.count) differ.push({ ...job, theme, width: size[0], ...result, a, b });
        }
      }
      if (process.env.TIMES) console.error(job.shape, job.page, ...times, Date.now() - began);
      pairs += sizes.length * themes.length;
      found.push(...differ);
    }
  };
}

const shapeOf = async side => (await side.read('/settings')).match(/name="shape" value="(\w+)" checked/)?.[1] ?? 'sharp';
const chosen = await shapeOf(sides[0]);
// Each panel remembers the settings for a while, so both have to hear it.
const choose = shape => Promise.all(sides.map(async side => {
  await side.post('/settings/shape', { shape });
  if (await shapeOf(side) !== shape) throw new Error(`${side.base} did not save the shape.`);
}));
const stopped = new Promise((_, reject) => { for (const signal of ['SIGINT', 'SIGTERM']) process.once(signal, () => reject(new Error('Stopped before the end.'))); });
async function look() {
  const workers = await Promise.all(Array.from({ length: tabs }, worker));
  for (const shape of shapes) {
    await choose(shape);
    work = pages.map(page => ({ page, shape }));
    await Promise.all(workers.map(run => run()));
  }
}
try {
  await Promise.race([look(), stopped]);
} finally {
  work = [];
  await choose(chosen).catch(err => console.error('Not put back: ' + err.message));
  chrome.kill();
  await closed;
  rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
}
if (found.length) mkdirSync(folder, { recursive: true });
found.sort((x, y) => x.page.localeCompare(y.page));
found.forEach(({ page, shape, theme, width, count, box, heights, a, b, marked }, i) => {
  const name = `${String(i + 1).padStart(3, '0')}-${page.replace(/[^a-z0-9]+/gi, '-').slice(1, 40)}-${theme}-${shape}-${width}`;
  for (const [what, data] of Object.entries({ before: a, after: b, change: marked })) writeFileSync(join(folder, `${name}-${what}.png`), Buffer.from(data, 'base64'));
  console.log(`${page}\n    ${theme}, ${shape}, ${width} px: ${count} pixels in x ${box[0]}–${box[2]}, y ${box[1]}–${box[3]}${heights[0] === heights[1] ? '' : `, ${heights[0]} px tall before and ${heights[1]} now`}`);
});
console.log(`${found.length} of ${pairs} pictures differ (${pages.length} pages, ${themes.length} themes, ${shapes.length} shapes, ${sizes.length} sizes).${found.length ? ' See ' + folder : ''}`);
if (found.length) process.exitCode = 1;
