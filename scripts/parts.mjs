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
      await run('document.activeViewTransition?.finished.then(() => 0)'); // takes every press until it ends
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
    async edit(command, letter) { // Ctrl and a letter
      for (const type of ['keyDown', 'keyUp']) await say('Input.dispatchKeyEvent', { type, key: letter, code: 'Key' + letter.toUpperCase(), windowsVirtualKeyCode: letter.toUpperCase().charCodeAt(), modifiers: 2, commands: type === 'keyDown' ? [command] : [] });
      await settle();
    },
    async type(selector, text) { // over what is there
      await run(`(() => { const field = document.querySelector(${JSON.stringify(selector)}); field.focus(); field.select(); })()`);
      await this.write(text);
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
let clipboard = Promise.resolve();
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
    await p.type('.day-pop input', '12232999');
    await p.press('Enter');
    await p.is('eight digits are read, also of a day to come', `document.querySelector('.day-pop .problem')?.textContent.includes('still to come')`);
    for (const [day, why] of [['2999-01-01', 'a day to come'], ['0020-01-15', 'a year long ago'], ['x', 'no day']]) {
      await p.type('.day-pop input', day);
      await p.press('Enter');
      await p.is(`${why} says what is wrong`, `document.querySelector('.day-pop .problem')?.textContent && document.querySelector('.day-pop input').ariaInvalid === 'true'`);
    }
    await Promise.all([p.loaded(), p.click('.day-pop .day-one:not(:disabled)')]);
    await p.is('a day opens', `/day=\\d{4}-\\d\\d-01/.test(location.search)`);
  },
  async 'a day in digits alone'(p) {
    for (const [lang, text] of [['en-US', '12232025'], ['en-US', '122325'], ['pt-BR', '23122025'], ['es-ES', '23122025'], ['pt-BR', '20251223'], ['en-US', '12/23/2025']]) {
      await p.open('/design/day-pick?lang=' + lang);
      await p.click('.gal-box .day-pick > .btn');
      await p.type('.day-pop input', text);
      await p.press('Enter');
      await p.is(`${text} is a day in ${lang}`, `document.querySelector('.gal-box [data-day]').value === '2025-12-23'`);
    }
  },
  async 'a day in a browser without popovers'(p) {
    await p.say('Page.addScriptToEvaluateOnNewDocument', { source: 'delete HTMLElement.prototype.showPopover' });
    await p.open(days);
    await p.click('.day-pick > .btn');
    await p.is('a field is there, with the focus', `document.activeElement.matches('.day-pick input[type=date]')`);
    await p.press('Enter');
    await p.is('an empty one says so', `document.querySelector('.day-pick .problem')?.textContent`);
    await p.run(`document.querySelector('.day-pick [data-day]').value = '2026-01-15'`);
    await Promise.all([p.loaded(), p.click('.day-pick > .btn')]);
    await p.is('the button opens the day', `new URLSearchParams(location.search).get('day') === '2026-01-15'`);
  },
  async 'the bars of the panel around the gallery'(p, [width]) {
    await p.open('/design');
    if (width > 760) {
      await p.click('.top-search input');
      await p.write('payment');
      await Promise.all([p.loaded(), p.press('Enter')]);
      await p.is('the search of the panel works', `location.pathname === '/sessions' && location.search.includes('payment')`);
    }
    // Of a person of its own, because the panel ends the session.
    const other = await person(await enter(base), 'log out in the gallery', [390, 844]);
    await other.open('/design');
    await other.click('nav summary.tab');
    await Promise.all([other.loaded(), other.click('form[action="/logout"] button')]);
    await other.is('Log out works', `location.pathname === '/login'`);
    await other.close();
  },
  async 'the account menu'(p, [width]) {
    await p.open('/settings');
    const menu = width > 760 ? '.me' : '.nav-more';
    await p.click(menu + ' > summary');
    await p.is('it says who is logged in and leads to Settings', `['.me-who', 'a[href="/settings"]', 'form[action="/logout"]'].every(one => document.querySelector('${menu} ' + one).checkVisibility())`);
    await p.press('Escape');
    await p.is('Escape closes it and goes back to the button', `!document.querySelector('${menu}').open && document.activeElement.matches('${menu} > summary')`);
  },
  async 'the list of Settings'(p, [width]) {
    await p.open('/settings');
    const list = `document.querySelector('.settings-list').checkVisibility()`, page = `document.querySelector('.settings-page').checkVisibility()`;
    await p.is(width > 760 ? 'the list has its first page beside it' : 'the list stands alone on a phone', `${list} && ${page} === ${width > 760}`);
    await Promise.all([p.loaded(), p.click('.settings-list a[href="/settings/account"]')]);
    await p.is('an entry opens', `${page} && ${list} === ${width > 760}`);
    if (width > 760) return;
    await Promise.all([p.loaded(), p.click('.settings-back')]);
    await p.is('and leads back to the list', `${list} && !${page}`);
  },
  async 'a form of another organization'(p) {
    await p.open('/settings/app-tokens');
    await p.run(`document.querySelectorAll('[name="csrf"]').forEach(one => one.value = 'of-another-one')`);
    await Promise.all([p.loaded(), p.click('main a[data-dialog]')]);
    await p.is('it opens as a page, which names the organization', `!document.querySelector('.form-dialog') && location.pathname !== '/settings/app-tokens' && document.querySelector('main .form')`);
  },
  async 'a form in a dialog'(p) {
    const open = 'main a[data-dialog]', box = `document.querySelector('.form-dialog')`;
    await p.open('/settings/app-tokens');
    await p.click(open);
    await p.is('it opens on its field', `${box}.open && document.activeElement.matches('.form-dialog input[name="name"]')`);
    await p.write('  ');
    await p.press('Enter');
    await p.is('the server says what is wrong, and what was typed stays', `document.activeElement.ariaInvalid === 'true' && document.activeElement.value === '  ' && ${box}.querySelector('.problem').textContent`);
    await p.write('x');
    await p.is('the problem goes while somebody writes', `!${box}.querySelector('.problem')`);
    await p.run(`window.real = fetch; window.fetch = () => Promise.reject(new Error('away'))`);
    await p.press('Enter');
    await p.is('without a connection the form is still there and says so', `${box}.querySelector('.notice[role=alert]') && ${box}.querySelector('input[name="name"]').value.includes('x')`);
    await p.press('Escape');
    await p.is('Escape closes it and goes back to the button', `!${box} && document.activeElement.matches('${open}')`);
    // Answers of a made-up server: a list, then a text to copy that leads elsewhere.
    await p.run(`window.answers = ['<section class="form"><h1>One</h1><form method="post" action="/x"><select class="input" name="a" aria-label="A"><option>1</option><option>2</option></select><button class="btn">Go</button></form></section>', '<section class="form" data-after="/settings/account"><h1>Two</h1></section>'];
      window.fetch = async () => new Response('<div id="main">' + answers.shift() + '</div>')`);
    await p.click(open);
    await p.click('.form-dialog .pick-open');
    await p.press('ArrowDown');
    await p.press('Enter');
    await p.is('a dropdown works above it', `${box}.querySelector('select').value === '2'`);
    await p.click('.form-dialog .btn:not(.pick-open)');
    await p.is('the next answer takes its place, with the focus on its title', `${box}.querySelector('h1').textContent === 'Two' && document.activeElement.matches('h1')`);
    await Promise.all([p.loaded(), p.press('Escape')]);
    await p.is('and closing it goes on', `location.pathname === '/settings/account'`);
  },
  async 'the search of the bar'(p, [width]) {
    if (width <= 760) return; // a phone has the search of Sessions
    await p.open('/devices?lang=en-US');
    const field = `document.querySelector('.top-search')`, button = '.top-find';
    const seen = `(() => { const { left, top, width } = ${field}.getBoundingClientRect(); return ${field}.contains(document.elementFromPoint(left + width / 2, top + 10)); })()`;
    await p.is('it is a field where there is room', seen);
    await p.run(`document.querySelector('.nav').style.width = 'calc(100% - 320px)'`);
    await p.is('and a button where there is none', `!${seen} && document.querySelector('${button}').contains(document.elementFromPoint(...(({ x, y, width, height }) => [x + width / 2, y + height / 2])(document.querySelector('${button}').getBoundingClientRect())))`);
    await p.click(button);
    await p.is('the button opens the field', `${seen} && document.activeElement.id === 'site-search'`);
    await p.press('Escape');
    await p.is('Escape folds it', `!${seen}`);
    await p.press('/');
    await p.is('its key opens it', `${seen} && document.activeElement.id === 'site-search' && document.activeElement.value === ''`);
    await p.is('the page stays as wide as the window', `document.documentElement.scrollWidth <= innerWidth`);
  },
  async 'the chooser'(p) {
    await p.open('/design/chooser?lang=en-US');
    await p.run(`window.sent = []; document.addEventListener('submit', ev => sent.push(new FormData(ev.target).get(ev.target.querySelector('select').name)), true)`);
    const button = '.gal-box .chooser .pick-open';
    await p.run(`document.querySelector('${button}').focus()`);
    await p.press('Enter');
    await p.is('it opens on its search, with a face for each', `document.activeElement.matches('.pick-find') && [...document.querySelectorAll('.pick-pop [role=option]')].every(one => one.querySelector('.avatar'))`);
    await p.write('CODEX');
    await p.is('the search reads the notes too', `[...document.querySelectorAll('.pick-pop [role=option]:not([hidden])')].length === 1`);
    await p.press('Enter');
    await p.is('Enter sends it once and shows its face', `sent.join() === 'night-shift' && document.querySelector('.gal-box .chooser .pick-face .avatar-runs') && document.activeElement.matches('${button}')`);
    await p.click(button);
    await p.press('Escape');
    await p.is('Escape sends nothing', `sent.length === 1 && !document.querySelector('.pick-pop') && document.activeElement.matches('${button}')`);
  },
  async 'the menu of a row'(p) {
    await p.open('/design/row-menu');
    await p.click('.gal-box .row-menu > summary');
    await p.is('it opens over what is below', `document.querySelector('.gal-box .row-menu').open`);
    await p.press('Escape');
    await p.is('Escape closes it and goes back to the button', `!document.querySelector('.gal-box .row-menu').open && document.activeElement.matches('.row-menu > summary')`);
  },
  async 'finding a part'(p) {
    await p.open('/design');
    const shown = `[...document.querySelectorAll('.gal-tile')].filter(one => one.checkVisibility()).map(one => one.querySelector('h3 a').textContent).join()`;
    await p.type('[data-find-in="#gal-parts"]', 'storefront');
    await p.is('what a picture holds is no part', `${shown} === '' && document.querySelector('.find-empty').checkVisibility() && ![...document.querySelectorAll('.gal-group')].some(one => one.checkVisibility())`);
    await p.type('[data-find-in="#gal-parts"]', 'side list');
    await p.is('a part keeps its whole picture', `${shown} === 'Side list' && !document.querySelector('.gal-sample [data-find][hidden]')`);
    await Promise.all([p.loaded(), p.press('Enter')]);
    await p.is('Enter opens it', `location.pathname === '/design/side-list'`);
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
    await p.run(`Object.assign(document.querySelector('.gal-box .number input'), { max: 5, step: 2, value: 4 })`);
    await p.click('.gal-box .number [data-step="1"]');
    await p.is('a step that does not fit is not taken', `${value} === '4'`);
    await p.type('.gal-box .number input', '5');
    await p.run(`document.querySelector('.gal-box .number input').reportValidity()`);
    await p.is('the message names the nearest', `document.querySelector('.gal-box .problem')?.textContent.includes('4')`);
  },
  async 'copying'(p) {
    // All tabs share one clipboard.
    const free = clipboard;
    let done;
    clipboard = new Promise(resolve => { done = resolve; });
    await free;
    try {
      const copy = '.gal-box .copy', button = `document.querySelector('${copy} [data-copy]')`, said = `document.querySelector('[role=alert].sr-only')?.textContent`;
      await p.open('/design/copy?lang=en-US');
      const text = await p.run(`document.querySelector('${copy} code').textContent`);
      const holds = async what => {
        await p.run(`document.body.append(Object.assign(document.createElement('textarea'), { id: 'paste' })); document.querySelector('#paste').focus()`);
        await p.edit('paste', 'v');
        await p.is(what, `document.querySelector('#paste').value === ${JSON.stringify(text)}`);
        await p.run(`document.querySelector('#paste').remove()`);
      };
      await p.run(`${button}.focus()`);
      await p.press('Enter');
      await p.is('it says “Copied”, also aloud', `${button}.textContent === 'Copied' && ${said} === 'Copied' && document.activeElement === ${button}`);
      await holds('the text is in the clipboard');
      await p.run(`getSelection().selectAllChildren(document.querySelector('h1'))`);
      await p.edit('copy', 'c'); // something else is there from now on
      await p.say('Page.addScriptToEvaluateOnNewDocument', { source: 'delete Navigator.prototype.clipboard' });
      await p.open('/design/copy?lang=en-US');
      await p.click(copy + ' [data-copy]');
      await p.is('without a clipboard the text is selected', `getSelection().toString() === ${JSON.stringify(text)}`);
      await p.is('and nothing says that it was copied', `${button}.textContent === 'Copy' && ${said}.includes('did not')`);
      await p.is('but how to do it', `document.querySelector('${copy} .note').textContent.includes(matchMedia('(pointer: coarse)').matches ? 'Hold' : 'press')`);
      await p.run(`getSelection().removeAllRanges(); ${button}.focus()`);
      await p.press('Enter');
      await p.is('the key does the same, and leaves one message', `getSelection().toString() === ${JSON.stringify(text)} && document.activeElement === ${button} && ${button}.parentElement.querySelectorAll('.note').length === 1`);
      await p.edit('copy', 'c');
      await holds('Ctrl+C copies it');
    } finally {
      done();
    }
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
  async 'a dropdown that needs a choice'(p) {
    await p.open('/design/dropdown');
    await p.click('.gal-box form button[type=submit]');
    await p.is('sending the form opens the list', `document.querySelector('.pick-pop:popover-open')`);
    await p.press('Escape');
    await p.run(`const alone = document.querySelector('.gal-box .pick select'); alone.required = true; alone.value = ''; alone.reportValidity()`);
    await p.is('a field without a form opens it too', `document.querySelector('.pick-pop:popover-open')`);
  },
  async 'a long dropdown on a tablet with a keyboard'(p) {
    await p.open('/design/dropdown');
    await p.run(`window.matchMedia = () => ({ matches: false }); // no hover
      const long = [...document.querySelectorAll('.gal-box .pick select')].find(one => one.options.length > 10);
      long.options[3].label = 'a-name-that-goes-on-'.repeat(12);
      long.closest('.pick').id = 'long';
      window.changes = 0; long.addEventListener('change', () => changes++)`);
    await p.click('#long .pick-open');
    await p.is('a tap leaves the focus on the button', `document.activeElement.matches('#long .pick-open')`);
    await p.is('a long name wraps', `(() => { const pop = document.querySelector('.pick-pop'), list = pop.querySelector('.menu-list'), at = pop.getBoundingClientRect(); return at.left >= 0 && at.right <= innerWidth && list.scrollWidth <= list.clientWidth; })()`);
    for (const letter of 'tablet-7') await p.press(letter);
    await p.is('letters go to the find box', `document.activeElement.matches('.pick-find') && document.activeElement.value === 'tablet-7'`);
    await p.press('Enter');
    await p.is('and Enter takes what they lead to, once', `!document.querySelector('.pick-pop') && document.querySelector('#long select').value === 'kitchen-tablet-7' && changes === 1`);
  },
};

const sizes = [[1440, 900], [390, 844], [740, 340]];
const side = await enter(base);
const parts = [...new Set((await side.read('/design')).match(/\/design\/[a-z-]+(?=")/g))];
if (!parts.length) throw new Error('The gallery lists no parts.');
try {
  let work = [
    ...sizes.flatMap(size => Object.entries(flows).map(([name, flow]) => ({ size, name, flow }))),
    ...parts.map(part => ({ size: [320, 700], name: part, flow: async p => {
      await p.open(part);
      await p.is('its examples are there', `document.querySelector('h1').textContent && document.querySelectorAll('.gal-example .gal-box > *').length`);
      await p.is('nothing moves sideways', 'document.documentElement.scrollWidth <= innerWidth');
    } })),
  ];
  await Promise.race([stopped, Promise.all(Array.from({ length: 6 }, async () => {
    for (let job = work.shift(); job; job = work.shift()) {
      const p = await person(side, job.name, job.size);
      await job.flow(p, job.size).catch(err => p.fail(err.message));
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
