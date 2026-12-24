// Presses the parts that the panel draws in place of the browser, with the mouse
// and with keys, and opens every page of the gallery. It needs a running panel with
// the dev login and some sessions, and Google Chrome or Chromium (CHROME=path):
//
//   node scripts/parts.mjs http://localhost:7070
import { enter, newTab, quit, stopped } from './browser.mjs';

const base = process.argv[2];
if (!base) throw new Error('usage: node scripts/parts.mjs <address of the panel>');
const wrong = [];
let checked = 0;

async function person(side, name, [width, height]) {
  const tab = await newTab(side);
  const { say, run } = tab;
  await say('Runtime.enable');
  await say('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: width < 768 });
  const fail = what => wrong.push(`${name}, ${width} px: ${what}`);
  const settle = () => new Promise(resolve => setTimeout(resolve, 250)); // the page may be gone by then
  const codes = { Enter: 13, Escape: 27, Tab: 9, PageUp: 33, PageDown: 34, ArrowUp: 38, ArrowDown: 40, ArrowLeft: 37, ArrowRight: 39 };
  return {
    ...tab, fail, settle,
    async click(selector) {
      const at = await run(`(() => {
        const el = document.querySelector(${JSON.stringify(selector)});
        if (!el) throw new Error('There is no ' + ${JSON.stringify(selector)});
        if (!el.closest(':popover-open, dialog')) el.scrollIntoView({ block: 'center', behavior: 'instant' });
        const { x, y, width, height } = el.getBoundingClientRect();
        return { x: x + width / 2, y: y + height / 2 };
      })()`);
      for (const type of ['mousePressed', 'mouseReleased']) await say('Input.dispatchMouseEvent', { type, ...at, button: 'left', clickCount: 1 });
      await settle();
    },
    async press(key) {
      const text = key === 'Enter' ? '\r' : key.length === 1 ? key : undefined;
      for (const type of ['keyDown', 'keyUp']) await say('Input.dispatchKeyEvent', { type, key, code: key, windowsVirtualKeyCode: codes[key], text: type === 'keyDown' ? text : undefined });
      await settle();
    },
    async write(text) {
      await say('Input.insertText', { text });
      await settle();
    },
    async is(what, expression) {
      checked++;
      if (!await run(expression)) fail(what);
    },
  };
}

const days = '/?view=log&last=30d';
const month = `document.querySelector('.day-pop h2')?.textContent`;
const flows = {
  async 'the calendar'(p) {
    await p.open(days);
    await p.click('.day-pick > .btn');
    await p.is('the calendar opens on a day', `document.activeElement.matches('.day-one')`);
    const now = await p.run(month);
    await p.click('.day-pop [data-months="-1"]');
    await p.is('the arrow goes to the month before', `${month} && ${month} !== ${JSON.stringify(now)}`);
    await p.click('.day-pop [data-months="1"]');
    await p.is('the other arrow comes back', `${month} === ${JSON.stringify(now)}`);
    await p.is('the focus stays in the calendar at the last month', `document.activeElement.matches('.day-one')`);
    await p.press('PageUp');
    await p.is('Page Up goes to the month before', `${month} && ${month} !== ${JSON.stringify(now)}`);
    await p.press('Escape');
    await p.is('Escape closes it and goes back to the button', `!document.querySelector('.day-pop') && document.activeElement.matches('.day-pick > .btn')`);
    await p.click('.day-pick > .btn');
    for (const [day, why] of [['2999-01-01', 'a day to come'], ['0020-01-15', 'a year long ago'], ['x', 'no day']]) {
      await p.run(`document.querySelector('.day-pop input').select() ?? document.querySelector('.day-pop input').focus()`);
      await p.write(day);
      await p.press('Enter');
      await p.is(`${why} says what is wrong`, `document.querySelector('.day-pop .problem')?.textContent && document.querySelector('.day-pop input').ariaInvalid === 'true'`);
    }
    await Promise.all([p.loaded(), p.click('.day-pop .day-one:not(:disabled)')]);
    await p.is('a day opens', `/day=\\d{4}-\\d\\d-01/.test(location.search)`);
  },
  async 'a day to come in the address'(p) {
    await p.open(days.replace('last=30d', 'day=2099-01-15'));
    if (!await p.run(`!!document.querySelector('.day-pick')`)) return;
    await p.click('.day-pick > .btn');
    await p.is('the calendar starts on a day that can be chosen', `document.activeElement.matches('.day-one:not(:disabled)')`);
  },
  async 'the question'(p) {
    await p.open('/design/question');
    await p.run(`window.sent = 0; document.addEventListener('submit', () => { sent++; })`);
    const button = '.gal-box form[data-confirm] button';
    await p.click(button);
    await p.is('the question opens on Cancel', `document.activeElement === document.querySelector('dialog.ask .btn:not(.btn-danger)')`);
    await p.press('Escape');
    await p.is('Escape sends nothing and goes back to the button', `sent === 0 && !document.querySelector('dialog') && document.activeElement.matches('${button}')`);
    await p.click(button);
    await p.click('dialog.ask .btn-danger');
    await p.is('yes sends it once', `sent === 1 && !document.querySelector('dialog')`);
  },
  async 'a wrong field'(p) {
    await p.open('/design/field');
    const field = '.gal-box input[name$="friendly_name"][required]';
    await p.click(field);
    await p.press('Enter');
    await p.is('what is wrong stands below the field', `document.querySelector('${field}').closest('.field').querySelector('.problem')`);
    await p.is('and is said, because the focus was there already', `document.querySelector('[role=alert].sr-only')?.textContent`);
    await p.write('studio');
    await p.is('it goes once the value is right', `!document.querySelector('${field}').dataset.problemId`);
  },
  async 'a number'(p) {
    await p.open('/design/number');
    const value = `document.querySelector('.gal-box .number input').value`;
    await p.click('.gal-box .number [data-step="1"]');
    await p.is('one more', `${value} === '4'`);
    for (let i = 0; i < 5; i++) await p.click('.gal-box .number [data-step="-1"]');
    await p.is('no less than the least', `${value} === '0'`);
  },
  async 'the dropdown'(p) {
    await p.open('/design/dropdown');
    const value = `document.querySelector('.gal-box .pick select').value`, first = await p.run(value);
    await p.click('.gal-box .pick-open');
    await p.is('the list opens', `document.querySelector('.pick-pop:popover-open')`);
    await p.press('ArrowDown');
    await p.press('Enter');
    await p.is('Enter takes the next one', `!document.querySelector('.pick-pop') && ${value} !== ${JSON.stringify(first)}`);
    // Safari gives a pressed button no focus.
    await p.run(`document.activeElement.blur(); document.querySelector('.gal-box .pick-open').addEventListener('mousedown', ev => ev.preventDefault())`);
    const second = await p.run(value);
    await p.click('.gal-box .pick-open');
    await p.press('ArrowDown');
    await p.press('Enter');
    await p.is('the keys reach the list after a press without focus', `!document.querySelector('.pick-pop') && ${value} !== ${JSON.stringify(second)}`);
  },
  async 'a long dropdown on a tablet with a keyboard'(p) {
    await p.open('/design/dropdown');
    await p.run(`window.matchMedia = () => ({ matches: false }); // no hover
      const long = [...document.querySelectorAll('.gal-box .pick select')].find(one => one.options.length > 10);
      long.options[3].label = 'a-name-that-goes-on-'.repeat(12);
      long.closest('.pick').id = 'long'`);
    await p.click('#long .pick-open');
    await p.is('a tap leaves the focus on the button', `document.activeElement.matches('#long .pick-open')`);
    await p.is('a long name wraps', `(() => { const pop = document.querySelector('.pick-pop'), list = pop.querySelector('.menu-list'), at = pop.getBoundingClientRect(); return at.left >= 0 && at.right <= innerWidth && list.scrollWidth <= list.clientWidth; })()`);
    for (const letter of 'st') await p.press(letter);
    await p.is('letters go to the find box', `document.activeElement.matches('.pick-find') && document.activeElement.value === 'st'`);
    await p.press('Enter');
    await p.is('and lead to an option', `!document.querySelector('.pick-pop') && /st/.test(document.querySelector('#long select').value)`);
  },
};

const sizes = [[1440, 900], [390, 844], [740, 340]];
const side = await enter(base);
const parts = [...new Set((await side.read('/design')).match(/\/design\/[a-z-]+(?=")/g))];
try {
  let work = [
    ...sizes.flatMap(size => Object.entries(flows).map(([name, flow]) => ({ size, name, flow }))),
    ...parts.map(part => ({ size: [320, 700], name: part, flow: async p => {
      await p.open(part);
      await p.is('nothing moves sideways', 'document.documentElement.scrollWidth <= innerWidth');
    } })),
  ];
  await Promise.race([stopped, Promise.all(Array.from({ length: 6 }, async () => {
    for (let job = work.shift(); job; job = work.shift()) {
      const p = await person(side, job.name, job.size);
      await job.flow(p).catch(err => p.fail(err.message));
      p.problems.forEach(p.fail);
      await p.close();
    }
  }))]);
} finally {
  await quit();
}
wrong.forEach(one => console.log(one));
console.log(`${wrong.length} of ${checked} checks failed, in ${parts.length} pages of the gallery and ${Object.keys(flows).length} flows at ${sizes.length} sizes.`);
if (wrong.length) process.exitCode = 1;
