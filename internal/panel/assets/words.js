// The words of the scripts, in the language of the page. t('…') and
// tn(count, '…') take the English text, as the templates do.
(function () {
  'use strict';

  const root = document.documentElement;
  const words = JSON.parse(document.getElementById('words').textContent);
  const plural = new Intl.PluralRules(root.lang);
  const numbers = new Intl.NumberFormat(root.lang);

  const inLanguage = message => words[message] ?? message.split(' // ')[0];
  const fill = (text, values) => text.replace(/\{(\w+)\}/g, (all, name) => values[name] ?? all);

  window.grouped = number => numbers.format(number); // as in the templates
  window.t = (message, values = {}) => fill(inLanguage(message), values);
  window.tn = (count, message, values = {}) => {
    const [one, many = one] = inLanguage(message).split('|');
    // Portuguese says "0 sessões", as in the package i18n.
    return fill(count && plural.select(count) === 'one' ? one : many, { n: grouped(count), ...values });
  };

  // The server reloads a page whose parts would come in another language.
  document.addEventListener('htmx:configRequest', ev => { ev.detail.headers['X-Prosa-Language'] = root.lang; });

  // A note for the next page. The browser may refuse to keep it.
  window.leaveNote = name => { try { sessionStorage.setItem(name, 'yes'); } catch { /* storage may be off */ } };
  window.takeNote = name => {
    try {
      const found = sessionStorage.getItem(name) !== null;
      sessionStorage.removeItem(name);
      return found;
    } catch { return false; }
  };

  // An address below Settings answers a form, and must not get the form again.
  window.loadAgain = () => (location.pathname.startsWith('/settings/') ? location.replace('/settings') : location.reload());

  document.addEventListener('htmx:historyCacheMissLoad', ev => {
    if (ev.detail.xhr.getResponseHeader('Content-Language') !== root.lang) loadAgain();
  });

  // So does a page that the browser kept from before the change.
  const key = 'prosa.language';
  const remember = () => { try { localStorage.setItem(key, root.lang); } catch { /* storage may be off */ } };
  remember();
  window.addEventListener('pageshow', ev => {
    if (!ev.persisted) return;
    let now; // stays unknown when storage is off
    try { now = localStorage.getItem(key); } catch { /* so the page loads again */ }
    if (now !== root.lang) loadAgain();
  });
})();
