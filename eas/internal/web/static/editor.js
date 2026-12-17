// Opens the document editor with the configuration the server prepared and signed. The editor's
// script is loaded from here: a server that is down must end in a message, not a blank page.
(function () {
  'use strict';
  var LOAD_TIMEOUT = 20000;
  var frame = document.querySelector('.editor-frame');
  function fail() { document.getElementById('editor-error').hidden = false; }
  function open() {
    var config = JSON.parse(frame.dataset.config);
    var title = document.title;
    config.width = '100%';
    config.height = '100%';
    config.events = {
      onDocumentStateChange: function (e) { document.title = title + (e.data ? ' *' : ''); },
      onError: function (e) { if (window.console) window.console.log('document editor', e && e.data); }
    };
    try {
      new window.DocsAPI.DocEditor('onlyoffice', config);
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
