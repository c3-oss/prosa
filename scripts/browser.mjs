// What the scripts that look at a running panel share: signing in with the dev
// login, and Google Chrome or Chromium (CHROME=path) without a window.
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

export async function enter(base) {
  const jar = new Map();
  const get = async (path, options = {}) => {
    const res = await fetch(base + path, { redirect: 'manual', ...options, headers: { cookie: [...jar].map(one => one.join('=')).join('; '), ...options.headers } });
    for (const line of res.headers.getSetCookie()) jar.set(...line.split(';')[0].split(/=(.*)/s, 2));
    return res;
  };
  const read = async path => {
    const res = await get(path);
    if (res.status !== 200) throw new Error(`${base}${path} answers with the status ${res.status}.`);
    return res.text();
  };
  const post = async (path, fields) => {
    const form = path.startsWith('/dev') ? '/login?switch=1' : '/settings';
    const csrf = (await read(form)).match(/name="csrf" value="([^"]*)"/)?.[1];
    if (!csrf) throw new Error(`${base}${form} has no form to send.`);
    return get(path, { method: 'POST', body: new URLSearchParams({ csrf, ...fields }), headers: { origin: base } });
  };
  await post('/dev-login', {});
  await get('/'); // the first page names the organization in the cookie
  return { base, jar, post, read };
}

// Chrome listens on a pipe, so it also quits when the script is killed. Its own
// extensions would start again in every context, and pages that were left would wait
// to be gone back to, each with a process of its own.
const profile = mkdtempSync(join(tmpdir(), 'prosa-chrome-'));
const chrome = spawn(process.env.CHROME ?? 'google-chrome', ['--headless=new', '--remote-debugging-pipe', '--disable-extensions', '--disable-component-extensions-with-background-pages', '--disable-features=BackForwardCache', '--hide-scrollbars', '--no-first-run', '--disable-renderer-backgrounding', '--disable-backgrounding-occluded-windows', '--no-startup-window', `--user-data-dir=${profile}`], { stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe'] });
const closed = new Promise(resolve => { chrome.on('close', resolve); chrome.on('error', resolve); });
process.on('exit', () => {
  chrome.kill('SIGKILL');
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 500); // its processes still write there
  rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
});
const [, , , ask, told] = chrome.stdio;
let id = 0, rest = [];
const answers = new Map(), waiting = new Map(), problems = new Map(), cut = new Set();
function hear(msg) {
  if (msg.id) return answers.get(msg.id)(msg);
  waiting.get(msg.sessionId + msg.method)?.();
  const { exceptionDetails: thrown, type, args, errorText } = msg.params;
  if (errorText === 'net::ERR_NETWORK_CHANGED') cut.add(msg.sessionId);
  if (msg.method === 'Runtime.exceptionThrown') problems.get(msg.sessionId).push(thrown.exception?.description ?? thrown.text);
  if (msg.method === 'Runtime.consoleAPICalled' && type === 'error') problems.get(msg.sessionId).push(args.map(one => one.value ?? one.description).join(' '));
}
told.on('data', data => { // each message ends with a zero
  for (let end = data.indexOf(0); end >= 0; end = data.indexOf(0)) {
    const msg = JSON.parse(Buffer.concat([...rest, data.subarray(0, end)]));
    rest = [];
    data = data.subarray(end + 1);
    hear(msg);
  }
  rest.push(data);
});
ask.on('error', () => {}); // closed says it
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  answers.set(++id, msg => { answers.delete(msg.id); msg.error ? reject(new Error(method + ': ' + msg.error.message)) : resolve(msg.result); });
  ask.write(JSON.stringify({ id, method, params, sessionId }) + '\0');
});

// say speaks the protocol of Chrome, run evaluates in the page, and problems are
// the errors of its scripts.
// Each tab has a context of its own. A tab behind another draws nothing, and a page holds
// a connection to the panel, of which Chrome allows six in one context.
export async function newTab({ base, jar }) {
  const { browserContextId } = await send('Target.createBrowserContext');
  const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId });
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  const say = (method, params) => send(method, params, sessionId);
  problems.set(sessionId, []);
  await say('Page.enable');
  await say('Network.enable');
  await say('Emulation.setFocusEmulationEnabled', { enabled: true });
  for (const [name, value] of jar) await say('Network.setCookie', { name, value, url: base });
  const loaded = () => new Promise((resolve, reject) => {
    const late = setTimeout(() => reject(new Error('No page opened within 30 seconds.')), 30_000);
    waiting.set(sessionId + 'Page.loadEventFired', () => { clearTimeout(late); resolve(); });
  });
  const run = async expression => {
    const { result, exceptionDetails } = await say('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
    return result.value;
  };
  return {
    say, run, loaded, close: () => send('Target.disposeBrowserContext', { browserContextId }), problems: problems.get(sessionId),
    // Fails when another page came, or one with another status.
    async open(page, status = 200) {
      // Chrome drops what it loads when a network comes or goes, such as one of Docker.
      for (let again = 0; again < 4 && (again === 0 || cut.has(sessionId)); again++) {
        cut.delete(sessionId);
        problems.get(sessionId).length = 0;
        for (const url of ['about:blank', base + page]) { // an open page may load itself again
          const done = loaded();
          await say('Page.navigate', { url });
          await done;
        }
      }
      const seen = await run(`performance.getEntriesByType('navigation')[0]?.responseStatus + ' ' + location.pathname + location.search`);
      if (seen !== `${status} ${page}`) throw new Error(`${page} should answer with ${status}, and here is ${seen}.`);
    },
  };
}

// Race the work against stopped, and quit at the end of either.
export const stopped = new Promise((_, reject) => {
  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.once(signal, () => reject(new Error('Stopped before the end.')));
  closed.then(() => reject(new Error('Chrome did not start, or closed before the end.')));
});
stopped.catch(() => {});

export async function quit() {
  chrome.kill();
  await closed;
  rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
}
