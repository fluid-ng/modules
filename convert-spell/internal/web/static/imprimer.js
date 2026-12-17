// SPDX-License-Identifier: AGPL-3.0-or-later
// fluid-ng — print page. Each HTML body is a sandboxed frame of the front's origin, without script:
// before printing, the frames take the height of their content, in light theme, with their quoted
// text unfolded. Without this file, the page prints all the same, the frames at their fixed height.
(function () {
  'use strict';
  var frames = Array.prototype.slice.call(document.querySelectorAll('iframe[data-corps-imp]'));
  function fit(f) {
    try {
      var d = f.contentDocument;
      if (!d || !d.documentElement) return;
      d.documentElement.dataset.theme = 'light';
      Array.prototype.forEach.call(d.querySelectorAll('details'), function (x) { x.open = true; });
      var h = Math.max(d.documentElement.scrollHeight, d.body ? d.body.scrollHeight : 0);
      f.style.height = Math.ceil(h) + 4 + 'px';
    } catch (e) { /* another origin: the frame keeps its height */ }
  }
  function loaded(f) {
    try {
      var d = f.contentDocument;
      return !!d && d.URL !== 'about:blank' && d.readyState === 'complete';
    } catch (e) { return true; }
  }
  // Images (a record's photo) are waited for too, loaded or not.
  var images = Array.prototype.slice.call(document.images).filter(function (i) { return !i.complete; });
  var waiting = frames.filter(function (f) { return !loaded(f); }).length + images.length;
  var printed = false;
  function ready() {
    frames.forEach(fit);
    if (document.body.dataset.auto === '1' && waiting <= 0 && !printed) {
      printed = true;
      setTimeout(function () { window.print(); }, 100);
    }
  }
  frames.forEach(function (f) {
    if (!loaded(f)) f.addEventListener('load', function () { waiting--; ready(); });
  });
  images.forEach(function (i) {
    var done = function () { waiting--; ready(); };
    i.addEventListener('load', done, { once: true });
    i.addEventListener('error', done, { once: true });
  });
  window.addEventListener('beforeprint', function () { frames.forEach(fit); });
  var button = document.getElementById('imprimer');
  if (button) button.addEventListener('click', function () { frames.forEach(fit); window.print(); });
  ready();
})();
