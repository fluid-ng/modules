// SPDX-License-Identifier: AGPL-3.0-or-later
// fluid-ng (front project) — the signature editor. Without this file, the text field remains
// usable: it shows the HTML, and the server cleans it the same way.
(function () {
  'use strict';

  // On a phone the sections are a strip: the open one must not stay out of sight.
  var open = document.querySelector('.reglages-nav [aria-current="page"]');
  if (open) open.scrollIntoView({ block: 'nearest', inline: 'center' });

  // Filter conditions: what a row asks for depends on its field, so it follows a change of field.
  var conds = document.querySelector('.conds');
  if (conds) {
    var table = JSON.parse(conds.dataset.table);
    var noValue = ['pj', 'accuse', 'carnet', 'invitation', 'echange'];
    var fitValue = function (row) {
      var compared = row.querySelector('.cond-cmp').value.replace('!', '');
      row.toggleAttribute('data-sans-valeur', noValue.indexOf(row.dataset.champ) >= 0 || compared === 'existe');
    };
    var fitField = function (row) {
      var field = row.querySelector('.cond-champ').value;
      var select = row.querySelector('.cond-cmp');
      var kept = select.value;
      row.dataset.champ = field;
      select.textContent = '';
      table[field].forEach(function (o) {
        var option = document.createElement('option');
        option.value = o.Value;
        option.textContent = o.Name;
        select.appendChild(option);
      });
      if (table[field].some(function (o) { return o.Value === kept; })) select.value = kept;
      var value = row.querySelector('.cond-valeur');
      value.value = '';
      value.type = field === 'date' ? 'date' : 'text';
      fitValue(row);
    };
    conds.addEventListener('change', function (e) {
      if (e.target.matches('.cond-champ')) fitField(e.target.closest('.cond'));
      else if (e.target.matches('.cond-cmp')) fitValue(e.target.closest('.cond'));
    });
    document.addEventListener('click', function (e) {
      if (e.target.closest('[data-action="ajouter-condition"]')) {
        var copy = conds.lastElementChild.cloneNode(true);
        copy.querySelectorAll('input').forEach(function (c) { c.value = ''; });
        copy.querySelectorAll('select').forEach(function (c) { c.selectedIndex = 0; });
        conds.appendChild(copy);
        fitField(copy);
        copy.querySelector('.cond-champ').focus();
        return;
      }
      var remove = e.target.closest('[data-action="retirer-condition"]');
      if (!remove) return;
      var row = remove.closest('.cond');
      if (row.parentNode.children.length > 1) { row.remove(); return; }
      row.querySelectorAll('input').forEach(function (c) { c.value = ''; });
      row.querySelector('.cond-champ').selectedIndex = 0;
      fitField(row);
    });
  }

  var form = document.querySelector('[data-signature-form]');
  if (!form) return;
  var editor = form.querySelector('.sig-texte');
  var source = form.querySelector('textarea[name="html"]');
  var tools = form.querySelector('.sig-outils');
  source.hidden = true;
  editor.hidden = false;
  tools.hidden = false;
  form.querySelector('label[for="s-source"]').removeAttribute('for');

  document.execCommand('styleWithCSS', false, false);
  document.execCommand('defaultParagraphSeparator', false, 'div');

  // Keeps the selection in the text when a tool is pressed.
  tools.addEventListener('mousedown', function (e) { e.preventDefault(); });
  // An image goes to the briefcase, as in Classic, and the signature names it there (doc:); the
  // editor shows it from the front. Pasted or dropped, a file takes the same way: never a data:
  // address in the signature.
  var picker = form.querySelector('[data-sig-image]');
  var status = form.querySelector('[data-sig-etat]');
  var refusal = form.querySelector('[data-sig-erreur]');
  // The bound is said before an image is chosen, and an image above it is refused here, before it
  // is sent; the server refuses it too (413).
  var maxImage = picker ? Number(picker.getAttribute('data-max')) || 262144 : 0;
  var aide = form.querySelector('[data-sig-aide]');
  if (aide) aide.hidden = false;
  // A size as the server says it (weightSaid): Ko rounded up below a megabyte, Mo with one decimal.
  function weight(n) {
    return n < 1048576 ? Tf('%d KB', Math.ceil(n / 1024)) : Tf('%s MB', new Intl.NumberFormat(document.documentElement.lang || undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 }).format(n / 1048576));
  }
  function refuse(text) {
    status.textContent = '';
    refusal.textContent = text;
    refusal.hidden = false;
  }
  var caret = null;
  function keepCaret() {
    var s = window.getSelection();
    if (s.rangeCount && editor.contains(s.getRangeAt(0).startContainer)) caret = s.getRangeAt(0).cloneRange();
  }
  editor.addEventListener('keyup', keepCaret);
  editor.addEventListener('mouseup', keepCaret);
  editor.addEventListener('input', keepCaret);
  function insertImage(file) {
    refusal.hidden = true;
    if (!/^image\/(png|jpeg|gif)$/.test(file.type)) { refuse(T('A PNG, JPEG or GIF image.')); return; }
    if (file.size > maxImage) {
      refuse(Tf('Image too heavy: %s at most (yours: %s).', weight(maxImage), weight(file.size)));
      return;
    }
    status.textContent = T('Sending the image…');
    var x = new XMLHttpRequest();
    x.open('POST', form.action + '/image');
    x.setRequestHeader('X-File-Name', encodeURIComponent(file.name || 'signature'));
    x.setRequestHeader('X-CSRF-Token', document.body.dataset.csrf); // the page's, renewed after a refusal
    x.setRequestHeader('Content-Type', file.type);
    x.addEventListener('loadend', function () {
      if (x.status !== 200) {
        var said = (x.responseText || '').trim();
        refuse(said && said.length < 300 ? said : x.status === 413 ? Tf('Image too heavy: %s at most (yours: %s).', weight(maxImage), weight(file.size))
          : T('The image could not be added.'));
        return;
      }
      var got = JSON.parse(x.responseText);
      var img = document.createElement('img');
      img.setAttribute('src', got.src);
      img.setAttribute('dfsrc', got.doc);
      img.setAttribute('width', got.width);
      img.setAttribute('height', got.height);
      img.setAttribute('alt', got.alt);
      var range = caret && editor.contains(caret.startContainer) ? caret : null;
      if (range) {
        range.deleteContents();
        range.insertNode(img);
        range.setStartAfter(img);
        range.collapse(true);
        var s = window.getSelection();
        s.removeAllRanges();
        s.addRange(range);
        caret = range.cloneRange();
      } else {
        editor.append(img);
      }
      status.textContent = T('Image added, stored in Files.');
    });
    x.send(file);
  }
  function imageFiles(list) {
    return Array.prototype.filter.call(list || [], function (f) { return /^image\//.test(f.type); });
  }
  if (picker) picker.addEventListener('change', function () {
    Array.prototype.forEach.call(picker.files, insertImage);
    picker.value = '';
  });
  // Without an image tool (the signature of an identity of the core), a pasted or dropped image is refused, not taken.
  function noImage(e, files) {
    if (picker || !files.length) return false;
    e.preventDefault();
    refuse(T('A signature of this server takes no image: only text, links and formatting.'));
    return true;
  }
  editor.addEventListener('paste', function (e) {
    var files = imageFiles(e.clipboardData && e.clipboardData.files);
    if (noImage(e, files) || !files.length) return;
    e.preventDefault();
    keepCaret();
    files.forEach(insertImage);
  });
  editor.addEventListener('drop', function (e) {
    var files = imageFiles(e.dataTransfer && e.dataTransfer.files);
    if (noImage(e, files) || !files.length) return;
    e.preventDefault();
    files.forEach(insertImage);
  });

  tools.addEventListener('click', function (e) {
    var tool = e.target.closest('[data-commande]');
    if (!tool) return;
    var command = tool.dataset.commande;
    if (command === 'image') { keepCaret(); picker.click(); return; }
    if (command !== 'lien') { document.execCommand(command); return; }
    var address = window.getSelection().toString().trim();
    if (/^https?:\/\//.test(address)) document.execCommand('createLink', false, address);
  });
  form.addEventListener('submit', function () { source.value = editor.innerHTML; });
})();

// The notices of new mail: this browser's permission, asked for by a click and never otherwise
// (a request without a gesture is refused by Safari and counted against the site by Chrome).
(function () {
  var zone = document.getElementById('avis-permission');
  if (!zone) return;
  var state = document.getElementById('avis-etat');
  var ask = document.getElementById('avis-autoriser');
  var wanted = document.querySelector('#avis input[name="bureau"]');
  function show() {
    // Notifications ask for a secure page (https): elsewhere the browser refuses them without asking.
    var p = !window.isSecureContext ? 'insecure' : window.Notification ? Notification.permission : 'absent';
    state.textContent = {
      insecure: T('Notifications need a secure connection (https): this browser will not show them here.'),
      granted: T('This browser shows the notifications.'),
      denied: T('This browser refuses them: allow them in the settings of the site, then reload the page.'),
      'default': T('This browser has not been allowed yet.'),
      absent: T('This browser cannot show notifications.')
    }[p];
    ask.hidden = p !== 'default';
    zone.hidden = !wanted.checked;
  }
  wanted.addEventListener('change', show);
  ask.addEventListener('click', function () {
    var asked = Notification.requestPermission(show);
    if (asked && asked.then) asked.then(show);
  });
  show();
})();

// Lecture: typing a delay chooses « Après … secondes ».
(function () {
  var delay = document.querySelector('#lecture [name="secondes"]');
  if (!delay) return;
  var radio = document.querySelector('#lecture [name="lu"][value="delai"]');
  ['focus', 'input'].forEach(function (t) { delay.addEventListener(t, function () { radio.checked = true; }); });
})();

// Réponse automatique: the message for the outside shows when one is sent to it.
(function () {
  var zone = document.getElementById('absence-exterieur-bloc');
  if (!zone) return;
  var form = zone.closest('form');
  function show() {
    var v = (form.querySelector('[name="exterieur"]:checked') || {}).value;
    zone.hidden = v !== 'tous' && v !== 'inconnus';
  }
  form.addEventListener('change', function (e) { if (e.target.name === 'exterieur') show(); });
  show();
})();

// Importer: the archive goes as the request's own body, its options in the address. The server
// passes it on to Zimbra as it arrives, and answers once Zimbra has read it all.
(function () {
  var form = document.querySelector('[data-import]');
  if (!form) return;
  var state = document.getElementById('import-etat');
  var list = document.getElementById('import-avertissements');
  var confirmation = document.getElementById('import-confirmer-bloc');
  var button = form.querySelector('button[type="submit"]');
  function fitReset() {
    var reset = (form.querySelector('[name="doublons"]:checked') || {}).value === 'reset';
    confirmation.hidden = !reset;
    if (!reset) confirmation.querySelector('input').checked = false;
  }
  function say(text, failed) {
    state.textContent = text;
    state.classList.toggle('erreur', !!failed);
    state.classList.toggle('secondaire', !failed);
  }
  form.addEventListener('change', function (e) {
    if (e.target.name === 'doublons') fitReset();
    // Another archive: what was said of the last one no longer holds.
    if (e.target.name === 'archive') { say(''); list.hidden = true; list.textContent = ''; }
  });
  fitReset();
  form.addEventListener('submit', function (e) {
    e.preventDefault();
    var file = form.querySelector('[name="archive"]').files[0];
    list.hidden = true;
    list.textContent = '';
    if (!file) { say(T('Choose a .tgz archive.'), true); return; }
    if (file.size > Number(form.dataset.max)) { say(Tf('This archive exceeds %s, the limit of this server.', form.dataset.maxTexte), true); return; }
    var options = new URLSearchParams();
    new FormData(form).forEach(function (v, k) { if (typeof v === 'string') options.append(k, v); });
    var x = new XMLHttpRequest();
    x.open('POST', form.action + '?' + options.toString());
    x.setRequestHeader('X-CSRF-Token', document.body.dataset.csrf);
    x.setRequestHeader('Content-Type', 'application/x-compressed-tar');
    // As htmx does: a lost session then answers 401, not the login page.
    x.setRequestHeader('HX-Request', 'true');
    x.upload.addEventListener('progress', function (ev) {
      if (ev.lengthComputable && ev.loaded < ev.total) say(Tf('Sending the archive: %d %%', Math.round(ev.loaded / ev.total * 100)));
    });
    x.upload.addEventListener('load', function () { say(T('The server is importing the archive: this can take several minutes.')); });
    x.addEventListener('load', function () {
      button.disabled = false;
      if (x.status !== 200) {
        var plain = /^text\/plain/.test(x.getResponseHeader('Content-Type') || '');
        say(plain && x.responseText.trim() ? x.responseText.trim() : T('The import did not succeed.'), true);
        return;
      }
      var r;
      try { r = JSON.parse(x.responseText); } catch (err) { say(T('The import did not succeed.'), true); return; }
      say(r.message, r.interrompu);
      (r.avertissements || []).forEach(function (t) {
        var li = document.createElement('li');
        li.textContent = t;
        list.appendChild(li);
      });
      list.hidden = !list.children.length;
    });
    x.addEventListener('error', function () { button.disabled = false; say(T('Connection lost during the import.'), true); });
    button.disabled = true;
    say(T('Sending the archive…'));
    x.send(file);
  });
})();

// External accounts: the test answers in the form, without reloading it, so that the password
// stays typed; « Relever maintenant » says where the collection stands. Without this file, both
// go through the server's pages.
(function () {
  'use strict';
  function post(url, body) {
    return fetch(url, { method: 'POST', body: body, credentials: 'same-origin',
      headers: { 'HX-Request': 'true', 'X-CSRF-Token': document.body.dataset.csrf } });
  }
  function textOf(r, fallback) {
    var plain = /^text\/plain/.test(r.headers.get('Content-Type') || '');
    return plain ? r.text().then(function (t) { return t.trim() || fallback; }) : Promise.resolve(fallback);
  }

  var form = document.querySelector('[data-compte-externe]');
  if (form) {
    var port = form.querySelector('[name="port"]');
    var security = form.querySelector('[name="securite"]');
    var fitPort = function () {
      port.placeholder = security.value === 'tls' ? port.dataset.portTls : port.dataset.portSsl;
    };
    security.addEventListener('change', fitPort);
    fitPort();
    var state = document.getElementById('ce-test');
    var say = function (text, failed) {
      state.hidden = !text;
      state.textContent = text;
      state.classList.toggle('erreur', !!failed);
      state.classList.toggle('confirme', !failed);
    };
    form.querySelector('[data-tester]').addEventListener('click', function (e) {
      e.preventDefault();
      if (!form.reportValidity()) return;
      var button = e.currentTarget;
      button.disabled = true;
      say(T('Connecting to the remote server…'));
      state.classList.remove('confirme');
      post(button.formAction, new URLSearchParams(new FormData(form))).then(function (r) {
        return textOf(r, T('The test did not succeed.')).then(function (t) { say(t, !r.ok); });
      }, function () { say(T('Connection lost during the test.'), true); }).then(function () { button.disabled = false; });
    });
  }

  document.querySelectorAll('form[data-relever]').forEach(function (f) {
    var state = f.closest('.compte-externe').querySelector('[data-etat-releve]');
    var button = f.querySelector('button');
    var say = function (text, failed) {
      state.textContent = text;
      state.classList.toggle('regle-alerte', !!failed);
    };
    // Up to a minute: a longer collection goes on on the server, whose page then tells. The server
    // starts it in its own time: until it is seen running, an end may be the last one's.
    var follow = function (tries, grace, seen) {
      fetch(document.body.dataset.prefixe + '/reglages/comptes/releve?id=' + encodeURIComponent(f.dataset.relever),
        { credentials: 'same-origin', headers: { 'HX-Request': 'true' } })
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(function (c) {
          if (!c) { say(T('The state of the fetch cannot be read: reload the page.'), true); button.disabled = false; return; }
          seen = seen || !c.fini;
          if (c.fini && !seen && grace > 0) { setTimeout(function () { follow(tries - 1, grace - 1, seen); }, 1500); return; }
          say(c.message, c.echec);
          if (!c.fini && tries > 0) { setTimeout(function () { follow(tries - 1, grace, seen); }, 2000); return; }
          if (!c.fini) say(T('The fetch goes on on the server: reload the page later for its result.'));
          button.disabled = false;
        }, function () { say(T('Connection lost.'), true); button.disabled = false; });
    };
    f.addEventListener('submit', function (e) {
      e.preventDefault();
      button.disabled = true;
      say(T('Asking for a fetch…'));
      post(f.action, new URLSearchParams(new FormData(f))).then(function (r) {
        if (r.status === 202) { say(T('Fetch started…')); setTimeout(function () { follow(30, 2, false); }, 1000); return; }
        return textOf(r, T('The fetch could not be started.')).then(function (t) { say(t, true); button.disabled = false; });
      }, function () { say(T('Connection lost.'), true); button.disabled = false; });
    });
  });
})();

// A rule applied to a folder: a batch after another until the folder is done, the bar and the
// counts kept up to date, and once the first batches are timed, how long the rest should take;
// « Arrêter » stops between two batches. Without this file, each batch is a page of its own, with
// « Continuer ».
(function () {
  'use strict';
  var form = document.querySelector('form[data-filtrage]');
  var go = form && form.querySelector('[data-filtrage-lancer]');
  if (!go) return;
  var state = form.querySelector('[data-filtrage-etat]');
  var bar = form.querySelector('progress');
  var leave = form.querySelector('[data-filtrage-quitter]');
  var lot = Number(form.dataset.tailleLot) || 100; // not data-lot: front.js takes that for the mail selection bar
  var running = false, stopping = false, started = 0, done = 0;
  // What the rest should take, from the batches done so far: said after three.
  function rest(s) {
    if (done < 3) return '';
    var min = Math.round((Date.now() - started) / done * Math.ceil((s.total - s.vus) / lot) / 60000);
    if (min < 1) return ' ' + T('Less than a minute left.');
    if (min < 120) return ' ' + Tf('About %d min left.', min);
    return ' ' + Tf('About %d h left.', Math.round(min / 60));
  }
  function field(name) { return form.querySelector('[name="' + name + '"]'); }
  function say(text, failed) {
    state.textContent = text;
    state.classList.toggle('erreur', !!failed);
  }
  function end() {
    running = false;
    leave.textContent = T('Back to the filters');
  }
  function batch() {
    fetch(form.action, { method: 'POST', body: new URLSearchParams(new FormData(form)), credentials: 'same-origin',
      headers: { 'HX-Request': 'true', 'X-CSRF-Token': document.body.dataset.csrf } })
      .then(function (r) {
        if (r.ok) return r.json();
        var plain = /^text\/plain/.test(r.headers.get('Content-Type') || '');
        return (plain ? r.text() : Promise.resolve('')).then(function (t) {
          throw new Error(t.trim() || T('The filtering was interrupted.'));
        });
      })
      .then(function (s) {
        field('vus').value = s.vus;
        field('modifies').value = s.modifies;
        field('total').value = s.total;
        field('depuis').value = s.depuis;
        bar.max = s.total;
        bar.value = s.vus;
        done++;
        if (s.depuis && stopping) { say(s.arret); end(); return; }
        if (s.depuis) { say(s.message + rest(s)); batch(); } else { say(s.message); end(); }
      }, function (e) {
        say(e instanceof TypeError ? T('Connection lost during the filtering.') : e.message, true);
        end();
      });
  }
  form.addEventListener('submit', function (e) {
    e.preventDefault();
    if (running) return;
    running = true;
    go.hidden = true;
    bar.hidden = false;
    leave.textContent = T('Stop');
    say(T('Filtering…'));
    started = Date.now();
    batch();
  });
  leave.addEventListener('click', function (e) {
    if (!running) return;
    e.preventDefault();
    stopping = true;
    say(T('Stopping at the end of this batch…'));
  });
})();
