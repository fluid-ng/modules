// Fichiers: upload by drag and drop or by the picker, new version, move.
// Files go one by one: the server passes them on to Zimbra as they are received.
(function () {
  'use strict';
  var body = document.body;
  var list = document.getElementById('liste-fichiers');
  var choice = document.getElementById('choix-fichiers');
  var choiceVersion = document.getElementById('choix-version');
  if (!list) return;

  function say(text, action, onAction) {
    if (window.frontAnnoncer) window.frontAnnoncer(text, action, onAction);
  }
  function send(url, file, onProgress) {
    return new Promise(function (ok) {
      var x = new XMLHttpRequest();
      x.open('POST', url);
      x.setRequestHeader('X-CSRF-Token', body.dataset.csrf);
      x.setRequestHeader('X-Front', '1');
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
      if (v.code === 200) { say('Nouvelle version de « ' + r.nom + ' » enregistrée.'); reload(); }
      else say(v.code === 422 ? v.texte : 'La version n’a pas pu être enregistrée.');
    });
  }
  function upload(files) {
    var url = list.dataset.depotFichiers;
    if (!url || !files.length) return;
    var l = Array.prototype.slice.call(files), done = 0, refusal = [];
    var chain = Promise.resolve();
    l.forEach(function (f, i) {
      chain = chain.then(function () {
        var rank = l.length > 1 ? ' (' + (i + 1) + ' sur ' + l.length + ')' : '';
        return send(url + '?nom=' + encodeURIComponent(f.name), f, function (p) {
          say('Envoi de « ' + f.name + ' »' + rank + ' : ' + Math.round(p * 100) + ' %');
        }).then(function (r) {
          if (r.code === 200) { done++; return; }
          if (r.code === 409) { refusal.push(read(r.texte)); return; }
          if (r.code === 0) say('Connexion perdue pendant l’envoi de « ' + f.name + ' ».');
          else say(r.code === 422 ? r.texte : '« ' + f.name + ' » n’a pas pu être enregistré.');
        });
      });
    });
    chain.then(function () {
      if (done) reload();
      if (refusal.length === 1) {
        say('« ' + refusal[0].nom + ' » existe déjà.', 'En faire une nouvelle version', function () { addVersion(refusal[0]); });
      } else if (refusal.length > 1) {
        say(refusal.length + ' fichiers portent un nom déjà pris : rien n’a été remplacé.');
      } else if (done) {
        say(done > 1 ? done + ' fichiers ajoutés.' : 'Fichier ajouté.');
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

  // Dragging a row onto a folder of the column.
  var rowDragged = null;
  document.addEventListener('dragstart', function (e) {
    var a = e.target.closest && e.target.closest('.ligne[data-fichier]');
    if (!a) return;
    rowDragged = a;
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', a.querySelector('.de').textContent);
    if (window.frontDragGhost) window.frontDragGhost(e, a.querySelector('.de').textContent);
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
    window.htmx.ajax('POST', rowDragged.pathname + '/action' + location.search, { target: '#lecture', swap: 'innerHTML', source: body,
      values: { op: n.dataset.depotFichier === '3' ? 'trash' : 'move', cible: n.dataset.depotFichier } });
  });

  var addressVersion = '';
  document.addEventListener('click', function (e) {
    if (e.target.closest('[data-action="fichiers-choisir"]')) {
      var palette = document.getElementById('palette');
      if (palette && palette.open) palette.close();
      choice.click();
      return;
    }
    var v = e.target.closest('[data-action="fichier-version"]');
    if (v) { addressVersion = v.dataset.url; choiceVersion.click(); }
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
  function prefixFolder() { return location.pathname.replace(/\/f\/[^/]+$/, ''); }
  document.addEventListener('front:change', refresh);
  document.addEventListener('fiche-changee', function () {
    if (window.htmx) window.htmx.ajax('GET', location.pathname + location.search, { target: '#lecture', swap: 'innerHTML', source: body });
  });

  // A row deleted from another tab: the list is what is out of date.
  document.addEventListener('htmx:responseError', function (e) {
    if (e.detail.xhr && e.detail.xhr.status === 404) reload();
  });
  choice.addEventListener('change', function () { upload(choice.files); choice.value = ''; });
  choiceVersion.addEventListener('change', function () {
    var f = choiceVersion.files[0];
    if (!f) return;
    send(addressVersion, f, function (p) { say('Envoi de « ' + f.name + ' » : ' + Math.round(p * 100) + ' %'); }).then(function (r) {
      choiceVersion.value = '';
      if (r.code === 200) {
        say('Nouvelle version enregistrée.');
        if (window.htmx) window.htmx.ajax('GET', location.pathname + location.search, { target: '#lecture', swap: 'innerHTML', source: body });
        reload();
      } else say(r.code === 422 ? r.texte : 'La version n’a pas pu être enregistrée.');
    });
  });
})();
