// SPDX-License-Identifier: AGPL-3.0-or-later
// fluid-ng (front project) — what this browser keeps of the page's look, put on the root before
// the first paint: the theme, the density, the folded sections. Loaded in the head without defer,
// before the style sheet. front.js is deferred: it runs once the page is drawn, and a theme it set
// showed every new page for a moment in the system's (from Courrier to Agenda, a dark page between
// two light ones, as long as the scripts took to come).
(function () {
  'use strict';
  var root = document.documentElement;
  try {
    // The server already wrote the theme it was told (the front_theme cookie, kept by front.js);
    // this browser's choice wins over it.
    var t = localStorage.getItem('front.theme');
    var chosen = t === 'dark' || t === 'light';
    if (chosen) root.dataset.theme = t; else delete root.dataset.theme;
    // Before the style sheet applies, the browser paints the page's background by this meta.
    var scheme = document.querySelector('meta[name="color-scheme"]');
    if (scheme) scheme.content = chosen ? t : 'light dark';
    if (localStorage.getItem('front.densite') === 'compacte') root.dataset.densite = 'compacte';
    var folded = localStorage.getItem('front.replie');
    if (folded) root.dataset.replie = folded;
  } catch (e) { /* storage unavailable: the server's theme, the default density, everything unfolded */ }
})();
