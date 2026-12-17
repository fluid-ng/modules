// SPDX-License-Identifier: AGPL-3.0-or-later
// Fichiers: upload by drag and drop or by the picker, new version, move.
// Files go one by one: the server passes them on to Zimbra as they are received.
(function () {
  'use strict';
  var body = document.body;
  var list = document.getElementById('liste-fichiers');
  var choice = document.getElementById('choix-fichiers');
  var choiceVersion = document.getElementById('choix-version');
  if (!list) return;

  // Several files at once: the list's selection is the mail's (front.js). Its boxes also belong to
  // a GET form, zip-fichiers: the bar's zip button submits it, and the server answers with the
  // archive (ZmBriefcaseController.downloadFile).

  function say(text, action, onAction) {
    if (window.frontAnnoncer) window.frontAnnoncer(text, action, onAction);
  }
  // headers: more, such as a version's note (never in the address: a proxy's log keeps it).
  function send(url, file, onProgress, headers) {
    return new Promise(function (ok) {
      var x = new XMLHttpRequest();
      x.open('POST', url);
      x.setRequestHeader('X-CSRF-Token', body.dataset.csrf);
      x.setRequestHeader('X-Front', '1');
      x.setRequestHeader('HX-Request', 'true'); // a refusal comes back in words, to announce as is
      Object.keys(headers || {}).forEach(function (h) { x.setRequestHeader(h, headers[h]); });
      if (file) x.setRequestHeader('Content-Type', file.type || 'application/octet-stream');
      if (onProgress) x.upload.addEventListener('progress', function (e) { if (e.lengthComputable) onProgress(e.loaded / e.total); });
      x.addEventListener('load', function () { ok({ code: x.status, texte: x.responseText }); });
      x.addEventListener('error', function () { ok({ code: 0, texte: '' }); });
      x.send(file || null);
    });
  }
  function read(text) {
    try { return JSON.parse(text); } catch (e) { return {}; }
  }
  // The list is re-read from the page address, which carries the folder, the order and the open
  // file: its row stays highlighted.
  function reload() {
    if (window.htmx) window.htmx.ajax('GET', location.pathname + location.search, { target: '#lignes', swap: 'innerHTML', source: body });
  }
  function addVersion(r) {
    send(r.adresse + '/version?ver=' + r.version + '&depot=' + encodeURIComponent(r.depot)).then(function (v) {
      if (v.code === 200) { say(Tf('New version of "%s" saved.', r.nom)); reload(); }
      else say(v.code === 422 ? v.texte : T('The version could not be saved.'));
    });
  }
  function upload(files) {
    var url = list.dataset.depotFichiers;
    if (!url || !files.length) return;
    var l = Array.prototype.slice.call(files), done = 0, refusal = [];
    var chain = Promise.resolve();
    l.forEach(function (f, i) {
      chain = chain.then(function () {
        var rank = l.length > 1 ? ' ' + Tf('(%d of %d)', i + 1, l.length) : '';
        return send(url, f, function (p) {
          say(Tf('Sending "%s"%s: %d %%', f.name, rank, Math.round(p * 100)));
        }, { 'X-File-Name': encodeURIComponent(f.name) }).then(function (r) {
          if (r.code === 200) { done++; return; }
          if (r.code === 409) { refusal.push(read(r.texte)); return; }
          if (r.code === 0) say(Tf('Connection lost while sending "%s".', f.name));
          else say(r.code === 422 ? r.texte : Tf('"%s" could not be saved.', f.name));
        });
      });
    });
    chain.then(function () {
      if (done) reload();
      if (refusal.length === 1) {
        say(Tf('"%s" already exists.', refusal[0].nom), T('Make it a new version'), function () { addVersion(refusal[0]); });
      } else if (refusal.length > 1) {
        say(Tf('%d files have a name already taken: nothing was replaced.', refusal.length));
      } else if (done) {
        say(done > 1 ? Tf('%d files added.', done) : T('File added.'));
      }
    });
  }
  function withFiles(e) {
    return e.dataTransfer && Array.prototype.indexOf.call(e.dataTransfer.types, 'Files') >= 0;
  }

  // Dragging from the computer: the whole list column and the reading pane accept the drop.
  var depth = 0;
  function zone(e) { return e.target.closest && e.target.closest('#liste-fichiers, #lecture'); }
  document.addEventListener('dragenter', function (e) {
    if (!withFiles(e) || !list.dataset.depotFichiers) return;
    depth++;
    list.classList.add('depot-actif');
  });
  document.addEventListener('dragleave', function (e) {
    if (!withFiles(e) || !list.dataset.depotFichiers) return;
    depth = Math.max(0, depth - 1);
    if (!depth) list.classList.remove('depot-actif');
  });
  document.addEventListener('dragover', function (e) {
    if (withFiles(e) && list.dataset.depotFichiers && zone(e)) e.preventDefault();
  });
  document.addEventListener('drop', function (e) {
    if (!withFiles(e)) return;
    depth = 0;
    list.classList.remove('depot-actif');
    e.preventDefault(); // otherwise the browser opens the file in place of the page
    if (zone(e)) upload(e.dataTransfer.files);
  });

  // Dragging a row onto a folder of the column: a ticked row takes the whole selection with it.
  var rowDragged = null, dragged = '';
  document.addEventListener('dragstart', function (e) {
    var a = e.target.closest && e.target.closest('.ligne[data-fichier]');
    if (!a) return;
    rowDragged = a;
    var picked = Array.prototype.map.call(document.querySelectorAll('#lignes .coche:checked'), function (c) { return c.value; });
    var ids = picked.indexOf(a.dataset.fichier) >= 0 ? picked : [a.dataset.fichier];
    dragged = ids.map(encodeURIComponent).join(',');
    var label = ids.length > 1 ? Tf('%d files', ids.length) : a.querySelector('.de').textContent;
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', label);
    if (window.frontDragGhost) window.frontDragGhost(e, label);
  });
  document.addEventListener('dragend', function () {
    rowDragged = null;
    document.querySelectorAll('.nav.survol-depot').forEach(function (n) { n.classList.remove('survol-depot'); });
  });
  document.addEventListener('dragover', function (e) {
    var n = rowDragged && e.target.closest && e.target.closest('[data-depot-fichier]');
    document.querySelectorAll('.nav.survol-depot').forEach(function (x) { if (x !== n) x.classList.remove('survol-depot'); });
    if (!n) return;
    e.preventDefault();
    n.classList.add('survol-depot');
  });
  document.addEventListener('drop', function (e) {
    var n = rowDragged && e.target.closest && e.target.closest('[data-depot-fichier]');
    if (!n || !window.htmx) return;
    e.preventDefault();
    if (n.dataset.depotFichier === list.dataset.dossierFichiers) return; // already there
    // The list's order comes with HX-Current-URL: nothing in the address.
    window.htmx.ajax('POST', list.dataset.fichiers + '/f/' + dragged + '/action', { target: '#lecture', swap: 'innerHTML', source: body,
      values: { op: n.dataset.depotFichier === '3' ? 'trash' : 'move', cible: n.dataset.depotFichier } });
  });

  var addressVersion = '';
  var checkin = false; // the file is extracted to this account: its new version releases it
  document.addEventListener('click', function (e) {
    if (e.target.closest('[data-action="fichiers-choisir"]')) {
      var palette = document.getElementById('palette');
      if (palette && palette.open) palette.close();
      choice.click();
      return;
    }
    var v = e.target.closest('[data-action="fichier-version"]');
    if (v) { addressVersion = v.dataset.url; checkin = !!v.dataset.titre; choiceVersion.click(); }
  });
  // Something changed on the server, such as a saved edit: the list follows without being replaced,
  // and the open file reloads only if it has a new version.
  function refresh() {
    if (!window.htmx || document.hidden) return;
    var file = document.querySelector('.fiche-fichier');
    var query = new URLSearchParams(location.search);
    if (file) { query.set('ouvert', file.dataset.id); query.set('ver', file.dataset.version); }
    var folder = prefixFolder();
    window.htmx.ajax('GET', folder + '/etat?' + query.toString(), { target: '#lignes', swap: 'none', source: body });
  }
  function prefixFolder() { return location.pathname.replace(/\/f\/[^/]+(\/texte)?$/, ''); }
  document.addEventListener('front:change', refresh);
  document.addEventListener('fiche-changee', function () {
    if (window.htmx) window.htmx.ajax('GET', location.pathname + location.search, { target: '#lecture', swap: 'innerHTML', source: body });
  });

  // A row deleted from another tab: the list is what is out of date.
  document.addEventListener('htmx:responseError', function (e) {
    if (e.detail.xhr && e.detail.xhr.status === 404) reload();
  });
  // Text editor: ⌘S saves, and typed text is not lost by leaving. Inside the page, a first click
  // elsewhere only warns; a second one goes.
  function editorText() { return document.querySelector('form[data-editeur-texte]'); }
  var leaveWarned = false;
  document.addEventListener('input', function (e) {
    var f = e.target.closest && e.target.closest('form[data-editeur-texte]');
    if (f) { f.dataset.modifie = '1'; leaveWarned = false; }
  });
  document.addEventListener('keydown', function (e) {
    var f = editorText();
    if (!f || !(e.metaKey || e.ctrlKey) || e.altKey || (e.key || '').toLowerCase() !== 's') return;
    e.preventDefault();
    f.requestSubmit();
  });
  // Saving swaps the editor: the cursor, the scroll and the view shown come back where they were.
  // Only the editor's own request counts: a Markdown preview that lands in between, or fails, leaves
  // them for the save.
  var cursor = null;
  function fromEditor(e) {
    var x = e.detail.requestConfig && e.detail.requestConfig.elt;
    return !!(x && x.matches && x.matches('form[data-editeur-texte]'));
  }
  document.addEventListener('htmx:beforeRequest', function (e) {
    var f = editorText();
    if (f && e.detail.elt === f) {
      var z = f.elements.texte;
      cursor = { debut: z.selectionStart, fin: z.selectionEnd, haut: z.scrollTop, focus: document.activeElement === z, vue: f.dataset.vue };
    }
  });
  document.addEventListener('htmx:afterSwap', function (e) {
    var f = editorText();
    if (!f || !cursor || !fromEditor(e)) return;
    var z = f.elements.texte;
    if (cursor.vue) showView(f, cursor.vue);
    if (cursor.focus) z.focus();
    z.setSelectionRange(Math.min(cursor.debut, z.value.length), Math.min(cursor.fin, z.value.length));
    z.scrollTop = cursor.haut;
    cursor = null;
  });
  document.addEventListener('htmx:afterRequest', function (e) { if (!e.detail.successful && fromEditor(e)) cursor = null; });
  // Markdown, where the editor is too narrow for both: the text, or its preview, by the bar's two
  // buttons. The preview follows the text either way.
  function showView(f, view) {
    f.dataset.vue = view;
    f.querySelectorAll('[data-vue-md]').forEach(function (b) { b.setAttribute('aria-pressed', String(b.dataset.vueMd === view)); });
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-vue-md]');
    var f = b && b.closest('form[data-editeur-texte]');
    if (!f) return;
    showView(f, b.dataset.vueMd);
    if (b.dataset.vueMd === 'texte') f.elements.texte.focus();
  });
  // Past the session's term, a preview does not take the page to the login page while one types,
  // asking at each pause whether to leave it: it stops following, said once. Saving goes as before.
  var expiredSaid = false;
  document.addEventListener('htmx:beforeOnLoad', function (e) {
    var x = e.detail.requestConfig && e.detail.requestConfig.elt;
    if (!x || !x.matches || !x.matches('form[data-editeur-texte] textarea[hx-post]') || e.detail.xhr.status !== 401) return;
    e.preventDefault();
    if (!expiredSaid) { expiredSaid = true; say(T('Your session has expired: the preview no longer follows the text.')); }
  });
  // « Extraire »: once the file is extracted to this account, it downloads, as in Classic. Before the
  // swap: the button leaves with it, and what happens to it after no longer reaches the document.
  document.addEventListener('htmx:beforeSwap', function (e) {
    var source = e.detail.requestConfig && e.detail.requestConfig.elt;
    var url = source && source.dataset && source.dataset.apresTelecharger;
    if (!url || e.detail.isError || e.detail.xhr.status !== 200) return;
    var a = document.createElement('a');
    a.href = url;
    a.download = '';
    a.hidden = true;
    document.body.appendChild(a);
    a.click();
    a.remove();
  });
  document.addEventListener('htmx:beforeRequest', function (e) {
    var f = editorText();
    if (!f || !f.dataset.modifie || f.contains(e.detail.elt) && e.detail.elt.tagName === 'FORM') return;
    if (e.detail.target && e.detail.target.id !== 'lecture') return;
    if (leaveWarned) { leaveWarned = false; return; }
    e.preventDefault();
    leaveWarned = true;
    say(T('The text is not saved: ⌘S to save it, or click again to give it up.'));
  });
  window.addEventListener('beforeunload', function (e) {
    var f = editorText();
    if (f && f.dataset.modifie) { e.preventDefault(); e.returnValue = ''; }
  });
  document.addEventListener('submit', function (e) {
    var f = e.target.closest && e.target.closest('form[data-editeur-texte]');
    if (f && !window.htmx) delete f.dataset.modifie; // a plain post leaves the page
  });

  choice.addEventListener('change', function () { upload(choice.files); choice.value = ''; });
  // The file chosen, a note for the version, as Classic's check-in dialog (ZmCheckinDialog, its
  // « Notes » sent as desc): optional, and the version goes only once the dialog says so.
  var noteDialog = document.getElementById('version-note');
  var pending = null;
  choiceVersion.addEventListener('change', function () {
    var f = choiceVersion.files[0];
    if (!f) return;
    if (!noteDialog) { sendVersion(f, ''); return; }
    pending = f;
    noteDialog.querySelector('#version-note-titre').textContent = checkin ? T('Save the file') : T('New version');
    noteDialog.querySelector('#version-note-liberer').hidden = !checkin;
    noteDialog.querySelector('#version-note-ok').textContent = checkin ? T('Save and release') : T('Save the version');
    noteDialog.querySelector('#version-note-fichier').textContent = Tf('"%s"', f.name);
    noteDialog.querySelector('#version-note-texte').value = '';
    noteDialog.returnValue = '';
    noteDialog.showModal();
  });
  if (noteDialog) noteDialog.addEventListener('close', function () {
    var f = pending;
    pending = null;
    if (f && noteDialog.returnValue === 'oui') sendVersion(f, noteDialog.querySelector('#version-note-texte').value.trim());
    else choiceVersion.value = '';
  });
  function sendVersion(f, note) {
    var headers = note ? { 'X-Version-Note': encodeURIComponent(note) } : null;
    send(addressVersion, f, function (p) { say(Tf('Sending "%s": %d %%', f.name, Math.round(p * 100))); }, headers).then(function (r) {
      choiceVersion.value = '';
      if (r.code === 200) {
        say(checkin ? T('File saved and released.') : T('New version saved.'));
        if (window.htmx) window.htmx.ajax('GET', location.pathname + location.search, { target: '#lecture', swap: 'innerHTML', source: body });
        reload();
      } else say(r.code === 422 ? r.texte : T('The version could not be saved.'));
    });
  }
})();
