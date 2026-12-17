// SPDX-License-Identifier: AGPL-3.0-or-later
// The words the scripts say. The page hands them in a JSON block (id="i18n"): the language, and the translations of the
// keys the scripts use. A key without a translation is shown as it is written, English, without its context ("New|message"
// says "New"). T("key"), Tf("key %s", a), N(n, "one", "other"), Nf(n, "%d one", "%d other"): the keys are literals, so that
// the server can find them (a key built at run time would be shown in English and nothing would say so).
(function () {
  'use strict';
  var data = { lang: 'en', t: {} };
  try {
    var block = document.getElementById('i18n');
    var read = block ? JSON.parse(block.textContent) : null;
    if (read && read.t) data = read;
  } catch (e) { /* English */ }
  function T(key) {
    var s = data.t[key];
    if (typeof s === 'string' && s !== '') return s;
    var i = key.lastIndexOf('|');
    return i > 0 ? key.slice(0, i) : key;
  }
  function format(text, args) {
    var next = 0;
    return text.replace(/%([sdv%])/g, function (m, verb) {
      if (verb === '%') return '%';
      return next < args.length ? String(args[next++]) : m;
    });
  }
  function Tf(key) { return format(T(key), Array.prototype.slice.call(arguments, 1)); }
  // As in the server: French and Portuguese take 0 and 1 as singular, the other languages anything but 1 as plural.
  function plural(n) {
    var lang = String(data.lang || 'en').toLowerCase();
    if (lang === 'fr' || lang === 'pt' || lang === 'pt-br') return n > 1 || n < -1 ? 1 : 0;
    return n !== 1 ? 1 : 0;
  }
  function N(n, one, other) { return T(plural(n) === 0 ? one : other); }
  function Nf(n, one, other) { return format(N(n, one, other), [n]); }
  window.T = T; window.Tf = Tf; window.N = N; window.Nf = Nf;
})();
