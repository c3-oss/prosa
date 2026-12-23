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
  const post = async (path, fields) => {
    const csrf = (await (await get(path.startsWith('/dev') ? '/login' : '/settings')).text()).match(/name="csrf" value="([^"]*)"/)[1];
    return get(path, { method: 'POST', body: new URLSearchParams({ csrf, ...fields }), headers: { origin: base } });
  };
  await post('/dev-login', {});
  return { base, jar, post, read: async path => (await get(path)).text() };
}

const profile = mkdtempSync(join(tmpdir(), 'prosa-chrome-'));
const chrome = spawn(process.env.CHROME ?? 'google-chrome', ['--headless=new', '--remote-debugging-port=0', '--hide-scrollbars', '--no-first-run', '--disable-renderer-backgrounding', '--disable-backgrounding-occluded-windows', `--user-data-dir=${profile}`, 'about:blank'], { stdio: ['ignore', 'ignore', 'pipe'] });
const closed = new Promise(resolve => chrome.on('close', resolve));
process.on('exit', () => chrome.kill());
const address = await new Promise((resolve, reject) => {
  let out = '';
  chrome.stderr.on('data', data => { out += data; const m = out.match(/ws:\/\/\S+/); if (m) resolve(m[0]); });
  chrome.on('error', reject);
  chrome.on('exit', () => reject(new Error('Chrome did not start:\n' + out)));
});
const socket = new WebSocket(address);
await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
let id = 0;
const answers = new Map(), waiting = new Map(), problems = new Map();
socket.onmessage = ({ data }) => {
  const msg = JSON.parse(data);
  if (msg.id) return answers.get(msg.id)(msg);
  waiting.get(msg.sessionId + msg.method)?.();
  const { exceptionDetails: thrown, type, args } = msg.params;
  if (msg.method === 'Runtime.exceptionThrown') problems.get(msg.sessionId).push(thrown.exception?.description ?? thrown.text);
  if (msg.method === 'Runtime.consoleAPICalled' && type === 'error') problems.get(msg.sessionId).push(args.map(one => one.value ?? one.description).join(' '));
};
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  answers.set(++id, msg => { answers.delete(msg.id); msg.error ? reject(new Error(method + ': ' + msg.error.message)) : resolve(msg.result); });
  socket.send(JSON.stringify({ id, method, params, sessionId }));
});

// say speaks the protocol of Chrome, run evaluates in the page, and problems are
// the errors of its scripts.
export async function newTab({ base, jar }) {
  // A window for each tab, because one behind another draws nothing.
  const { browserContextId } = await send('Target.createBrowserContext');
  const { targetId } = await send('Target.createTarget', { url: 'about:blank', browserContextId });
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  const say = (method, params) => send(method, params, sessionId);
  problems.set(sessionId, []);
  await say('Page.enable');
  await say('Emulation.setFocusEmulationEnabled', { enabled: true });
  for (const [name, value] of jar) await say('Network.setCookie', { name, value, url: base });
  const loaded = () => new Promise((resolve, reject) => {
    const late = setTimeout(() => reject(new Error('No page opened within 30 seconds.')), 30_000);
    waiting.set(sessionId + 'Page.loadEventFired', () => { clearTimeout(late); resolve(); });
  });
  return {
    say, loaded, problems: problems.get(sessionId),
    async run(expression) {
      const { result, exceptionDetails } = await say('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
      return result.value;
    },
    async open(page) {
      for (const url of ['about:blank', base + page]) { // an open page may load itself again
        const done = loaded();
        await say('Page.navigate', { url });
        await done;
      }
    },
  };
}

export async function quit() {
  chrome.kill();
  await closed;
  rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
}
