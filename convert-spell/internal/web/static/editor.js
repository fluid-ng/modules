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
  function open() {
    var config = JSON.parse(frame.dataset.config);
    var title = document.title;
    config.width = '100%';
    config.height = '100%';
    config.events = {
      onDocumentStateChange: function (e) { document.title = title + (e.data ? ' *' : ''); },
      onRequestRefreshFile: refresh,
      onError: function (e) { if (window.console) window.console.log('document editor', e && e.data); }
    };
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
