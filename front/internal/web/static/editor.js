// SPDX-License-Identifier: AGPL-3.0-or-later
// Opens the document editor with the configuration the server prepared and signed. The editor's
// script is loaded from here: a server that is down must end in a message, not a blank page.
(function () {
  'use strict';
  var LOAD_TIMEOUT = 20000;
  var frame = document.querySelector('.editor-frame');
  function fail() { document.getElementById('editor-error').hidden = false; }
  var editor;
  // Document Server closed the session while the page slept (a hidden tab), and keeps the editor
  // read-only: a new configuration, the latest version under its session's key, opens it again.
  // Should it not come, the page itself is asked again.
  function refresh() {
    fetch(frame.dataset.refresh, { credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
      .then(function (r) {
        if (!r.ok) throw new Error('configuration : ' + r.status);
        return r.json();
      })
      .then(function (config) { editor.refreshFile(config); })
      .catch(function () { location.reload(); });
  }
  // « Save Copy as… » and « Rename… » show in the editor only if the page declares them. Both ask the front, which acts: the
  // address Document Server gives for the copy is never fetched from here, and the front reads it only from Document Server.
  function ask(url, body) {
    return fetch(url, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'Accept': 'application/json', 'X-CSRF-Token': frame.dataset.csrf },
      body: JSON.stringify(body) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { j.ok = r.ok; return j; }); })
      .catch(function () { return { ok: false }; });
  }
  function say(text) { if (editor && editor.showMessage) editor.showMessage(text); }
  function saveAs(e) {
    var d = (e && e.data) || {};
    ask(frame.dataset.copy, { title: d.title, fileType: d.fileType, url: d.url }).then(function (j) {
      if (j.ok) say(frame.dataset.saved.replace('%s', j.nom));
      else say(j.erreur || frame.dataset.failed);
    });
  }
  function rename(e) {
    ask(frame.dataset.rename, { title: typeof e.data === 'string' ? e.data : (e.data && e.data.title) }).then(function (j) {
      if (!j.ok) { say(j.erreur || frame.dataset.failed); return; }
      title = j.nom;
      document.title = title;
    });
  }
  var title = frame.dataset.name;
  function open() {
    var config = JSON.parse(frame.dataset.config);
    config.width = '100%';
    config.height = '100%';
    config.events = {
      onDocumentStateChange: function (e) { document.title = title + (e.data ? ' *' : ''); },
      onRequestRefreshFile: refresh,
      onRequestRename: rename,
      onError: function (e) { if (window.console) window.console.log('document editor', e && e.data); }
    };
    if (frame.dataset.copy) config.events.onRequestSaveAs = saveAs;
    try {
      editor = new window.DocsAPI.DocEditor('onlyoffice', config);
    } catch (e) {
      fail();
    }
  }
  var timer = setTimeout(fail, LOAD_TIMEOUT);
  var script = document.createElement('script');
  script.src = frame.dataset.script;
  script.addEventListener('error', function () { clearTimeout(timer); fail(); });
  script.addEventListener('load', function () {
    clearTimeout(timer);
    if (window.DocsAPI) open(); else fail();
  });
  document.head.appendChild(script);
})();
