// Compares every page of two running panels by pixels: the one of a branch and
// the one it started from. Both need the dev login and the same server. It uses
// the shape of the dev login meanwhile, and puts it back. It needs Google Chrome
// or Chromium (CHROME=path):
//
//   node scripts/pixels.mjs http://localhost:7070 http://localhost:7071 [folder] [page filter]
//
// Pages that differ are written to the folder: before, after, and what changed.
import { mkdirSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { enter, newTab, quit, stopped } from './browser.mjs';

const [before, after, folder = join(tmpdir(), 'prosa-pixels'), filter = ''] = process.argv.slice(2);
if (!after) throw new Error('usage: node scripts/pixels.mjs <panel before> <panel after> [folder] [page filter]');
const sizes = [[1440, 900], [390, 844]], themes = ['atlas', 'gruvbox'], shapes = ['sharp', 'round'], workers = 3;
// The link to the gallery is new on purpose. Nothing moves while it is drawn.
const still = '*, ::before, ::after { animation: none !important; transition: none !important; caret-color: transparent !important; } a[href="/design"] { display: none !important; }';

// --- the panels ----------------------------------------------------------------------
const sides = await Promise.all([before, after].map(enter));
const link = async (path, pattern) => {
  const found = (await sides[0].read(path)).match(pattern)?.[1];
  if (!found) throw new Error(`${path} has no link to the page behind it.`);
  return found.replaceAll('&amp;', '&');
};
const pages = [
  '/?view=log&last=30d', '/?view=log&last=30d&agent=codex', '/?view=day', '/?view=week', '/?view=month', '/?view=year', '/?view=log&last=30d&agent=nobody',
  '/sessions?last=30d', '/sessions?last=30d&q=payment', '/sessions?last=30d&q=nothing-has-this', '/projects?last=30d', '/projects?last=30d&sort=name', '/projects?last=30d&sort=last',
  ...['', '/time', '/spend', '/models', '/tools', '/delegation', '/issues'].map(page => `/insights${page}?last=30d`),
  '/profiles?last=30d', '/devices?last=30d', '/settings', '/nowhere',
  await link('/projects?last=30d', /class="tile [^>]*href="([^"]+)"/), await link('/projects?last=30d', /class="map-region" href="([^"]+)"/),
  await link('/profiles?last=30d', /href="(\/profiles\?agent[^"]+)"/), await link('/sessions?last=30d', /class="[^"]*feed-row[^"]*"[^>]*href="([^"]+)"/),
].filter(page => page.includes(filter));
if (!pages.length) throw new Error('no page has ' + filter);

async function openTab(side) {
  const { say, run, open } = await newTab(side);
  return {
    run,
    async open(page) {
      await open(page, page === '/nowhere' ? 404 : 200);
      // Home asks for the year once it is in view.
      await run(`(async () => {
        document.head.append(Object.assign(document.createElement('style'), { textContent: ${JSON.stringify(still)} }));
        await document.fonts.ready;
        for (let i = 0; i < 100 && document.querySelector('.is-loading, .htmx-request'); i++) await new Promise(r => setTimeout(r, 50));
      })()`);
    },
    async shoot(theme, [width, height]) {
      const resize = tall => say('Emulation.setDeviceMetricsOverride', { width, height: tall, deviceScaleFactor: 1, mobile: width < 768 });
      await resize(height);
      const tall = await run(`(async () => {
        document.documentElement.dataset.theme = '${theme}';
        for (let i = 0; i < 2; i++) await new Promise(requestAnimationFrame);
        return Math.min(6000, document.documentElement.scrollHeight);
      })()`);
      // What lies outside the window is drawn too, but the bar of a phone may land anywhere.
      await resize(tall);
      // An open session may have scrolled the bar of the panel away.
      await run('new Promise(done => requestAnimationFrame(() => { scrollTo(0, 0); requestAnimationFrame(() => { scrollTo(0, 0); requestAnimationFrame(done); }); }))');
      return (await say('Page.captureScreenshot', { optimizeForSpeed: true })).data;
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
let judge; // one tab compares the pictures of all
async function worker() {
  const [old, now] = await Promise.all(sides.map(openTab));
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
          const result = await (await judge).run(`(${compare})(${JSON.stringify(a)}, ${JSON.stringify(b)})`);
          if (result.count) differ.push({ ...job, theme, width: size[0], ...result, a, b });
        }
      }
      if (process.env.TIMES) console.error(job.shape, job.page, ...times, Date.now() - began);
      pairs += sizes.length * themes.length;
      found.push(...differ);
    }
  };
}

const shapeOf = async side => {
  const shape = (await side.read('/settings')).match(/name="shape" value="(\w+)" checked/)?.[1];
  if (!shapes.includes(shape)) throw new Error(`The settings of ${side.base} do not say which shape is chosen.`);
  return shape;
};
const [chosen, other] = await Promise.all(sides.map(shapeOf)); // before anything changes
if (other !== chosen) throw new Error(`One panel says ${chosen} and the other ${other}. Each remembers the settings for a while: try again in some minutes.`);
// Each panel remembers the settings for a while, so both have to hear it.
const choose = shape => Promise.all(sides.map(async side => {
  await side.post('/settings/shape', { shape });
  if (await shapeOf(side) !== shape) throw new Error(`${side.base} did not save the shape.`);
}));
async function look() {
  judge = newTab({ base: before, jar: new Map() });
  const runs = await Promise.all(Array.from({ length: workers }, worker));
  for (const shape of shapes) {
    await choose(shape);
    work = pages.map(page => ({ page, shape }));
    await Promise.all(runs.map(run => run()));
  }
}
try {
  await Promise.race([look(), stopped]);
} finally {
  work = [];
  await choose(chosen).catch(err => { console.error('Not put back: ' + err.message); process.exitCode = 1; });
  await quit();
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
