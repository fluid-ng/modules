// SPDX-License-Identifier: AGPL-3.0-or-later
// fluid-ng (front project) — the little JavaScript that htmx does not cover: theme, keyboard
// shortcuts, ⌘K palette. No framework, no dependency. Everything works without this file:
// links and forms remain real links and real forms.
(function () {
  'use strict';

  // What every request of the interface that writes goes through, fetch and XMLHttpRequest (htmx too):
  // it carries the account of the page (X-Front-Compte), which the server compares with the session's:
  // a page of another account never writes with the session now signed in. After a refusal for the
  // session or the token (401, 403, a redirection), the next request first asks for the token again
  // (/compte/jeton), and goes on only if the account is the page's. The only place that does it.
  var nativeFetch = window.fetch.bind(window);
  var tokenStale = false;
  // What a refusal for the token, the session or the account says: other refusals (a right, a rule) are
  // answers to the request, not to the page, and keep their words.
  function tokenRefusal(text) { return /jeton CSRF absent|Un autre compte est connecté|version précédente|session expirée|CSRF token missing|Another account is signed in|previous version|session expired/.test(String(text || '')); }
  function writes(method) { method = String(method || 'GET').toUpperCase(); return method !== 'GET' && method !== 'HEAD' && method !== 'OPTIONS'; }
  function sameOrigin(u) { try { return new URL(u, location.href).origin === location.origin; } catch (e) { return false; } }
  // 'oui': the token is the one of this page's account, taken ; 'autre': another account is signed in ;
  // 'non': no session, or no answer.
  function renewToken() {
    var mine = document.body.dataset.compte || '';
    return nativeFetch((document.body.dataset.prefixe || '') + '/compte/jeton', { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      if (r.redirected || !r.ok) return 'non';
      return r.json().then(function (j) {
        if (!j || !j.jeton) return 'non';
        if ((j.compte || '') !== mine) return 'autre';
        document.body.dataset.csrf = j.jeton;
        document.body.setAttribute('hx-headers', JSON.stringify({ 'X-CSRF-Token': j.jeton, 'X-Front-Compte': mine }));
        tokenStale = false;
        return 'oui';
      });
    }).catch(function () { return 'non'; });
  }
  window.frontRenouveler = renewToken;
  var otherAccount = T('Another account is signed in in this browser: sign in again with this one.');
  window.fetch = function (input, init) {
    var method = (init && init.method) || 'GET';
    if (typeof input !== 'string' || !writes(method) || !sameOrigin(input)) return nativeFetch(input, init);
    var send = function (renewed) {
      var headers = new Headers((init && init.headers) || {});
      if (!headers.has('X-Front-Compte')) headers.set('X-Front-Compte', document.body.dataset.compte || '');
      // The token is the page's, renewed after a refusal; the header prevails over the form's.
      if ((renewed || !headers.has('X-CSRF-Token')) && document.body.dataset.csrf) headers.set('X-CSRF-Token', document.body.dataset.csrf);
      return nativeFetch(input, Object.assign({}, init, { headers: headers })).then(function (r) {
        if (r.redirected || r.status === 401) { tokenStale = true; return r; }
        if (r.status !== 403) return r;
        return r.clone().text().then(function (t) {
          if (tokenRefusal(t)) tokenStale = true;
          return r;
        });
      });
    };
    if (!tokenStale) return send(false);
    return renewToken().then(function (state) {
      if (state === 'autre') return new Response(otherAccount, { status: 403 });
      return send(state === 'oui');
    });
  };
  (function () {
    var proto = XMLHttpRequest.prototype, open = proto.open, setHeader = proto.setRequestHeader, send = proto.send;
    proto.open = function (method, url) { this._fMethod = method; this._fUrl = String(url); this._fSet = {}; return open.apply(this, arguments); };
    proto.setRequestHeader = function (name) { if (this._fSet) this._fSet[String(name).toLowerCase()] = true; return setHeader.apply(this, arguments); };
    proto.send = function () {
      if (writes(this._fMethod) && sameOrigin(this._fUrl)) {
        if (!(this._fSet && this._fSet['x-front-compte'])) setHeader.call(this, 'X-Front-Compte', document.body.dataset.compte || '');
        if (!(this._fSet && this._fSet['x-csrf-token']) && document.body.dataset.csrf) setHeader.call(this, 'X-CSRF-Token', document.body.dataset.csrf);
        this.addEventListener('load', function () {
          if (this.status === 401 || (this.status === 403 && tokenRefusal(this.responseText))) { tokenStale = true; renewToken(); }
        });
      }
      return send.apply(this, arguments);
    };
  })();

  // Theme: system preference by default, explicit choice remembered in this browser.
  var root = document.documentElement;
  root.classList.add('js'); // what only makes sense with JavaScript is displayed under .js
  // htmx no longer keeps pages (see htmx-config): those from earlier versions held mail and calendars
  // in clear, for the next account on this browser.
  try { localStorage.removeItem('htmx-history-cache'); } catch (e) { /* nothing was stored */ }
  // The theme, the density and the folded sections are on the root already, by tete.js, before
  // the first paint. Here, the theme is only told to the server, which keeps it in step.
  try {
    var t = localStorage.getItem('front.theme');
    rememberTheme(t === 'dark' || t === 'light' ? t : '');
  } catch (e) { /* storage unavailable: the cookie stays as it is */ }

  // The server serves the pages, and a body's iframe that has no script, in the theme chosen
  // here: they are drawn in it from the start, before their style sheet and scripts come. ""
  // follows the system: the cookie goes.
  function rememberTheme(value) {
    document.cookie = value ? 'front_theme=' + value + '; path=/; max-age=31536000; SameSite=Lax'
      : 'front_theme=; path=/; max-age=0; SameSite=Lax';
  }

  function toggleTheme() {
    var dark = root.dataset.theme
      ? root.dataset.theme === 'dark'
      : window.matchMedia('(prefers-color-scheme: dark)').matches;
    root.dataset.theme = dark ? 'light' : 'dark';
    try { localStorage.setItem('front.theme', root.dataset.theme); } catch (e) { /* idem */ }
    rememberTheme(root.dataset.theme);
    document.querySelectorAll('iframe[data-corps]').forEach(function (f) {
      try { f.contentDocument.documentElement.dataset.theme = root.dataset.theme; } catch (e) { /* idem */ }
    });
  }

  // Column sections. The state lives on the root: the server often sends the column back.
  function updateFolds() {
    var l = (root.dataset.replie || '').split(' ');
    document.querySelectorAll('[data-action="replier"]').forEach(function (b) {
      var opened = l.indexOf(b.dataset.section) < 0 ? 'true' : 'false';
      if (b.getAttribute('aria-expanded') !== opened) b.setAttribute('aria-expanded', opened);
    });
  }
  updateFolds();
  document.addEventListener('htmx:oobAfterSwap', updateFolds);
  document.addEventListener('htmx:afterSettle', updateFolds);
  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-action="replier"]');
    if (!b) return;
    var l = (root.dataset.replie || '').split(' ').filter(Boolean);
    var i = l.indexOf(b.dataset.section);
    if (i < 0) l.push(b.dataset.section); else l.splice(i, 1);
    root.dataset.replie = l.join(' ');
    try { localStorage.setItem('front.replie', root.dataset.replie); } catch (err) { /* idem */ }
    updateFolds();
  });

  // A folder of Courrier's column folds its subfolders (plis.go): hidden at once, those under a folder
  // still folded staying hidden when it opens; then the account is told, one change after the other,
  // so that the next page, on any device, comes folded the same way.
  var foldsSent = Promise.resolve();
  function applyFolderFolds(nav) {
    var folded = {};
    nav.querySelectorAll('[data-replier-dossier][aria-expanded="false"]').forEach(function (b) { folded[b.dataset.replierDossier] = true; });
    nav.querySelectorAll('.nav-ligne[data-ancetres]').forEach(function (l) {
      var hide = l.dataset.ancetres.split(' ').some(function (a) { return folded[a]; });
      if (l.hidden !== hide) l.hidden = hide;
    });
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-replier-dossier]');
    if (!b) return;
    var fold = b.getAttribute('aria-expanded') !== 'false';
    b.setAttribute('aria-expanded', fold ? 'false' : 'true');
    applyFolderFolds(b.closest('.section-repli') || document);
    var id = b.dataset.replierDossier;
    foldsSent = foldsSent.then(function () {
      return fetch((document.body.dataset.prefixe || '') + '/dossiers/' + encodeURIComponent(id) + '/replier', { method: 'POST', credentials: 'same-origin',
        body: new URLSearchParams({ replie: fold ? '1' : '0' }), headers: { 'X-CSRF-Token': document.body.dataset.csrf } })
        .then(function (r) { if (!r.ok) throw new Error(String(r.status)); })
        .catch(function () { announce(T('This folder is folded here, but not for next time: the server did not keep it.')); });
    });
  });

  // Announcement at the bottom of the screen. Without it, a failed htmx request changes nothing on
  // the page, and
  // the interface seems frozen.
  var timerAnnouncement;
  function announce(text, action, onAction, duration) {
    var a = document.getElementById('annonce');
    if (!a) return;
    a.textContent = text;
    if (action) {
      var b = document.createElement('button');
      b.type = 'button';
      b.textContent = action;
      b.addEventListener('click', function () { a.hidden = true; onAction(); });
      a.appendChild(b);
    }
    a.hidden = false;
    clearTimeout(timerAnnouncement);
    timerAnnouncement = setTimeout(function () { a.hidden = true; }, duration || 6000);
  }
  window.frontAnnoncer = announce;
  // Adding a task leaves the field empty and ready for the next one.
  document.addEventListener('htmx:afterRequest', function (e) {
    var f = e.detail.elt;
    if (!f || !f.matches || !f.matches('[data-ajout-tache]') || !e.detail.successful) return;
    f.reset();
    f.querySelector('input[name="titre"]').focus();
  });
  // When the clicked element disappears with the response, only the server can still announce.
  document.addEventListener('annoncer', function (e) { if (e.detail && e.detail.value) announce(e.detail.value); });
  document.addEventListener('htmx:responseError', function (e) {
    var xhr = e.detail.xhr, code = xhr ? xhr.status : 0, text = xhr ? xhr.responseText : '';
    // A refusal for the token, the session or the account: the page takes its token again, and says what
    // it found, once. Any other refusal keeps its own words.
    if (code === 401 || (code === 403 && tokenRefusal(text))) {
      renewToken().then(function (state) {
        announce(state === 'oui' ? T('The page has resumed its session: try again.') : state === 'autre' ? otherAccount : code === 401 ? T('Your session has expired: sign in again.') : text);
      });
      return;
    }
    announce(code === 404 ? T('This item no longer exists.') : code === 422 || code === 403 || code === 409 ? text : T('The server could not answer. Try again in a moment.'));
  });
  document.addEventListener('htmx:afterRequest', function (e) {
    var a = e.detail.elt && e.detail.elt.dataset && e.detail.elt.dataset.annonce;
    if (a && e.detail.successful) announce(a);
  });
  document.addEventListener('htmx:sendError', function () {
    announce(T('Cannot connect. Check the network, then try again.'));
  });

  // List rows: J / K move the selection and open the conversation.
  function rows() { return Array.prototype.slice.call(document.querySelectorAll('[data-ligne]')); }
  var markedRow = ''; // the row last highlighted: a list come back later does not take it away
  var markedAmong = []; // the list's rows then, in order: where it stood, should it leave the list
  function rowKey(a) { return a.dataset.conv || a.getAttribute('href') || ''; }
  function mark(a) {
    rows().forEach(function (x) { x.classList.remove('sel'); x.removeAttribute('aria-current'); });
    a.classList.add('sel');
    a.setAttribute('aria-current', 'true');
    markedRow = rowKey(a);
    markedAmong = rows().map(rowKey);
  }
  // The page comes with its open conversation highlighted: the keys start from it as from a click.
  rows().filter(function (x) { return x.classList.contains('sel'); }).slice(0, 1).forEach(function (a) {
    markedRow = rowKey(a);
    markedAmong = rows().map(rowKey);
  });
  // A row the server highlights (after Suppr, Archiver…: the one that follows) is the one the keys
  // go on from, and the one a list asked from an earlier row must not take away: asked while the
  // deleted conversation was still open, such a list comes back without any highlight.
  // At the swap, not at the settle, 20 ms later: a list asked in between would take the highlight
  // away from a memory still on the deleted row.
  document.addEventListener('htmx:afterSwap', function () {
    var shown = rows().filter(function (x) { return x.classList.contains('sel'); })[0];
    if (!shown) return;
    markedRow = rowKey(shown);
    markedAmong = rows().map(rowKey);
  });
  // Where the keys start in l for a step: the highlighted row. Without it, the row last chosen, by the
  // mouse or by the keys, if a list come back later has dropped its highlight. Gone from the list (read
  // under « Non lus », the list then updated), the place it had: down goes to the row that followed it,
  // up to the one before. Only when nothing was chosen in this list does the top come first (-1).
  function startOf(l, step) {
    var i = l.findIndex(function (a) { return a.classList.contains('sel'); });
    if (i >= 0 || !markedRow) return i;
    var keys = l.map(rowKey);
    i = keys.indexOf(markedRow);
    if (i >= 0) return i;
    var at = markedAmong.indexOf(markedRow), before = -1, after = -1;
    for (var k = at - 1; at >= 0 && k >= 0 && before < 0; k--) before = keys.indexOf(markedAmong[k]);
    for (k = at + 1; at >= 0 && k < markedAmong.length && after < 0; k++) after = keys.indexOf(markedAmong[k]);
    if (before < 0 && after < 0) return -1; // another list: none of its rows remain
    if (step > 0) return after >= 0 ? after - 1 : before;
    return before >= 0 ? before + 1 : after;
  }
  // Going back restores the page snapshot: the highlighted row there is the one from back then.
  document.addEventListener('htmx:historyRestore', function () {
    var here = location.pathname + location.search;
    var a = rows().filter(function (x) { return x.getAttribute('href') === here; })[0];
    if (a) mark(a);
    setTimeout(monitor, 0); // the snapshot has the age of the page: list and counters update
  });
  // The row follows the key right away; it opens once the keys pause (60 ms), the request before
  // it given up (hx-sync). What the keys open is marked as read only after 300 ms of rest, as
  // Classic waits (LIST_SELECTION_SHORTCUT_DELAY): going down a list does not mark what it flies over.
  var openingDeferred = null;
  var keyOpened = null;
  var direction = ''; // where the reading last went, for what opens after a deletion (« adaptive »)
  // The blanks of a long list (see « A long list is a window ») that the keys and the ranges must read before
  // they go on: between two rows of the list, or beyond one, up (dir -1) or down (dir 1).
  function gapsBetween(a, b) {
    var out = [], la = a && a.closest('li'), lb = b && b.closest('li');
    if (!la || !lb || la === lb) return out;
    var down = !!(la.compareDocumentPosition(lb) & Node.DOCUMENT_POSITION_FOLLOWING);
    for (var n = down ? la.nextElementSibling : la.previousElementSibling; n && n !== lb; n = down ? n.nextElementSibling : n.previousElementSibling) {
      if (n.classList.contains('trou')) out.push(n);
    }
    return out;
  }
  function gapsBeyond(a, dir) {
    var out = [];
    for (var n = a.closest('li'); n; n = dir > 0 ? n.nextElementSibling : n.previousElementSibling) {
      if (n.classList.contains('trou')) out.push(n);
    }
    return out;
  }
  // readGaps reads the blanks, then calls again; true when there was something to read.
  function readGaps(gaps, again) {
    if (!gaps.length) return false;
    Promise.all(gaps.map(readPage)).then(function (done) {
      if (done.every(Boolean)) again();
      else announce(T('The list could not be read again: try again in a moment.'));
    });
    return true;
  }
  function move(step) {
    var l = rows();
    if (!l.length) return false;
    direction = step < 0 ? 'haut' : 'bas';
    var at = startOf(l, step);
    var i = Math.max(0, Math.min(l.length - 1, at + step));
    var gaps = gapsBetween(at >= 0 ? l[at] : null, l[i]);
    if (!isFinite(step)) gaps = gaps.concat(gapsBeyond(l[i], step > 0 ? 1 : -1));
    else if (at < 0) gaps = gapsBeyond(l[i], -1);
    if (readGaps(gaps, function () { move(step); })) return true;
    return land(l[i]);
  }
  // land highlights a row and opens it a moment later.
  function land(row) {
    mark(row);
    // Focus follows the highlight: otherwise Enter reopens the row that was clicked earlier.
    var focused = document.activeElement;
    if (focused && focused.closest && focused.closest('[data-ligne]')) row.focus({ preventScroll: true });
    row.scrollIntoView({ block: 'nearest' });
    clearTimeout(openingDeferred);
    openingDeferred = setTimeout(function () { keyOpened = row.dataset.conv || null; row.click(); }, 60);
    return true;
  }
  // Maj+J, Maj+K: the next unread row below, or above. The blanks between the row and the one found are
  // read first, and the search goes again: a row nearer than the one found may be in them.
  function moveUnread(step) {
    var l = rows();
    if (!l.length) return false;
    var i = startOf(l, step);
    for (var j = i < 0 ? (step > 0 ? 0 : l.length - 1) : i + step; j >= 0 && j < l.length; j += step) {
      if (!l[j].classList.contains('nonlu')) continue;
      var between = i >= 0 ? gapsBetween(l[i], l[j]) : gapsBeyond(l[j], -step);
      if (readGaps(between, function () { moveUnread(step); })) return true;
      // With no row chosen there is no distance to go: the row found is the one, and the blanks read
      // (which grow the list) do not move it.
      return i < 0 ? land(l[j]) : move(j - i);
    }
    // None among the rows loaded: the blank nearest beyond the last one holds rows that are not loaded now.
    var edge = l[step > 0 ? l.length - 1 : 0];
    var beyond = gapsBeyond(edge, step > 0 ? 1 : -1);
    var inside = i >= 0 ? gapsBetween(l[i], edge) : [];
    var next = inside.length ? inside : beyond;
    if (next.length && readGaps([next[0]], function () { moveUnread(step); })) return true;
    announce(step > 0 ? T('No unread message further down.') : T('No unread message further up.'));
    return false;
  }
  // A page of rows: what the column shows, minus one to keep the thread.
  function pageOfRows() {
    var container = document.getElementById('lignes');
    var row = rows()[0];
    return container && row ? Math.max(1, Math.floor(container.clientHeight / row.offsetHeight) - 1) : 1;
  }

  // Multiple selection: checkboxes on the list, X for the current row, Shift+click for
  // a range. The action bar then replaces the filters.
  function selection() {
    return Array.prototype.map.call(document.querySelectorAll('.coche:checked'), function (c) { return c.value; });
  }
  function updateSelection() {
    var batch = document.getElementById('lot');
    if (!batch) return;
    var n = selection().length;
    batch.hidden = n === 0;
    // Mails by message and records say it in the masculine (data-genre), conversations not.
    var masculine = batch.dataset.genre === 'm' || byMessage();
    var word = masculine ? N(n, 'selected|masculine', 'selected|masculine plural') : N(n, 'selected|feminine', 'selected|feminine plural');
    document.getElementById('lot-nb').textContent = n + ' ' + word; // read aloud whole
    var seen = batch.querySelector('.lot-nb');
    if (seen) {
      seen.querySelector('.lot-n').textContent = n;
      seen.querySelector('.lot-long').textContent = word;
    }
    var l = document.getElementById('lignes');
    if (l) l.classList.toggle('choix', n > 0);
  }
  function onSelection(op) {
    return act(selection().join(','), document.querySelector('.liste').dataset.dossier, { op: op });
  }
  // The selection of records (contacts.html): their action address takes them all, separated by
  // commas, as Classic's ContactAction does; whom to write to comes in the body, not the address.
  function onRecords(verb) {
    var list = document.querySelector('.liste[data-fiches]');
    var ids = selection();
    if (!list || !ids.length || !window.htmx) return;
    var url = list.dataset.fiches + '/f/' + ids.map(encodeURIComponent).join(',') + '/action';
    if (verb === 'ecrire') {
      var to = [];
      document.querySelectorAll('.coche:checked').forEach(function (c) {
        (c.dataset.a || '').split('\n').forEach(function (a) { if (a && to.indexOf(a) < 0) to.push(a); });
      });
      if (!to.length) { announce(T('No address in the selection.')); return; }
      window.htmx.ajax('POST', prefix + '/nouveau', { target: '#redaction-zone', source: document.body, values: { a: to } });
    } else if (verb === 'imprimer') {
      window.open(list.dataset.fiches + '/imprimer?f=' + ids.map(encodeURIComponent).join(','), '_blank', 'noopener');
    } else if (verb === 'etiqueter') {
      openItPalette('', 'etiqueter-element', null, null, url);
    } else if (verb === 'deplacer') {
      openItPalette('', 'carnets', list.dataset.carnet, null, url);
    } else if (verb === 'groupe') {
      openItPalette('', 'groupes', list.dataset.carnet, null, url.slice(0, -'/action'.length));
    } else if (verb === 'trash') {
      window.htmx.ajax('POST', url, { swap: 'none', source: document.body, values: { op: 'trash' } });
    } else if (verb === 'destroy') {
      // A source without a trash of contacts: the records are destroyed, after a question.
      dialogFolder('contacts-detruire', '', ids.length, url);
    }
  }
  // The selection of tasks (taches.html): their action address takes them all, separated by
  // commas; the answer is the open task and the list, as for one task.
  function onTasks(verb) {
    var list = document.querySelector('.liste[data-taches]');
    var ids = selection().map(encodeURIComponent).join(',');
    if (!list || !ids || !window.htmx) return;
    var url = list.dataset.taches + '/t/' + ids + '/action';
    if (verb === 'imprimer') {
      window.open(list.dataset.taches + '/imprimer?t=' + ids, '_blank', 'noopener');
    } else if (verb === 'etiqueter') {
      openItPalette('', 'etiqueter-element', null, null, url);
    } else if (verb === 'deplacer') {
      openItPalette('', 'listes', list.dataset.liste, null, url);
    } else if (verb === 'terminer' || verb === 'trash') {
      window.htmx.ajax('POST', url, { target: '#lecture', source: document.body, values: verb === 'trash' ? { op: 'trash' } : { op: 'terminer', fait: '1' } });
    }
  }
  // The selection of files (fichiers.html): their action address takes them all, separated by
  // commas; the zip is the bar's own form.
  function onFiles(verb) {
    var list = document.querySelector('.liste[data-fichiers]');
    var ids = selection().map(encodeURIComponent).join(',');
    if (!list || !ids || !window.htmx) return;
    var url = list.dataset.fichiers + '/f/' + ids + '/action';
    if (verb === 'etiqueter') {
      openItPalette('', 'etiqueter-element', null, null, url);
    } else if (verb === 'deplacer') {
      openItPalette('', 'dossiers-fichiers', list.dataset.dossierFichiers, null, url);
    } else if (verb === 'trash' || verb === 'lock' || verb === 'unlock') {
      window.htmx.ajax('POST', url, { target: '#lecture', swap: 'innerHTML', source: document.body, values: { op: verb } });
    }
  }
  // A button aimed at a mail of the selection acts on the whole selection, the way the selection
  // bar does. Aimed at any other mail, it stays on that mail. Capturing keeps htmx from sending it.
  document.addEventListener('click', function (e) {
    var ids = selection();
    if (!ids.length) return;
    var row = e.target.closest('.ligne-lu'), bar = !row && e.target.closest('.actions [hx-post][hx-vals]');
    if (!row && !bar) return;
    var open = document.querySelector('#lecture .fil');
    if (ids.indexOf(row ? row.dataset.lu : open && open.dataset.conv) < 0) return;
    e.stopPropagation();
    onSelection(row ? row.dataset.op : JSON.parse(bar.getAttribute('hx-vals')).op);
  }, true);
  // A key aims at nothing on screen: like Suppr, it takes the selection first.
  function keyOnSelection(key) {
    if (!selection().length) return false;
    if (document.querySelector('.liste[data-fiches]')) {
      var verb = { '#': 'trash', r: 'ecrire' }[key];
      if (verb === 'trash' && document.querySelector('[data-lot-fiches="destroy"]')) verb = 'destroy';
      if (verb && (verb !== 'trash' || document.querySelector('[data-lot-fiches="trash"]'))) onRecords(verb);
      return !!verb;
    }
    if (document.querySelector('.liste[data-taches]')) {
      if (key === '#' && document.querySelector('[data-lot-taches="trash"]')) onTasks('trash');
      return key === '#';
    }
    if (document.querySelector('.liste[data-fichiers]')) {
      if (key === '#' && document.querySelector('[data-lot-fichiers="trash"]')) onFiles('trash');
      return key === '#';
    }
    var unread = document.querySelector('.lignes li:has(.coche:checked) .ligne.nonlu');
    // S follows the selection, or, all of it followed already, stops following it: as U does.
    var unflagged = document.querySelector('.lignes li:has(.coche:checked) .ligne:not(.suivi)');
    if (key === '#' && inTrash()) { askDestruction(selection()); return true; }
    var junk = document.querySelector('.liste').dataset.dossier === '4';
    var op = { e: 'archive', s: unflagged ? 'flag' : '!flag', u: unread ? 'read' : '!read', '#': 'trash', '!': junk ? '!spam' : 'spam' }[key];
    if (op) onSelection(op);
    return !!op;
  }
  var lastTicked = null; // the anchor of a range: the last row ticked, or clicked
  var extended = null;   // the other end of a range made with Maj+arrows
  document.addEventListener('click', function (e) {
    var c = e.target.closest('[data-coche]');
    if (!c) return;
    if (e.shiftKey && lastTicked && lastTicked.isConnected) {
      // A range over a blank ticks the rows between: they are read first, and the click goes again.
      var between = gapsBetween(lastTicked, c);
      if (between.length) {
        e.preventDefault();
        readGaps(between, function () { c.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, shiftKey: true })); });
        return;
      }
      var all = Array.prototype.slice.call(document.querySelectorAll('[data-coche]'));
      var a = all.indexOf(lastTicked), b = all.indexOf(c);
      all.slice(Math.min(a, b), Math.max(a, b) + 1).forEach(function (x) { x.checked = c.checked; });
    }
    lastTicked = c;
    extended = null;
    updateSelection();
  });
  // The rows themselves, as Classic's list (DwtListView, ZmListView._itemClicked): ⌘-click or
  // Ctrl-click adds a row to the selection or takes it out, the row open with it the first time;
  // Maj-click selects the range from the anchor; a plain click opens one row alone. The ticks are
  // the selection. Several rows selected, the reading stays on what it shows, as in Classic.
  function boxOf(row) {
    var li = row.closest('li');
    return li && li.querySelector('[data-coche]');
  }
  function anchorBox() {
    if (lastTicked && lastTicked.isConnected) return lastTicked;
    var open = document.querySelector('#lignes a.ligne.sel');
    return open && boxOf(open);
  }
  // tickRange ticks the rows from one box to the other; add keeps the others ticked.
  function tickRange(from, to, add) {
    var all = Array.prototype.slice.call(document.querySelectorAll('[data-coche]'));
    var a = all.indexOf(from), b = all.indexOf(to);
    if (a < 0) a = b;
    all.forEach(function (x, i) {
      if (i >= Math.min(a, b) && i <= Math.max(a, b)) x.checked = true;
      else if (!add) x.checked = false;
    });
  }
  document.addEventListener('click', function (e) {
    var row = e.button === 0 && e.target.closest && e.target.closest('#lignes a.ligne');
    var box = row && boxOf(row);
    if (!box) return;
    if (e.metaKey || e.ctrlKey || e.shiftKey) {
      // Not opened, not followed as a link.
      e.preventDefault();
      e.stopPropagation();
      var anchor = anchorBox();
      if (e.shiftKey) {
        var span = gapsBetween(anchor || box, box);
        if (span.length) { readGaps(span, function () { row.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, button: 0, shiftKey: true, metaKey: e.metaKey, ctrlKey: e.ctrlKey })); }); return; }
        tickRange(anchor || box, box, e.metaKey || e.ctrlKey);
        lastTicked = anchor || box;
      } else {
        if (!selection().length && anchor && anchor !== box) anchor.checked = true;
        box.checked = !box.checked;
        lastTicked = box;
      }
    } else if (e.isTrusted) {
      // A click of the hand; J, K and the arrows open by a click of their own, ticks kept.
      document.querySelectorAll('.coche:checked').forEach(function (x) { x.checked = false; });
      lastTicked = box;
    }
    extended = null;
    updateSelection();
  }, true);
  // Maj+↓ and Maj+↑ stretch the selection from the anchor, as Classic's list; the row reached
  // takes the focus, not the reading.
  function extend(step) {
    var boxes = Array.prototype.slice.call(document.querySelectorAll('[data-coche]'));
    if (!boxes.length) return false;
    var anchor = anchorBox() || boxes[0];
    lastTicked = anchor;
    var end = extended && extended.isConnected ? extended : anchor;
    var next = boxes[Math.max(0, Math.min(boxes.length - 1, boxes.indexOf(end) + step))];
    if (readGaps(gapsBetween(end, next), function () { extend(step); })) return true;
    extended = next;
    tickRange(anchor, extended, false);
    var row = extended.closest('li').querySelector('a.ligne');
    if (row) {
      row.focus({ preventScroll: true });
      row.scrollIntoView({ block: 'nearest' });
    }
    updateSelection();
    return true;
  }
  // The list's filter and search go in the body, never in the address: a proxy's access log keeps
  // addresses, and a search says what one looks for.
  function withList(values) {
    var q = new URLSearchParams(location.search);
    ['f', 'r'].forEach(function (k) { if (q.get(k)) values[k] = q.get(k); });
    return values;
  }
  function act(ids, folder, values) {
    if (!window.htmx || !ids) return null;
    values.liste = '1';
    return window.htmx.ajax('POST', prefix + '/d/' + encodeURIComponent(folder) + '/m/' + ids + '/action',
      { target: '#lecture', swap: 'innerHTML', source: document.body, values: withList(values) });
  }
  var prefix = document.body.dataset.prefixe || '';
  document.addEventListener('htmx:afterSettle', updateSelection);

  // An action sends back the whole list and column. Replacing them would repaint every
  // row, and everything that appears only on hover would blink: we touch only what changes.
  function attributesHtmx(n) {
    return Array.prototype.filter.call(n.attributes, function (a) { return a.name.indexOf('hx-') === 0; })
      .map(function (a) { return a.name + '=' + a.value; }).join('\n');
  }
  // htmx reads its attributes only once: an element whose attributes change must be redone.
  function reconcilable(a, b) {
    if (a.nodeType !== b.nodeType || a.nodeName !== b.nodeName) return false;
    // A blank of the list's window is not a row to update: a list read again gives its own pages, and the blank goes.
    if (a.nodeType === 1 && a.classList.contains('trou')) return false;
    return a.nodeType !== 1 || (a.id === b.id && attributesHtmx(a) === attributesHtmx(b));
  }
  function nodeKey(n) { return n.nodeType === 1 ? n.outerHTML : '#' + n.nodeValue; }
  function reconcileAttributes(a, b) {
    // aria-expanded belongs to the browser: the collapsing of sections is not known to the server.
    Array.prototype.slice.call(b.attributes).forEach(function (x) {
      if (x.name !== 'aria-expanded' && a.getAttribute(x.name) !== x.value) a.setAttribute(x.name, x.value);
    });
    Array.prototype.slice.call(a.attributes).forEach(function (x) {
      if (x.name !== 'aria-expanded' && !b.hasAttribute(x.name)) a.removeAttribute(x.name);
    });
  }
  function reconcile(a, b) {
    if (a.nodeType !== 1) { if (a.nodeValue !== b.nodeValue) a.nodeValue = b.nodeValue; return; }
    if (a.isEqualNode(b)) return;
    reconcileAttributes(a, b);
    // What has not changed keeps its place, even shifted by a row gone or arrived.
    var free = new Map();
    Array.prototype.forEach.call(a.childNodes, function (n) {
      var lookupKey = nodeKey(n);
      if (!free.has(lookupKey)) free.set(lookupKey, []);
      free.get(lookupKey).push(n);
    });
    var plan = Array.prototype.map.call(b.childNodes, function (n) {
      var l = free.get(nodeKey(n));
      return { recu: n, garde: l && l.length ? l.shift() : null };
    });
    var leftovers = Array.prototype.filter.call(a.childNodes, function (n) {
      var l = free.get(nodeKey(n));
      return l && l.indexOf(n) >= 0;
    });
    plan.forEach(function (p) {
      if (p.garde) return;
      var i = leftovers.findIndex(function (n) { return reconcilable(n, p.recu); });
      if (i >= 0) { p.garde = leftovers.splice(i, 1)[0]; p.modifie = true; }
    });
    leftovers.forEach(function (n) {
      // A blank that goes is not watched any more: a detached element never crosses, so nothing else lets it go.
      if (windowWatch && n.classList && n.classList.contains('trou')) windowWatch.io.unobserve(n);
      n.parentNode.removeChild(n);
    });
    var cursor = a.firstChild;
    plan.forEach(function (p) {
      var n = p.garde || p.recu;
      if (n === cursor) cursor = cursor.nextSibling; else a.insertBefore(n, cursor);
      if (p.modifie) reconcile(n, p.recu);
      else if (!p.garde && n.nodeType === 1 && window.htmx) window.htmx.process(n);
    });
  }
  document.addEventListener('htmx:oobBeforeSwap', function (e) {
    var target = e.detail.target;
    if (!target || ['lignes', 'lateral', 'filtres'].indexOf(target.id) < 0) return;
    var received = e.detail.fragment;
    if (received.nodeType === 11) received = received.firstElementChild; // outerHTML: the element itself
    if (!received) return;
    // The keyboard focus is in the list, or a deletion is being answered: the row that had it may
    // be the one that goes.
    var focused = document.activeElement;
    var heldFocus = target.id === 'lignes' && (deletionInProgress || !!(focused && focused.closest && focused.closest('#lignes')));
    reconcile(target, received);
    // Like a replacement: an action empties the selection, and the batch bar follows. The list was
    // asked from an earlier row: the highlight stays on the one the keys have reached since.
    if (target.id === 'lignes') {
      target.querySelectorAll('[data-coche]').forEach(function (c) { c.checked = false; });
      var reached = markedRow && rows().filter(function (x) { return rowKey(x) === markedRow; })[0];
      if (reached && !reached.classList.contains('sel')) mark(reached);
      // Its row gone, the focus fell to the page: it goes back to the list, on the marked row.
      var now = document.activeElement;
      var marked = target.querySelector('a.ligne.sel');
      if (heldFocus && marked && (!now || now === document.body || !now.isConnected)) marked.focus({ preventScroll: true });
    }
    e.detail.shouldSwap = false;
  });
  // What is open travels with each action: a selection must not close the reading.
  document.addEventListener('htmx:configRequest', function (e) {
    if (!/\/action(\?|$)/.test(e.detail.path)) return;
    var f = document.querySelector('#lecture .fil');
    if (f) e.detail.parameters.ouverte = f.dataset.conv;
    // A search's rows come from several folders: each one's goes with it, the server acting on each
    // folder as from its own list. Whatever sends it: the batch bar, a key, the palette, a drop.
    var searched = /\/d\/recherche\/m\/([^/?]+)\/action(\?|$)/.exec(e.detail.path);
    if (searched && !e.detail.parameters.dossiers) {
      e.detail.parameters.dossiers = decodeURIComponent(searched[1]).split(',').map(function (x) {
        var row = document.querySelector('#lignes a.ligne[data-conv="' + CSS.escape(x) + '"]');
        return row ? row.dataset.dossierConv : '';
      }).join(',');
    }
    var l = document.querySelector('.liste');
    if (l && l.dataset.requete) e.detail.parameters.r = l.dataset.requete;
    if (direction) e.detail.parameters.sens = direction;
  });

  // « Enregistré » holds for that moment: neither an F5 nor going back must say it again.
  if (document.body.classList.contains('page-reglages') && /[?&]ok=/.test(location.search)) {
    history.replaceState(null, '', location.pathname + location.hash);
  }

  // A deletion with no way back asks for a second click on the same button.
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-confirme]');
    if (!b || b.dataset.arme) return;
    e.preventDefault();
    var before = b.innerHTML;
    b.dataset.arme = '1';
    b.classList.add('arme');
    b.textContent = b.dataset.confirme;
    setTimeout(function () { delete b.dataset.arme; b.classList.remove('arme'); b.innerHTML = before; }, 4000);
  });

  // Always for this sender: the message's images are displayed immediately.
  document.addEventListener('htmx:afterRequest', function (e) {
    if (!e.detail.successful || !e.target.matches || !e.target.matches('[data-confiance]')) return;
    var link = e.target.closest('.bandeau').querySelector('[data-images]');
    if (link) link.click();
  });

  // The list groups mail by conversation or by message (data-par): the words and their agreement
  // follow. Each participle is given whole, singular and plural, feminine then masculine.
  function byMessage() { var l = document.querySelector('.liste'); return !!l && l.dataset.par === 'message'; }
  function some(n) {
    return byMessage() ? Nf(n, '%d message', '%d messages') : Nf(n, '%d conversation', '%d conversations');
  }
  function selected(n) {
    return byMessage() ? Nf(n, '%d message selected', '%d messages selected') : Nf(n, '%d conversation selected', '%d conversations selected');
  }
  // « Conversation archivée. », « 3 messages archivés. »: each sentence is whole, for the noun and the number, so that
  // the words agree in every language.
  function done(n, op) {
    var m = byMessage();
    switch (op) {
      case 'archive':
        return m ? Nf(n, 'Message archived.', '%d messages archived.') : Nf(n, 'Conversation archived.', '%d conversations archived.');
      case 'trash':
        return m ? Nf(n, 'Message deleted.', '%d messages deleted.') : Nf(n, 'Conversation deleted.', '%d conversations deleted.');
      case 'destroy':
        return m ? Nf(n, 'Message deleted permanently.', '%d messages deleted permanently.') : Nf(n, 'Conversation deleted permanently.', '%d conversations deleted permanently.');
      case 'spam':
        return m ? Nf(n, 'Message marked as junk.', '%d messages marked as junk.') : Nf(n, 'Conversation marked as junk.', '%d conversations marked as junk.');
      case '!spam':
        return m ? Nf(n, 'Message moved back to the inbox.', '%d messages moved back to the inbox.') : Nf(n, 'Conversation moved back to the inbox.', '%d conversations moved back to the inbox.');
      case 'move':
        return m ? Nf(n, 'Message moved.', '%d messages moved.') : Nf(n, 'Conversation moved.', '%d conversations moved.');
      default: // corbeille
        return m ? Nf(n, 'Message moved to the trash.', '%d messages moved to the trash.') : Nf(n, 'Conversation moved to the trash.', '%d conversations moved to the trash.');
    }
  }
  // Undo: what left the folder returns to it.
  document.addEventListener('detruit', function (e) {
    announce(done(e.detail.n, 'destroy') + (e.detail.corbeille ? ' ' + done(e.detail.corbeille, 'corbeille') : ''));
  });
  document.addEventListener('annuler', function (e) {
    var d = e.detail;
    var n = d.ids.split(',').length;
    // The event precedes the screen update: what is open is still the conversation.
    var f = document.querySelector('#lecture .fil');
    var opened = f && f.dataset.conv === d.ids;
    announce(done(n, d.op), T('Undo'), function () {
      var values = { op: 'restaurer', cible: d.dossier };
      if (d.dossiers) values.dossiers = d.dossiers; // from a search: each back to its own folder
      if (opened) values.rouvrir = '1';
      act(d.ids, d.dossier, values);
    });
  });
  // A share's mail goes to its owner's trash, or junk: nothing is offered to undo, and it is said.
  document.addEventListener('sansretour', function (e) {
    var d = e.detail;
    announce(done(d.n, d.op) + ' ' + (d.op === 'trash' ? T('No undo: what comes from a share goes to the trash of its owner.') : T('No undo: what comes from a share goes to the junk of its owner.')), '', null, 9000);
  });

  // Dragging one or several conversations onto a folder, a label, or Suivis.
  var TYPE_SWIPE = 'application/x-front-conversations';
  var TYPE_ONE = 'application/x-front-une-conversation';
  // The browser would drag a copy of the whole row, which hides the target: a small see-through label
  // beside the pointer takes its place.
  window.frontDragGhost = function (e, text) {
    var ghost = document.createElement('div');
    ghost.className = 'fantome';
    ghost.textContent = text;
    document.body.appendChild(ghost);
    e.dataTransfer.setDragImage(ghost, -14, -8);
    setTimeout(function () { ghost.remove(); }, 0);
  };
  document.addEventListener('dragstart', function (e) {
    var a = e.target.closest && e.target.closest('[data-conv]');
    if (!a) return;
    var picked = selection();
    var ids = picked.indexOf(a.dataset.conv) >= 0 ? picked : [a.dataset.conv];
    e.dataTransfer.setData(TYPE_SWIPE, ids.join(','));
    // One mail alone may also go on a day of the small calendar (below): its type says so while
    // it is dragged, when the data cannot be read yet.
    if (ids.length === 1) e.dataTransfer.setData(TYPE_ONE, ids[0]);
    e.dataTransfer.effectAllowed = 'copyMove';
    var subject = a.querySelector('.objet');
    window.frontDragGhost(e, ids.length > 1 ? some(ids.length) : subject ? subject.textContent : some(1));
  });
  function uploadOf(e) { return e.target.closest && e.target.closest('[data-depot], [data-depot-tag]'); }
  document.addEventListener('dragover', function (e) {
    var d = uploadOf(e);
    if (!d || Array.prototype.indexOf.call(e.dataTransfer.types, TYPE_SWIPE) < 0) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    d.classList.add('survol');
  });
  document.addEventListener('dragleave', function (e) { var d = uploadOf(e); if (d) d.classList.remove('survol'); });
  document.addEventListener('drop', function (e) {
    var d = uploadOf(e);
    if (!d) return;
    var ids = e.dataTransfer.getData(TYPE_SWIPE);
    d.classList.remove('survol');
    if (!ids) return;
    e.preventDefault();
    var folder = document.querySelector('.liste').dataset.dossier;
    if (d.dataset.depotTag) act(ids, folder, { op: 'tag', cible: d.dataset.depotTag });
    else if (d.dataset.depot === 'flag') act(ids, folder, { op: 'flag' });
    else act(ids, folder, { op: 'move', cible: d.dataset.depot });
  });

  // The small calendar of Courrier: a mail dropped on a day opens a new event at that date, filled
  // from it; with Shift, a task due that day. One mail at a time, as Classic's mini calendar
  // (ZmCalViewController._miniCalDropTargetListener), which also starts the event at the current
  // time, rounded up to the half hour. Nothing is written before the form is sent.
  function miniDayOf(e) {
    var d = e.target.closest && e.target.closest('.mini-courrier [data-jour]');
    return d && Array.prototype.indexOf.call(e.dataTransfer.types, TYPE_ONE) >= 0 ? d : null;
  }
  document.addEventListener('dragover', function (e) {
    var d = miniDayOf(e);
    if (!d) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'copy';
    d.classList.add('survol');
  });
  document.addEventListener('dragleave', function (e) {
    var d = e.target.closest && e.target.closest('.mini-courrier [data-jour]');
    if (d) d.classList.remove('survol');
  });
  document.addEventListener('drop', function (e) {
    var d = miniDayOf(e);
    if (!d) return;
    e.preventDefault();
    d.classList.remove('survol');
    var conv = e.dataTransfer.getData(TYPE_ONE);
    var list = document.querySelector('.liste');
    if (!conv || !list) return;
    var q = new URLSearchParams({ fil: list.dataset.dossier || '', conv: conv });
    if (e.shiftKey && d.closest('.mini-courrier').dataset.tache) { // no task where the source holds none: Shift is an appointment too
      q.set('echeance', d.dataset.jour);
      location.href = d.closest('.mini-courrier').dataset.tache + '?' + q;
      return;
    }
    var now = new Date();
    var m = Math.min(Math.ceil((now.getHours() * 60 + now.getMinutes()) / 30) * 30, 23 * 60 + 30);
    var two = function (n) { return (n < 10 ? '0' : '') + n; };
    q.set('d', d.dataset.jour);
    q.set('debut', d.dataset.jour + 'T' + two(Math.floor(m / 60)) + ':' + two(m % 60));
    location.href = prefix + '/agenda?' + q;
  });

  // Dragging a personal folder onto another, onto Boîte de réception or Envoyés, or onto the
  // « Dossiers » title for the root. The server checks the place, and says why it refuses.
  var TYPE_FOLDER = 'application/x-front-dossier';
  var draggedFolder = '';
  document.addEventListener('dragstart', function (e) {
    var f = e.target.closest && e.target.closest('[data-dossier-mobile]');
    if (!f) return;
    draggedFolder = f.dataset.dossierMobile;
    e.dataTransfer.setData(TYPE_FOLDER, draggedFolder);
    e.dataTransfer.effectAllowed = 'move';
    var name = f.querySelector('.nom');
    window.frontDragGhost(e, name ? name.textContent : '');
  });
  document.addEventListener('dragend', function () { draggedFolder = ''; });
  function placeOf(e) {
    if (Array.prototype.indexOf.call(e.dataTransfer.types, TYPE_FOLDER) < 0) return null;
    var d = e.target.closest && e.target.closest('[data-depot], [data-depot-racine]');
    if (!d || (d.dataset.depot !== undefined && (d.dataset.depot === draggedFolder || ['inbox', 'sent', 'folder'].indexOf(d.dataset.dossier) < 0))) return null;
    return d;
  }
  document.addEventListener('dragover', function (e) {
    var d = placeOf(e);
    if (!d) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    d.classList.add('survol');
  });
  document.addEventListener('dragleave', function (e) {
    var d = e.target.closest && e.target.closest('[data-depot-racine]');
    if (d) d.classList.remove('survol');
  });
  document.addEventListener('drop', function (e) {
    var d = placeOf(e);
    if (!d) return;
    e.preventDefault();
    d.classList.remove('survol');
    var id = e.dataTransfer.getData(TYPE_FOLDER);
    if (!id || !window.htmx) return;
    window.htmx.ajax('POST', prefix + '/dossiers/' + encodeURIComponent(id) + '/deplacer',
      { source: document.body, swap: 'none', values: { vers: d.dataset.depot !== undefined ? d.dataset.depot : 'racine' } });
  });

  // Dragging a record of the list (one, or the selection it belongs to) onto an address book of the column: the move of the menu
  // « Move to another address book », which the server judges (the directory, a book that is read-only, a share). Onto the trash it is the trash.
  var TYPE_CARDS = 'application/x-front-fiches';
  document.addEventListener('dragstart', function (e) {
    var a = e.target.closest && e.target.closest('.liste[data-fiches] [data-fiche]');
    if (!a) return;
    var picked = selection();
    var ids = picked.indexOf(a.dataset.fiche) >= 0 ? picked : [a.dataset.fiche];
    e.dataTransfer.setData(TYPE_CARDS, ids.join(','));
    e.dataTransfer.effectAllowed = 'move';
    var name = a.querySelector('.de');
    window.frontDragGhost(e, ids.length > 1 ? Nf(ids.length, '%d card', '%d cards') : name ? name.textContent : '');
  });
  function bookOf(e) {
    if (Array.prototype.indexOf.call(e.dataTransfer.types, TYPE_CARDS) < 0) return null;
    return e.target.closest && e.target.closest('[data-depot-carnet]');
  }
  document.addEventListener('dragover', function (e) {
    var d = bookOf(e);
    if (!d) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    d.classList.add('survol');
  });
  document.addEventListener('dragleave', function (e) {
    var d = e.target.closest && e.target.closest('[data-depot-carnet]');
    if (d) d.classList.remove('survol');
  });
  document.addEventListener('drop', function (e) {
    var d = bookOf(e);
    if (!d) return;
    e.preventDefault();
    d.classList.remove('survol');
    var list = document.querySelector('.liste[data-fiches]');
    var ids = e.dataTransfer.getData(TYPE_CARDS);
    if (!list || !ids || !window.htmx) return;
    var url = list.dataset.fiches + '/f/' + ids.split(',').map(encodeURIComponent).join(',') + '/action';
    var book = d.dataset.depotCarnet;
    window.htmx.ajax('POST', url, { swap: 'none', source: document.body,
      values: book === '3' ? { op: 'trash' } : { op: 'move', cible: book } });
  });

  // A record's lists: « Ajouter » copies the last row, emptied; × takes a row away, or empties the
  // only one. An empty row is not saved.
  document.addEventListener('click', function (e) {
    var add = e.target.closest && e.target.closest('[data-ajouter-champ]');
    if (add) {
      var rows = add.parentNode.querySelectorAll('.champ-ligne');
      var row = rows[rows.length - 1].cloneNode(true);
      row.querySelectorAll('input, textarea').forEach(function (f) {
        f.value = '';
        if (f.name === 'date-valeur') { f.type = 'date'; f.removeAttribute('title'); f.setAttribute('aria-label', 'Date'); }
      });
      add.parentNode.insertBefore(row, add);
      var first = row.querySelector('input, textarea');
      if (first) first.focus();
      return;
    }
    var remove = e.target.closest && e.target.closest('[data-retirer-champ]');
    if (!remove) return;
    var line = remove.closest('.champ-ligne');
    if (line.parentNode.querySelectorAll('.champ-ligne').length > 1) line.remove();
    else line.querySelectorAll('input, textarea').forEach(function (f) { f.value = ''; });
  });

  // A record's files, an event's or a task's: each one chosen goes to the server at once, as the
  // composer's do, and joins the list data-joindre names, ticked; saving waits for the last.
  var uploadsPending = 0;
  document.addEventListener('change', function (e) {
    var input = e.target;
    if (!input.matches || !input.matches('input[type="file"][data-joindre]') || !input.files.length) return;
    var list = document.getElementById(input.dataset.joindre);
    var submits = input.form.querySelectorAll('[type="submit"]');
    var hold = function (on) { submits.forEach(function (b) { b.disabled = on; }); };
    Array.prototype.forEach.call(input.files, function (file) {
      var li = document.createElement('li');
      li.className = 'secondaire';
      li.textContent = Tf('%s: sending…', file.name);
      list.appendChild(li);
      uploadsPending++;
      hold(true);
      // The name in a header: an address goes to a proxy's access log.
      fetch(prefix + '/redaction/joindre', { method: 'POST', body: file,
        headers: { 'X-CSRF-Token': document.body.dataset.csrf, 'Content-Type': file.type || 'application/octet-stream', 'X-File-Name': encodeURIComponent(file.name) } })
        .then(function (r) {
          if (!r.ok) throw new Error(r.status === 413 ? T('too large') : T('refused by the server'));
          return r.json();
        })
        .then(function (d) {
          var label = document.createElement('label');
          label.className = 'ligne-case';
          var box = document.createElement('input');
          box.type = 'checkbox';
          box.name = 'pj';
          box.value = d.aid + '|' + file.name;
          box.checked = true;
          var name = document.createElement('span');
          name.textContent = file.name;
          label.append(box, ' ', name);
          li.className = '';
          li.textContent = '';
          li.appendChild(label);
        })
        .catch(function (err) {
          var why = err.name === 'Error' ? err.message : T('cannot connect'); // ours, or the network's
          li.textContent = Tf('%s: %s.', file.name, why);
          announce(Tf('The file %s could not be attached: %s.', file.name, why));
        })
        .finally(function () {
          if (--uploadsPending === 0) hold(false);
        });
    });
    input.value = '';
  });

  // A silent reply carries no note: the field goes grey while the box is ticked.
  document.addEventListener('change', function (e) {
    var silent = e.target.closest && e.target.closest('[data-silence]');
    if (!silent) return;
    var note = silent.closest('.reponse-mot').querySelector('textarea');
    if (note) note.disabled = silent.checked;
  });

  // The order of the list: the choice is kept for the folder, and the page comes back in that
  // order, the open conversation still open.
  document.addEventListener('change', function (e) {
    var f = e.target.closest && e.target.closest('form[data-tri]');
    if (!f) return;
    f.querySelector('[name="retour"]').value = location.pathname + location.search;
    f.submit();
  });

  // The menus of a search's filters: one open at a time, closed by a click elsewhere or Échap,
  // which gives the focus back to its chip.
  function closeFilterMenus(but) {
    document.querySelectorAll('details[data-menu-filtre][open]').forEach(function (d) { if (d !== but) d.open = false; });
  }
  document.addEventListener('toggle', function (e) {
    if (e.target.matches && e.target.matches('details[data-menu-filtre]') && e.target.open) closeFilterMenus(e.target);
  }, true);
  document.addEventListener('click', function (e) {
    if (!(e.target.closest && e.target.closest('details[data-menu-filtre]'))) closeFilterMenus();
  });
  document.addEventListener('keydown', function (e) {
    var open = e.key === 'Escape' && document.querySelector('details[data-menu-filtre][open]');
    if (!open) return;
    open.open = false;
    open.querySelector('summary').focus();
  });

  // The time zone: offer this device's, when the list has it and the account has another.
  (function () {
    var select = document.getElementById('fuseau-choix');
    var zone = '';
    try { zone = Intl.DateTimeFormat().resolvedOptions().timeZone || ''; } catch (e) { return; }
    if (!select || !zone || select.value === zone) return;
    var option = Array.prototype.find.call(select.options, function (o) { return o.value === zone; });
    if (!option) return;
    var b = document.querySelector('[data-fuseau-appareil]');
    b.textContent = Tf('Take the one of this device: %s', option.textContent);
    b.parentElement.hidden = false;
    // Taken, the line stays where it is, so that Enregistrer does not move under the pointer.
    b.addEventListener('click', function () {
      select.value = zone;
      b.disabled = true;
      b.textContent = T('The one of this device is chosen: save to keep it.');
    });
  })();

  // Settings kept in this browser: theme and density.
  document.querySelectorAll('[data-reglage]').forEach(function (c) {
    var lookupKey = 'front.' + c.dataset.reglage;
    var v = '';
    try { v = localStorage.getItem(lookupKey) || ''; } catch (e) { /* idem */ }
    c.checked = c.value === v;
    c.addEventListener('change', function () {
      try { if (c.value) localStorage.setItem(lookupKey, c.value); else localStorage.removeItem(lookupKey); } catch (e) { /* idem */ }
      var attr = c.dataset.reglage;
      if (c.value) root.dataset[attr] = c.value; else delete root.dataset[attr];
      if (attr === 'theme') rememberTheme(c.value);
    });
  });

  // A message's other actions: send again, forward as attachment, redirect. One menu open at a
  // time; a choice, a click elsewhere or Escape closes it.
  function closeMessageMenus(except) {
    document.querySelectorAll('[data-action="plus-msg"][aria-expanded="true"]').forEach(function (b) {
      if (b === except) return;
      b.setAttribute('aria-expanded', 'false');
      b.nextElementSibling.hidden = true;
    });
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-action="plus-msg"]');
    closeMessageMenus(b);
    if (!b) return;
    var open = b.getAttribute('aria-expanded') !== 'true';
    b.setAttribute('aria-expanded', String(open));
    b.nextElementSibling.hidden = !open;
    if (open) b.nextElementSibling.querySelector('a, button').focus();
  });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    var b = document.querySelector('[data-action="plus-msg"][aria-expanded="true"]');
    if (!b) return;
    closeMessageMenus();
    b.focus();
  });

  // « Nouveau » in Files: a menu of the kinds of file, a line each. Opened, the focus is on its first
  // line; the arrows move among them, Home and End to the ends, Enter chooses, Escape closes it and
  // gives the focus back to the button, Tab closes it and goes on from the button, a click elsewhere
  // closes it. Its keys stop there: the
  // list's own (↓, ↑) do not run behind it.
  function createMenuOf(b) { return document.getElementById(b.getAttribute('aria-controls')); }
  function createMenuSet(b, open, focus) {
    var list = createMenuOf(b);
    if (!list) return;
    b.setAttribute('aria-expanded', String(open));
    list.hidden = !open;
    var lines = list.querySelectorAll('[role="menuitem"]');
    if (open && lines.length) lines[focus === 'last' ? lines.length - 1 : 0].focus();
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-action="fichiers-creer"]');
    document.querySelectorAll('[data-action="fichiers-creer"][aria-expanded="true"]').forEach(function (o) {
      if (o !== b) createMenuSet(o, false);
    });
    if (b) createMenuSet(b, b.getAttribute('aria-expanded') !== 'true');
  });
  document.addEventListener('keydown', function (e) {
    var t = e.target;
    var b = t.closest && t.closest('[data-action="fichiers-creer"]');
    if (b && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      e.preventDefault();
      e.stopPropagation();
      createMenuSet(b, true, e.key === 'ArrowUp' ? 'last' : 'first');
      return;
    }
    var list = t.closest && t.closest('.creer-liste');
    if (!list) return;
    var button = document.querySelector('[data-action="fichiers-creer"][aria-controls="' + list.id + '"]');
    var lines = Array.prototype.slice.call(list.querySelectorAll('[role="menuitem"]'));
    var i = lines.indexOf(t);
    var to = { ArrowDown: (i + 1) % lines.length, ArrowUp: (i - 1 + lines.length) % lines.length, Home: 0, End: lines.length - 1 }[e.key];
    if (to !== undefined) {
      e.preventDefault();
      e.stopPropagation();
      lines[to].focus();
    } else if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      createMenuSet(button, false);
      button.focus();
    } else if (e.key === 'Tab') {
      // The focus goes back to the button first: Tab then moves on from it, not from a hidden line.
      createMenuSet(button, false);
      button.focus();
    }
  }, true);

  // Redirect (Classic's « Rediriger »): the message goes again as it is, its sender kept. Two
  // steps: the addresses, then a confirmation that names them; only then does it leave.
  var redirectBox = document.getElementById('rediriger');
  if (redirectBox) {
    var redirectForm = redirectBox.querySelector('form'), redirectTo = redirectBox.querySelector('[name="a"]');
    var redirectError = redirectBox.querySelector('.erreur'), redirectAbout = '', redirectList = [];
    var redirectStep = function (two) {
      redirectBox.querySelector('.rediriger-saisie').hidden = two;
      redirectBox.querySelector('.rediriger-confirmation').hidden = !two;
    };
    var redirectRefuse = function (text) {
      redirectError.textContent = text;
      redirectError.hidden = false;
      redirectStep(false);
      redirectTo.focus();
    };
    // The addresses, read as the server reads them: separated by commas, semicolons or rows.
    var redirectRead = function (v) {
      var out = [];
      var parts = v.split(/[,;\n\r]+/);
      for (var i = 0; i < parts.length; i++) {
        var p = parts[i].trim();
        if (!p) continue;
        var m = /<([^<>\s]+)>\s*$/.exec(p);
        var a = m ? m[1] : p;
        if (!/^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/.test(a)) return { error: Tf('Unreadable address: %s', p) };
        out.push(p);
      }
      if (!out.length) return { error: T('Give at least one address.') };
      if (out.length > 20) return { error: T('Twenty addresses at most.') };
      return { list: out };
    };
    document.addEventListener('click', function (e) {
      var b = e.target.closest && e.target.closest('[data-rediriger]');
      if (!b) return;
      if (b.dataset.rediriger === 'retour') { redirectStep(false); redirectTo.focus(); return; }
      closeMessageMenus();
      redirectForm.action = b.dataset.rediriger;
      redirectAbout = Tf('"%s", from %s', b.dataset.objet, b.dataset.de);
      redirectBox.querySelector('#rediriger-objet').textContent = redirectAbout;
      redirectTo.value = '';
      redirectError.hidden = true;
      redirectStep(false);
      redirectBox.showModal();
      redirectTo.focus();
    });
    redirectForm.addEventListener('submit', function (e) {
      e.preventDefault();
      if (!e.submitter || e.submitter.value !== 'rediriger' || redirectBox.querySelector('.rediriger-confirmation').hidden) {
        var read = redirectRead(redirectTo.value);
        if (read.error) { redirectRefuse(read.error); return; }
        redirectList = read.list;
        redirectError.hidden = true;
        redirectBox.querySelector('#rediriger-resume').textContent = Tf('Redirect %s, as it is, to:', redirectAbout);
        var ul = redirectBox.querySelector('#rediriger-liste');
        ul.textContent = '';
        redirectList.forEach(function (a) { var li = document.createElement('li'); li.textContent = a; ul.append(li); });
        redirectStep(true);
        redirectBox.querySelector('[data-rediriger="retour"]').focus(); // two ↵ in a row do not send it
        return;
      }
      var data = new FormData(redirectForm);
      data.set('confirme', '1');
      fetch(redirectForm.action, { method: 'POST', body: data, credentials: 'same-origin' }).then(function (r) {
        if (r.status === 204) {
          redirectBox.close();
          announce(Tf('Message redirected to %s.', redirectList.join(', ')));
          return;
        }
        return r.text().then(function (t) { redirectRefuse(r.status === 422 && t.trim() ? t.trim() : T('The message could not be redirected.')); });
      }).catch(function () { redirectRefuse(T('Cannot connect. Try again.')); });
    });
  }

  // Read after a delay (zimbraPrefMarkMsgRead), or at once (0) once the reading shows: the open
  // conversation becomes read once it has stayed open that long. Leaving it, by the list, the keyboard or another page, stops the count:
  // it stays unread, as in Classic. The mark goes as the U button's, discreetly: the reading
  // pane is not sent again.
  var readTimer = null, readConv = null;
  function countRead() {
    var fil = document.querySelector('#lecture .fil[data-lire-apres]');
    var conv = fil ? fil.dataset.conv : null;
    if (conv === readConv) return; // the same one: a discreet update of the list, or its own mark
    clearTimeout(readTimer);
    readConv = conv;
    if (!fil) return;
    var wait = Number(fil.dataset.lireApres) * 1000;
    if (conv === keyOpened) wait = Math.max(wait, 300);
    readTimer = setTimeout(function () {
      var still = document.querySelector('#lecture .fil[data-conv="' + CSS.escape(conv) + '"]');
      var b = document.getElementById('bouton-lu');
      if (!still || !b || b.dataset.nonlu !== '1') return;
      window.htmx.ajax('POST', b.getAttribute('hx-post'), { source: b, values: { op: 'read', auto: '1' }, target: '#lecture' });
    }, wait);
  }
  document.body.addEventListener('htmx:afterSettle', countRead);
  countRead();
  // That mark done (front:lu): the server read nothing again. The row loses its bold and its dot,
  // its folder's counter the unread messages the reading had there (data-nonlus). The list and the
  // counters catch up at the next poll.
  document.addEventListener('front:lu', function (e) {
    var d = e.detail || {};
    if (!d.conv) return;
    var row = document.querySelector('#lignes a[data-conv="' + CSS.escape(d.conv) + '"]');
    if (row) {
      row.classList.remove('nonlu');
      var dot = row.querySelector('.point');
      if (dot) {
        var said = dot.nextElementSibling;
        if (said && said.classList.contains('masque')) said.remove();
        dot.remove();
      }
    }
    var fil = document.querySelector('#lecture .fil[data-conv="' + CSS.escape(d.conv) + '"]');
    var n = fil ? Number(fil.dataset.nonlus) || 0 : 0;
    var count = n > 0 && d.dossier ? document.querySelector('#lateral a[data-depot="' + CSS.escape(d.dossier) + '"] .compte') : null;
    if (count) {
      var left = (parseInt(count.firstChild.textContent, 10) || 0) - n;
      if (left > 0) count.firstChild.textContent = String(left);
      else count.remove();
    }
    if (fil) fil.dataset.nonlus = '0';
  });

  // A long list is a window. Each page the list asks for (« Afficher la suite ») adds its rows, and
  // nothing took them away: a folder of two thousand conversations kept fifty thousand nodes in the tab.
  // Past KEEP rows, a page that has gone two screens away, above or below, is replaced by a blank of the
  // same height, and read again when the reader comes back within a screen and a half of it. What the
  // reader holds is never taken away: the open conversation, a checked row, the focus.
  var KEEP = 300, FAR = 2, NEAR = 1.5;
  var windowTimer = 0, windowWatch = null;
  function listScroller(list) {
    for (var p = list; p; p = p.parentElement) {
      var o = getComputedStyle(p).overflowY;
      if (o === 'auto' || o === 'scroll') return p;
    }
    return null;
  }
  function listView(sc) {
    var r = sc ? sc.getBoundingClientRect() : { top: 0, bottom: window.innerHeight };
    return { top: r.top, bottom: r.bottom, height: Math.max(1, r.bottom - r.top) };
  }
  // The pages of the list, each as the run of its rows (data-debut is the rank of its first row).
  function listPages(list) {
    var pages = [], last = null;
    for (var li = list.firstElementChild; li; li = li.nextElementSibling) {
      if (li.dataset.debut === undefined || li.classList.contains('trou')) { last = null; continue; }
      if (last && last.debut === li.dataset.debut) last.rows.push(li);
      else pages.push(last = { debut: li.dataset.debut, rows: [li] });
    }
    return pages;
  }
  function keepsHold(rows) {
    return rows.some(function (li) {
      return li.querySelector('.coche:checked, [aria-current="true"]') || li.contains(document.activeElement);
    });
  }
  function trimList() {
    var list = document.getElementById('lignes');
    if (!list || !window.IntersectionObserver) return;
    var pages = listPages(list);
    var count = pages.reduce(function (n, p) { return n + p.rows.length; }, 0);
    if (count <= KEEP || selection().length) return;
    var sc = listScroller(list), v = listView(sc);
    var lo = v.top - FAR * v.height, hi = v.bottom + FAR * v.height;
    pages.forEach(function (p) {
      var first = p.rows[0], last = p.rows[p.rows.length - 1];
      var top = first.getBoundingClientRect().top, after = last.nextElementSibling;
      var bottom = after ? after.getBoundingClientRect().top : last.getBoundingClientRect().bottom;
      if (count - p.rows.length < KEEP / 2 || (bottom > lo && top < hi) || keepsHold(p.rows)) return;
      var gap = document.createElement('li');
      gap.className = 'trou';
      gap.dataset.debut = p.debut;
      gap.setAttribute('aria-hidden', 'true');
      gap.style.height = Math.max(0, bottom - top) + 'px';
      list.insertBefore(gap, first);
      p.rows.forEach(function (li) { li.remove(); });
      count -= p.rows.length;
      watchGap(list, sc, gap);
    });
  }
  function watchGap(list, sc, gap) {
    if (!windowWatch || windowWatch.list !== list) {
      if (windowWatch) windowWatch.io.disconnect();
      var v = listView(sc);
      windowWatch = { list: list, io: new IntersectionObserver(function (entries) {
        entries.forEach(function (e) {
          if (!e.isIntersecting) return;
          // A defence: what is no longer a blank in the page is no longer watched.
          if (e.target.isConnected && e.target.classList.contains('trou')) readPage(e.target);
          else if (windowWatch) windowWatch.io.unobserve(e.target);
        });
      }, { root: sc, rootMargin: Math.round(NEAR * v.height) + 'px 0px' }) };
    }
    windowWatch.io.observe(gap);
  }
  // readPage reads a blank again; the promise says whether it did. A page that fails is tried again, a few
  // times, a few seconds later: a blank has no link, and it would stay empty for good otherwise.
  var gapReads = new WeakMap();
  function readPage(gap) {
    var list = document.getElementById('lignes'), box = document.querySelector('.liste');
    if (!list || !box || !gap.isConnected || !gap.classList.contains('trou')) return Promise.resolve(false);
    if (gapReads.has(gap)) return gapReads.get(gap);
    var q = new URLSearchParams(location.search);
    var u = prefix + '/d/' + encodeURIComponent(box.dataset.dossier) + '/plus?debut=' + encodeURIComponent(gap.dataset.debut);
    if (q.get('f')) u += '&f=' + encodeURIComponent(q.get('f'));
    var read = fetch(u, { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      return r.ok && !r.redirected ? r.text() : '';
    }).then(function (html) {
      if (!html || !gap.isConnected) throw new Error('page');
      var t = document.createElement('template');
      t.innerHTML = html;
      var more = t.content.querySelector('li.plus');
      if (more) more.remove();
      var rows = Array.prototype.slice.call(t.content.children);
      if (windowWatch) windowWatch.io.unobserve(gap);
      list.replaceChild(t.content, gap);
      if (window.htmx) rows.forEach(function (li) { window.htmx.process(li); });
      return true;
    }).catch(function () {
      gapReads.delete(gap);
      var tries = Number(gap.dataset.essais || 0) + 1;
      gap.dataset.essais = String(tries);
      if (tries < 6) {
        setTimeout(function () {
          if (gap.isConnected && windowWatch) { windowWatch.io.unobserve(gap); windowWatch.io.observe(gap); }
        }, 2000 * tries);
      }
      return false;
    });
    gapReads.set(gap, read);
    return read;
  }
  // The window of the reader changes (a resize, a phone turned): the blanks are watched again with the new margin.
  window.addEventListener('resize', function () {
    var list = document.getElementById('lignes');
    if (!windowWatch || !list) return;
    windowWatch.io.disconnect();
    windowWatch = null;
    var sc = listScroller(list);
    list.querySelectorAll('li.trou').forEach(function (gap) { watchGap(list, sc, gap); });
  }, { passive: true });
  function listMoved() {
    clearTimeout(windowTimer);
    windowTimer = setTimeout(trimList, 250);
  }
  document.addEventListener('scroll', listMoved, { capture: true, passive: true });
  document.body.addEventListener('htmx:afterSettle', listMoved);

  // New messages: every 30 s, if the page is visible, we ask whether the list has changed.
  // The server compares a fingerprint, and sends nothing back if it has not moved.
  function monitor() {
    var l = document.querySelector('.liste');
    var e = document.getElementById('empreinte');
    var r = document.getElementById('redaction');
    if (!l || !l.dataset.dossier || !e || !window.htmx || document.hidden || r || selection().length || l.dataset.dossier === 'recherche') return;
    var f = document.querySelector('#lecture .fil');
    var q = new URLSearchParams(location.search);
    var u = prefix + '/d/' + encodeURIComponent(l.dataset.dossier) + '/etat?v=' + encodeURIComponent(e.dataset.empreinte);
    if (q.get('f')) u += '&f=' + encodeURIComponent(q.get('f'));
    if (f) u += '&sel=' + encodeURIComponent(f.dataset.conv);
    window.htmx.ajax('GET', u, { target: '#empreinte', swap: 'none', source: document.body });
  }
  // By default the events below do the real work, and this timer is a safety net. The preference
  // trades them for a check every so many seconds, or for none at all.
  var refreshPace = '';
  try { refreshPace = localStorage.getItem('front.rafraichissement') || ''; } catch (e) { /* the default will do */ }
  var refreshEvery = refreshPace === 'manuel' ? 0 : (parseInt(refreshPace, 10) || 30) * 1000;
  function catchUp() {
    monitor();
    document.dispatchEvent(new CustomEvent('front:change'));
  }
  if (refreshEvery) {
    setInterval(function () {
      // An open stream already brings the news: the pages that read themselves again can wait for it.
      if (stream && stream.readyState === 1) monitor(); else catchUp();
    }, refreshEvery);
  }

  // Agenda, contacts and tasks: what changed elsewhere, on a phone for instance, comes in without
  // replacing what is on screen. The page reads itself again and takes in what differs. Nothing
  // moves under a pressed pointer or behind an open dialog: the next change will bring it.
  var pressed = false;
  document.addEventListener('pointerdown', function () { pressed = true; });
  ['pointerup', 'pointercancel'].forEach(function (n) {
    document.addEventListener(n, function () { pressed = false; });
  });
  function canFollow() { return !pressed && !document.hidden && !document.querySelector('dialog[open]'); }
  var followed = '';
  var missed = false; // a change came while a dialog was open: the page reads itself again when it closes
  function followPage() {
    var zone = document.querySelector('[data-suivi]');
    if (!zone) return;
    if (!canFollow()) {
      if (document.querySelector('dialog[open]')) missed = true;
      return;
    }
    missed = false;
    fetch(location.href, { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      return r.ok && !r.redirected ? r.text() : '';
    }).then(function (html) {
      var fresh = html && new DOMParser().parseFromString(html, 'text/html').querySelector('[data-suivi]');
      if (!fresh || !zone.isConnected || !canFollow() || fresh.innerHTML === followed) return;
      followed = fresh.innerHTML;
      reconcile(zone, fresh);
      document.dispatchEvent(new CustomEvent('front:suivi'));
    }).catch(function () { /* the next change will do */ });
  }
  document.addEventListener('front:change', followPage);
  // A dialog's close does not bubble: seen in capture. What it kept from the page comes in then, saved or not.
  document.addEventListener('close', function () { if (missed) followPage(); }, true);

  // The server says when the mailbox changes. Changes come in bursts: one refresh is enough.
  // A visible tab with a list listens. A hidden one shows nothing new anyway (see surveiller), and
  // each stream holds one of the browser's six connections to a host and one of Zimbra's five
  // sessions for an account: a few tabs would otherwise push each other out. One tab listens on,
  // hidden or not, whatever its page: the one that tells of new mail (see « New mail » below).
  var stream = null;
  function stopListening() {
    if (stream) stream.close();
    stream = null;
  }
  function listenForChanges() {
    if (refreshPace || stream || !window.EventSource) return;
    if (!leader && (document.hidden || !document.querySelector('.liste, [data-suivi]'))) return;
    // The page of the calendar also asks for the events of the calendar; the state the server gives back is of those types, so it is kept apart.
    var agenda = !!document.querySelector('.agenda[data-vue]');
    var key = agenda ? 'front.session.agenda' : 'front.session';
    var saved = null;
    try { saved = sessionStorage.getItem(key); } catch (e) { /* a new one will do */ }
    var args = [];
    if (saved) args.push('session=' + encodeURIComponent(saved));
    if (agenda) args.push('page=agenda');
    var source = new EventSource(prefix + '/evenements' + (args.length ? '?' + args.join('&') : ''));
    stream = source;
    var pending = null;
    source.addEventListener('session', function (e) {
      try { sessionStorage.setItem(key, e.data); } catch (err) { /* a new one will do */ }
    });
    source.addEventListener('change', function () {
      // Hidden, or without a list, the tab that tells of new mail only listens for it.
      if (document.hidden || !document.querySelector('.liste, [data-suivi]')) return;
      clearTimeout(pending);
      pending = setTimeout(catchUp, 300);
    });
    source.addEventListener('courrier', function (e) { news(e.data); });
    source.addEventListener('end', stopListening);
  }

  // --- New mail ---
  // The inbox's unread count goes in the tab's title, in every tab: the server gives it when the
  // stream opens and whenever it moves, and the tabs pass it to each other (BroadcastChannel). The
  // notices the account asks for (zimbraPrefMailToasterEnabled, …FlashTitle, …SoundsEnabled) come
  // from one tab only: the one holding a lock (Web Locks), which keeps its stream open when
  // hidden. When it closes, the lock goes to another tab. A notice says who and what about, never
  // the text; arrivals close together make one notice, which counts them.
  var leader = false;
  var unreadCount = null;
  var flashing = null;
  var told = { total: 0, arrivals: [] }; // since the person last looked
  var gathering = null;
  var lockable = !!(navigator.locks && navigator.locks.request);
  function titleBase() { return document.title.replace(/^\(\d+\) /, ''); }
  function retitle() {
    if (flashing) return; // the flash puts it back
    var base = titleBase();
    var wanted = unreadCount > 0 ? '(' + unreadCount + ') ' + base : base;
    if (document.title !== wanted) document.title = wanted;
  }
  function showUnread(n) {
    if (typeof n !== 'number' || n < 0) return;
    unreadCount = n;
    retitle();
  }
  // htmx gives each page it brings its title: the count goes back on it.
  var titleTag = document.querySelector('title');
  if (titleTag) new MutationObserver(retitle).observe(titleTag, { childList: true, characterData: true, subtree: true });
  var channel = null;
  try { channel = new BroadcastChannel('fluid-ng-courrier'); } catch (e) { channel = null; }
  // A tab that opens asks the others for the count it would otherwise wait for.
  if (channel) {
    channel.onmessage = function (e) {
      if (!e.data) return;
      if (e.data.question) { if (unreadCount !== null) channel.postMessage({ nonlus: unreadCount }); } else showUnread(e.data.nonlus);
    };
    channel.postMessage({ question: 1 });
  }
  // A signed-in page only (the sign-in page has no session to listen with).
  if (lockable && document.body.dataset.csrf) {
    navigator.locks.request('fluid-ng-avis', function () {
      leader = true;
      listenForChanges();
      return new Promise(function () { /* held as long as the tab lives */ });
    }).catch(function () { /* no lock: this tab does not tell */ });
  }
  function looking() { return !document.hidden && document.hasFocus(); }
  function news(raw) {
    var d;
    try { d = JSON.parse(raw); } catch (e) { return; }
    if (typeof d.nonlus === 'number') {
      showUnread(d.nonlus);
      if (channel) channel.postMessage({ nonlus: d.nonlus });
    }
    // Without locks (an old browser), any listening tab may tell, when it is not looked at.
    if (!d.total || !(leader || !lockable) || looking()) return;
    if (d.son) chime();
    if (d.titre) flashTitle();
    if (d.bureau) gather(d);
  }
  function gather(d) {
    told.total += d.total;
    told.arrivals = (d.arrivees || []).slice().reverse().concat(told.arrivals).slice(0, 3); // the latest first
    told.quiet = !!d.son;
    clearTimeout(gathering);
    gathering = setTimeout(notify, 1500);
  }
  function notify() {
    if (!told.total || !window.Notification || Notification.permission !== 'granted') return;
    var a = told.arrivals;
    var title = told.total > 1 ? Tf('%d new messages', told.total) : Tf('New mail from: %s', a[0].de || T('unknown sender'));
    var body = told.total > 1
      ? a.map(function (x) { return Tf('%s: %s', x.de, x.objet || T('(no subject)')); }).join('\n') + (told.total > a.length ? '\n…' : '')
      : (a[0].objet || T('(no subject)'));
    try {
      // One notice, replaced as mail keeps coming (tag), silent when the tab chimes itself.
      var note = new Notification(title, { body: body, tag: 'fluid-ng-courrier', silent: told.quiet });
      note.onclick = function () {
        window.focus();
        if (location.pathname.indexOf(prefix + '/d/') !== 0) location.href = prefix + '/d/2';
        note.close();
      };
    } catch (e) { /* Chrome on Android wants a service worker: no notice there */ }
  }
  function flashTitle() {
    if (flashing) return;
    var on = false;
    flashing = setInterval(function () {
      on = !on;
      var base = lastTitle.replace(/^\(\d+\) /, '');
      document.title = on ? newMessage : (unreadCount > 0 ? '(' + unreadCount + ') ' : '') + base;
    }, 1200);
  }
  function stopFlash() {
    if (!flashing) return;
    clearInterval(flashing);
    flashing = null;
    document.title = document.title === newMessage ? lastTitle : document.title;
    retitle();
  }
  // The flash hides the page's title: it is kept to come back to.
  var lastTitle = document.title, newMessage = T('New message');
  if (titleTag) new MutationObserver(function () { if (document.title !== newMessage) lastTitle = document.title; })
    .observe(titleTag, { childList: true, characterData: true, subtree: true });
  // Back on the tab: what was told is seen.
  function seen() {
    if (!looking()) return;
    told = { total: 0, arrivals: [] };
    stopFlash();
  }
  window.addEventListener('focus', seen);
  document.addEventListener('visibilitychange', seen);
  // The chime is drawn, not loaded: two short notes. Browsers let a page sound only after a gesture
  // in it, so the audio context waits for the first one.
  var audio = null;
  function wakeAudio() {
    var Ctx = window.AudioContext || window.webkitAudioContext;
    if (!audio && Ctx) {
      try { audio = new Ctx(); } catch (e) { audio = null; }
    } else if (audio && audio.state === 'suspended') audio.resume();
  }
  ['pointerdown', 'keydown'].forEach(function (t) { document.addEventListener(t, wakeAudio, true); });
  var chimed = 0;
  function chime() {
    // Mail that comes in a burst sounds once.
    if (!audio || Date.now() - chimed < 3000) return;
    chimed = Date.now();
    if (audio.state === 'suspended') audio.resume();
    var t = audio.currentTime + 0.02;
    [[880, 0], [660, 0.16]].forEach(function (n) {
      var o = audio.createOscillator(), g = audio.createGain();
      o.type = 'sine';
      o.frequency.value = n[0];
      g.gain.setValueAtTime(0.0001, t + n[1]);
      g.gain.exponentialRampToValueAtTime(0.15, t + n[1] + 0.02);
      g.gain.exponentialRampToValueAtTime(0.0001, t + n[1] + 0.3);
      o.connect(g);
      g.connect(audio.destination);
      o.start(t + n[1]);
      o.stop(t + n[1] + 0.32);
    });
  }
  listenForChanges();
  // Coming back to the tab, after the editor for instance, shows the present.
  window.addEventListener('focus', catchUp);
  document.addEventListener('visibilitychange', function () {
    if (document.hidden) { if (!leader) stopListening(); } else listenForChanges();
    catchUp();
    // The reminders too: a hidden tab's timers may have been held back.
    if (!document.hidden && window.htmx) window.htmx.trigger(document.body, 'rappels');
  });

  // The reminders' height, for the room a form keeps under them (front.css).
  function reminderRoom() {
    var r = document.getElementById('rappels');
    var h = r && !r.hidden ? Math.ceil(r.getBoundingClientRect().height) + 16 : 0;
    document.documentElement.style.setProperty('--rappels-h', h + 'px');
  }
  document.addEventListener('htmx:afterSettle', reminderRoom);
  window.addEventListener('resize', reminderRoom);

  // Mobile: folders in a drawer.
  function drawer(openIt) {
    var l = document.querySelector('.lateral');
    if (!l) return;
    var o = openIt === undefined ? !l.classList.contains('ouverte') : openIt;
    l.classList.toggle('ouverte', o);
    document.querySelector('.tiroir-voile').classList.toggle('ouverte', o);
    document.querySelector('.tiroir-btn').setAttribute('aria-expanded', String(o));
  }
  document.addEventListener('keydown', function (e) { if (e.key === 'Escape') drawer(false); });

  // Mobile: dragging a row to the left archives it, and we stay on the list.
  var SWIPE_THRESHOLD = 112;
  var gesture = null;
  function release() {
    if (!gesture) return;
    var g = gesture;
    gesture = null;
    if (!g.actif) return;
    if (g.dx > -SWIPE_THRESHOLD) {
      g.a.style.transform = '';
      g.li.classList.remove('glisse');
      return;
    }
    g.a.style.transform = 'translateX(-100%)';
    if (window.htmx) {
      window.htmx.ajax('POST', g.a.pathname + '/action' + g.a.search, { target: '#lecture', swap: 'innerHTML', source: document.body, values: { op: 'archive', liste: '1' } });
    }
  }
  document.addEventListener('touchstart', function (e) {
    var a = e.target.closest && e.target.closest('[data-ligne]');
    if (!a || e.touches.length !== 1) return;
    gesture = { a: a, li: a.closest('li'), x: e.touches[0].clientX, y: e.touches[0].clientY, dx: 0, actif: false };
  }, { passive: true });
  document.addEventListener('touchmove', function (e) {
    if (!gesture) return;
    var t = e.touches[0];
    var dx = t.clientX - gesture.x;
    if (!gesture.actif) {
      if (Math.abs(t.clientY - gesture.y) > 10) { gesture = null; return; }
      if (dx > -10) return;
      gesture.actif = true;
      gesture.li.classList.add('glisse');
    }
    gesture.dx = Math.min(0, dx);
    gesture.a.style.transform = 'translateX(' + gesture.dx + 'px)';
  }, { passive: true });
  document.addEventListener('touchend', release);
  document.addEventListener('touchcancel', function () {
    if (gesture) { gesture.dx = 0; release(); }
  });

  // Thread: N / P move to the next or previous message. Enter or Space expand it: this is the
  // native behavior of <details>, which then loads its content (htmx, on toggle).
  function walkThread(step) {
    var l = Array.prototype.slice.call(document.querySelectorAll('#lecture .msg-tete'));
    if (!l.length) return;
    var i = l.indexOf(document.activeElement);
    var recipient = l[Math.max(0, Math.min(l.length - 1, i + step))];
    recipient.focus();
    recipient.scrollIntoView({ block: 'nearest' });
  }

  // ⌘K palette: a native dialog box. The server sends back the results on each
  // keystroke (htmx); here we handle only opening and the active element.
  var palette = document.getElementById('palette');
  var field = document.getElementById('palette-q');
  // The field says what is expected in it: when labelling, we are not searching for a message.
  var invites = { 'dossiers-fichiers': T('Choose the folder…'), 'joindre-fichiers': T('Look for a file to attach…'), 'joindre-element': T('Look for a mail or a contact to attach…'), etiqueter: T('Choose a label, or type a name to create it…'), 'etiqueter-element': T('Choose a label, or type a name to create it…'), etiquettes: T('Go to the label…'), deplacer: T('Move to…'), 'dossier-vers': T('Move this folder to…'), carnets: T('Move to…'), groupes: T('Add to the group…'), 'mails-fiche': T('Search the mails…'), couleur: T('Choose a color…'), exporter: T('Choose the format…'), listes: T('Move to…'), adresse: T('What to do with this address?') };
  var inviteSearch = field ? field.placeholder : '';
  function elements() { return Array.prototype.slice.call(palette.querySelectorAll('.it')); }
  function activate(i) {
    var l = elements();
    l.forEach(function (x, j) {
      x.classList.toggle('actif', j === i);
      x.setAttribute('aria-selected', j === i ? 'true' : 'false');
    });
    if (l[i]) {
      l[i].scrollIntoView({ block: 'nearest' });
      field.setAttribute('aria-activedescendant', l[i].id || '');
    }
  }
  // Conversation targeted when the palette opens from a row (right click) rather than on the one
  // that is open. Déplacer… and Étiqueter… keep it.
  var paletteRow = null;
  function openItPalette(text, mode, target, row, address) {
    if (!palette) return;
    var thread = document.querySelector('#lecture .fil');
    var picked = selection();
    var list = document.querySelector('.liste');
    document.getElementById('palette-mode').value = mode || '';
    document.getElementById('palette-liste').value = picked.length ? '1' : '';
    document.getElementById('palette-dossier').value = !mode ? '' : picked.length ? list.dataset.dossier : thread ? thread.dataset.dossier || '' : '';
    document.getElementById('palette-conv').value = picked.length && mode ? picked.join(',') : thread ? thread.dataset.conv || '' : '';
    document.getElementById('palette-fil').value = thread ? thread.dataset.dossier || '' : '';
    var buttonRead = document.getElementById('bouton-lu');
    document.getElementById('palette-nonlu').value = buttonRead && buttonRead.dataset.nonlu ? '1' : '';
    var tag = document.getElementById('fil-etiquette') || document.getElementById('element-etiquette');
    document.getElementById('palette-tag').value = tag && mode && !picked.length ? tag.dataset.tags : '';
    if (!mode && list) document.getElementById('palette-dossier').value = list.dataset.dossier || list.dataset.dossierFichiers || '';
    if (target) document.getElementById('palette-dossier').value = target;
    document.getElementById('palette-adresse').value = address || '';
    // In Files: the file open, or the one ticked alone, is what « Rename this file » and « Duplicate this file » are about.
    var openedFile = document.querySelector('#lecture .fiche-fichier[data-id]');
    document.getElementById('palette-fichier').value = openedFile ? openedFile.dataset.id : (list && list.dataset.fichiers !== undefined && picked.length === 1 ? picked[0] : '');
    paletteRow = row || null;
    if (row) {
      document.getElementById('palette-liste').value = '1';
      // A search mixes folders: the row says its own.
      document.getElementById('palette-dossier').value = row.dataset.dossierConv || list.dataset.dossier;
      document.getElementById('palette-conv').value = row.dataset.conv;
      document.getElementById('palette-nonlu').value = row.classList.contains('nonlu') ? '1' : '';
      document.getElementById('palette-tag').value = row.dataset.tags || '';
    }
    field.value = text || '';
    field.placeholder = invites[mode] || inviteSearch;
    palette.dataset.mode = mode || '';
    if (!palette.open) palette.showModal();
    field.focus();
    if (window.htmx) window.htmx.trigger(field, 'ouvrir');
  }

  if (palette) {
    // ↵ may go out before the last keystroke has found its results: the active row would then be
    // that of a stale search. We wait for the right list.
    var rendered = '';
    var entryDeferred = false;
    var arrowsDeferred = 0;
    palette.addEventListener('htmx:afterSwap', function (e) {
      elements().forEach(function (x, j) { x.id = 'palette-it-' + j; });
      try { rendered = new URL(e.detail.xhr.responseURL).searchParams.get('q') || ''; } catch (err) { rendered = field.value; }
      var l = elements();
      var ready = rendered === field.value.trim();
      var i = ready ? Math.max(0, Math.min(l.length - 1, arrowsDeferred)) : 0;
      activate(i);
      if (!ready) return;
      arrowsDeferred = 0;
      if (entryDeferred) {
        entryDeferred = false;
        if (l[i]) activateRow(l[i]);
      }
    });
    // A row just placed does not have its htmx behaviors yet: the click would follow its link.
    function activateRow(el) {
      if (window.htmx) window.htmx.process(el);
      el.click();
    }
    palette.addEventListener('keydown', function (e) {
      var l = elements();
      var i = l.findIndex(function (x) { return x.classList.contains('actif'); });
      // Before the list is there, an arrow counts for the list to come.
      var waiting = rendered !== field.value.trim();
      if (e.key === 'ArrowDown') { e.preventDefault(); if (waiting) arrowsDeferred++; else activate(Math.min(l.length - 1, i + 1)); }
      else if (e.key === 'ArrowUp') { e.preventDefault(); if (waiting) arrowsDeferred = Math.max(0, arrowsDeferred - 1); else activate(Math.max(0, i - 1)); }
      else if (e.key === 'Enter') {
        e.preventDefault();
        if (rendered !== field.value.trim()) entryDeferred = true;
        else if (i >= 0) activateRow(l[i]);
      } else if (e.key === 'Tab') {
        // ⇥ refines: the active element becomes a search operator, and we keep writing.
        e.preventDefault();
        // The search row comes first and refines nothing: ⇥ takes the next row that does.
        var refinable = i < 0 ? null : l.slice(i).filter(function (x) { return x.dataset.affiner; })[0];
        if (!refinable) return;
        var words = field.value.trim().split(/\s+/).filter(function (m) { return m.indexOf(':') >= 0; });
        field.value = words.concat([refinable.dataset.affiner]).join(' ');
        if (window.htmx) window.htmx.trigger(field, 'ouvrir');
      }
    });
    // Without this, a click on a title or on the box's background puts the focus there: the field
    // no
    // longer receives anything, and the keystroke is lost without anything showing it.
    palette.addEventListener('mousedown', function (e) { if (e.target !== field) e.preventDefault(); });
  }

  // All boxes: a click outside closes, like Escape. The press must come from there too: a
  // text selection released outside the box closes nothing.
  function onBackground(e) {
    var d = e.target;
    if (d.nodeName !== 'DIALOG' || !d.open) return null;
    var r = d.getBoundingClientRect();
    return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom ? d : null;
  }
  var pressOnBackground = null;
  document.addEventListener('mousedown', function (e) { pressOnBackground = onBackground(e); }, true);
  document.addEventListener('click', function (e) {
    var d = onBackground(e);
    if (d && d === pressOnBackground) d.close();
    pressOnBackground = null;
  }, true);

  // « Copier l’adresse », from the menu of an address, and any button that copies a text: its
  // data-annonce, when set, is what the page announces. Outside a secure page the clipboard API is
  // absent: a selected text area and copy do it.
  function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) return navigator.clipboard.writeText(text);
    return new Promise(function (ok, ko) {
      var t = document.createElement('textarea');
      t.value = text;
      t.setAttribute('readonly', '');
      t.style.position = 'fixed';
      t.style.opacity = '0';
      document.body.append(t);
      t.select();
      var done = false;
      try { done = document.execCommand('copy'); } catch (err) { /* refused */ }
      t.remove();
      if (done) ok(); else ko(new Error(T('copy refused')));
    });
  }

  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-action="theme"]');
    if (b) {
      toggleTheme();
      if (palette && palette.open) palette.close();
      return;
    }
    var copy = e.target.closest('[data-action="copier"]');
    if (copy) {
      var text = copy.dataset.copier;
      if (palette && palette.open) palette.close();
      copyText(text).then(function () { announce(copy.dataset.annonce || Tf('Address copied: %s.', text)); },
        function () { announce(T('The copy could not be made.')); });
      return;
    }
    if (e.target.closest('[data-action="tiroir"]')) { drawer(); return; }
    var chosen = e.target.closest('[data-ligne]');
    if (chosen && !e.defaultPrevented) mark(chosen);
    if (e.target.closest('[data-action="importer"]')) {
      var imp = document.getElementById('import-contacts');
      if (imp) imp.querySelector('input[type="file"]').click();
      return;
    }
    var moveCard = e.target.closest('[data-action="contact-deplacer"]');
    if (moveCard) { openItPalette('', 'carnets', moveCard.dataset.carnet, null, moveCard.dataset.url); return; }
    var moveTask = e.target.closest('[data-action="tache-deplacer"]');
    if (moveTask) { openItPalette('', 'listes', moveTask.dataset.liste, null, moveTask.dataset.url); return; }
    var moveFile = e.target.closest('[data-action="fichier-deplacer"]');
    if (moveFile) { openItPalette('', 'dossiers-fichiers', moveFile.dataset.dossierFichier, null, moveFile.dataset.url); return; }
    var destroy = e.target.closest('[data-action="contact-detruire"], [data-action="fichier-detruire"]');
    if (destroy) { dialogFolder(destroy.dataset.action, '', destroy.dataset.nom, destroy.dataset.url); return; }
    // « Nouveau groupe avec la sélection » (palette « groupes »): its name asked, the records of the
    // palette's address in it.
    var newGroup = e.target.closest('[data-action="groupe-nouveau"]');
    if (newGroup) {
      var records = document.getElementById('palette-adresse').value;
      if (palette && palette.open) palette.close();
      if (records) dialogFolder('groupe-nouveau', '', '', records + '/nouveau-groupe');
      return;
    }
    var renameFile = e.target.closest('[data-action="fichier-renommer"], [data-action="file-rename"]');
    if (renameFile) { if (palette && palette.open) palette.close(); dialogFolder('fichier-renommer', '', renameFile.dataset.nom, renameFile.dataset.url); return; }
    var newDoc = e.target.closest('[data-action="fichiers-document"]');
    if (newDoc) { dialogFolder(newDoc.dataset.dialogue || 'fichiers-document', newDoc.dataset.id, '', prefix + '/fichiers/d/' + encodeURIComponent(newDoc.dataset.id) + '/creer?genre=' + newDoc.dataset.genre); return; }
    var dos = e.target.closest('[data-action^="dossier"], [data-action^="etiquette"], [data-action="carnet"], [data-action="agenda"], [data-action="taches-liste"], [data-action="fichiers-dossier"]');
    if (dos) {
      if (palette && palette.open) palette.close();
      if (dos.dataset.action === 'dossier-partager') openItShare(dos.dataset.id);
      else if (dos.dataset.action === 'dossier-deplacer') openItPalette('', 'dossier-vers', dos.dataset.id);
      else if (dos.dataset.action === 'folder-up') moveFolder(dos.dataset.id, 'haut');
      else if (dos.dataset.action === 'folder-down') moveFolder(dos.dataset.id, 'bas');
      else if (dos.dataset.action === 'dossier-couleur') openItPalette('', 'couleur', dos.dataset.id);
      else dialogFolder(dos.dataset.action, dos.dataset.id || '', dos.dataset.nom || '', '', Number(dos.dataset.nombre) || 0);
      return;
    }
    var closed = e.target.closest('[data-action="fermer-dialogue"]');
    if (closed) { closed.closest('dialog').close(); return; }
    if (e.target.closest('[data-action="lot-vider"]')) {
      document.querySelectorAll('.coche:checked').forEach(function (c) { c.checked = false; });
      updateSelection();
      return;
    }
    var toggle = e.target.closest('[data-lu]');
    if (toggle) { act(toggle.dataset.lu, document.querySelector('.liste').dataset.dossier, { op: toggle.dataset.op }); return; }
    var batch = e.target.closest('[data-lot]');
    if (batch) { onSelection(batch.dataset.lot); return; }
    var records = e.target.closest('[data-lot-fiches]');
    if (records) { onRecords(records.dataset.lotFiches); return; }
    var tasks = e.target.closest('[data-lot-taches]');
    if (tasks) { onTasks(tasks.dataset.lotTaches); return; }
    var files = e.target.closest('[data-lot-fichiers]');
    if (files) { onFiles(files.dataset.lotFichiers); return; }
    var destruction = e.target.closest('[data-action="conversation-detruire"]');
    if (destruction) {
      if (palette && palette.open) palette.close();
      askDestruction(destructionTargets(destruction), !!destruction.dataset.liste);
      return;
    }
    var pal = e.target.closest('[data-palette]');
    // A name in a message's header sits in its <summary>: the menu opens without folding it.
    if (pal) { e.preventDefault(); openItPalette('', pal.dataset.palette, pal.dataset.id, null, pal.dataset.adresse); return; }
    var under = e.target.closest('[data-action^="palette-"]');
    if (under) { openItPalette('', under.dataset.action.slice(8), '', paletteRow); return; }
    if (e.target.closest('[data-ferme-palette]') && palette) { palette.close(); return; }
    var d = e.target.closest('[data-action="deplier"]');
    if (d) {
      var thread = Array.prototype.slice.call(document.querySelectorAll('#lecture details.msg'));
      var allOpened = thread.every(function (m) { return m.open; });
      thread.forEach(function (m) { m.open = !allOpened; });
      d.firstChild.textContent = allOpened ? T('Expand all') : T('Collapse all');
      return;
    }
    var a = e.target.closest('[data-ligne]');
    if (a) mark(a);
  });

  // HTML body: the iframe (sandbox, same origin, no script inside) takes the height of its
  // content, including when images arrive or the quoted text is expanded, and a message
  // without its own layout follows the interface's theme.
  function themeCurrent() {
    if (root.dataset.theme) return root.dataset.theme;
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  // A mail can size itself on its frame (height:100%, 100vh). Measured at its current height it
  // grows with the frame, and each measure asks for more, without end. Measured at a fixed height,
  // the reading pane's, like the window the mail expects, it gives the same answer every time.
  // Nothing paints in between, but the taller page shrinks for a moment: the scroll is put back.
  function adjust(f) {
    try {
      var d = f.contentDocument;
      if (!d || !d.body) return;
      var pane = document.getElementById('lecture');
      var paneTop = pane ? pane.scrollTop : 0, pageTop = window.scrollY;
      f.style.height = ((pane && pane.clientHeight) || window.innerHeight) + 'px';
      var s = d.defaultView.getComputedStyle(d.body);
      var margins = (parseFloat(s.marginTop) || 0) + (parseFloat(s.marginBottom) || 0);
      f.style.height = Math.ceil(Math.max(d.body.scrollHeight, d.body.offsetHeight) + margins + 2) + 'px';
      if (pane) pane.scrollTop = paneTop;
      if (window.scrollY !== pageTop) window.scrollTo(0, pageTop);
    } catch (e) { /* content from another origin: we keep the default height */ }
  }
  function prepareBody(f) {
    try {
      var d = f.contentDocument;
      // The same document is prepared only once; displaying the images loads a new one.
      if (!d || !d.body || f.corpsPrepare === d) return;
      f.corpsPrepare = d;
      d.documentElement.dataset.theme = themeCurrent();
      adjust(f);
      if (window.ResizeObserver) new ResizeObserver(function () { adjust(f); }).observe(d.body);
      var found = d.querySelector('mark.trouve');
      if (found) revealFound(f.getBoundingClientRect().top + found.getBoundingClientRect().top);
    } catch (e) { /* idem */ }
  }
  // Opened from a search (surligner.go): when the first word found is below what is shown, the
  // reading pane brings it a third of the way down.
  function revealFound(top) {
    var pane = document.getElementById('lecture');
    var scroller = pane && pane.scrollHeight > pane.clientHeight ? pane : null;
    var viewTop = scroller ? scroller.getBoundingClientRect().top : 0;
    var viewBottom = scroller ? scroller.getBoundingClientRect().bottom : window.innerHeight;
    if (top < viewBottom - 40) return;
    var delta = top - viewTop - (viewBottom - viewTop) / 3;
    if (scroller) scroller.scrollTop += delta; else window.scrollBy(0, delta);
  }
  function revealFoundText(where) {
    var m = where && where.querySelector('.texte mark.trouve');
    if (m) revealFound(m.getBoundingClientRect().top);
  }
  // THE LINK BAR. The address a link of the body leads to, in a bar of the page under its frame: Safari keeps its
  // status bar hidden, and the title of a link says what its sender wants (liens_titre.go). The frame has no script,
  // and WebKit runs no listener of the page in it: the page asks the frame what is under the pointer or has the
  // keyboard focus (:hover, :focus-visible) on a timer, while a body frame is on show. The link is the one a click
  // would follow, the innermost under the pointer. Text only (textContent): what the sender wrote is never markup
  // here. Nothing is read by name on the frame's window or document, where an id of the message could stand in: the
  // document's own methods are called through the prototype. Between LINK BAR and END LINK BAR; a guard test reads it.
  var lbFind = Document.prototype.querySelector;
  var lbFindAll = Document.prototype.querySelectorAll;
  var lbHref = Object.getOwnPropertyDescriptor(HTMLAnchorElement.prototype, 'href').get;
  var lbTimer = 0, lbRest = 80;
  // shown writes outside what a reader can trust as itself: every character that is not printable ASCII (and, strictly,
  // not a letter, a digit or . _ ~ + -) as its percent-encoded bytes, so that a mark that reverses the text, an invisible
  // character or a look-alike never stands for itself.
  function lbShown(s, strict) {
    var out = '', bytes = new TextEncoder();
    for (var ch of String(s)) {
      var c = ch.codePointAt(0);
      if (strict ? /[A-Za-z0-9._~+-]/.test(ch) : (c > 0x20 && c < 0x7f)) { out += ch; continue; }
      bytes.encode(ch).forEach(function (b) { out += '%' + (b < 16 ? '0' : '') + b.toString(16).toUpperCase(); });
    }
    return out;
  }
  // lbParts cuts the address of a link into what precedes the host, the host as the browser resolves it (URL.hostname:
  // punycode, never as written), and what follows; null for anything but http(s), mailto and tel.
  function lbParts(href) {
    var u;
    try { u = new URL(href); } catch (e) { return null; }
    var rest;
    if (u.protocol === 'http:' || u.protocol === 'https:') {
      if (!u.hostname) return null;
      var pre = u.protocol + '//';
      if (u.username || u.password) pre += lbShown(u.username, true) + (u.password ? ':' + lbShown(u.password, true) : '') + '@';
      rest = (u.port ? ':' + u.port : '') + lbShown(u.pathname) + lbShown(u.search) + lbShown(u.hash);
      return { pre: pre, host: lbShown(u.hostname), rest: lbCut(rest) };
    }
    if (u.protocol === 'mailto:') {
      var at = u.pathname.lastIndexOf('@');
      if (at < 1) return null;
      var domain = u.pathname.slice(at + 1), host;
      try { host = new URL('http://' + domain + '/').hostname; } catch (e) { return null; }
      if (!host) return null;
      // A plain local part is shown; any other is written in bytes, never raw.
      return { pre: 'mailto:' + lbShown(u.pathname.slice(0, at), true) + '@', host: lbShown(host), rest: lbCut(lbShown(u.search)) };
    }
    // A calling link says the number it dials.
    if (u.protocol === 'tel:') return { pre: 'tel:', host: lbShown(u.pathname), rest: '' };
    return null;
  }
  function lbCut(s) { return s.length > lbRest ? s.slice(0, lbRest) + '\u2026' : s; }
  // lbBar is the bar of a frame, made once, after it.
  function lbBar(f) {
    if (f.lienBarre && f.lienBarre.isConnected) return f.lienBarre;
    var bar = document.createElement('div');
    bar.className = 'link-bar';
    bar.dir = 'ltr';
    bar.hidden = true;
    bar.setAttribute('aria-hidden', 'true');
    ['lb-pre', 'lb-host', 'lb-rest'].forEach(function (c) {
      var part = document.createElement(c === 'lb-host' ? 'b' : 'span');
      part.className = c;
      bar.appendChild(part);
    });
    f.after(bar);
    f.lienBarre = bar;
    return bar;
  }
  function lbLinkOf(d) {
    // :hover holds for every ancestor of what the pointer is on, and a message can nest links (through a table cell):
    // the click follows the innermost link that has an href, so that is the one shown. A link without href does not
    // take the click: it goes on to the outer link.
    var over = lbFindAll.call(d, 'a[href]:hover');
    var a = over.length ? over[over.length - 1] : lbFind.call(d, 'a[href]:focus-visible');
    return a ? lbHref.call(a) : '';
  }
  function lbTick() {
    var frames = document.querySelectorAll('iframe[data-corps].pret');
    if (!frames.length) { clearInterval(lbTimer); lbTimer = 0; return; }
    if (document.hidden) return;
    frames.forEach(function (f) {
      var d, href = '';
      try { d = f.contentDocument; if (d && d.body) href = lbLinkOf(d); } catch (e) { href = ''; }
      var parts = href ? lbParts(href) : null;
      if (!parts) { if (f.lienBarre) f.lienBarre.hidden = true; return; }
      var bar = lbBar(f);
      bar.children[0].textContent = parts.pre;
      bar.children[1].textContent = parts.host;
      bar.children[2].textContent = parts.rest;
      bar.hidden = false;
    });
  }
  // The bar goes when a frame loads another document (« Show the images »), and the timer runs only while a body is on show.
  function lbWatch(f) {
    if (f.lienBarre) f.lienBarre.hidden = true;
    if (!lbTimer) lbTimer = setInterval(lbTick, 100);
  }
  // END LINK BAR
  function showBody(f) { prepareBody(f); f.classList.add('pret'); lbWatch(f); }
  // A click in the body puts the focus there, and keys no longer arrive here: WebKit runs
  // no listener in a sandboxed document, and does not always report the loss of focus. So we
  // watch, and take the focus back unless text is selected there: it must be possible to
  // copy it. The delay gives a drag time to start.
  var focusBodyFrom = 0;
  setInterval(function () {
    var f = document.activeElement;
    if (!f || !f.matches || !f.matches('iframe[data-corps]')) { focusBodyFrom = 0; return; }
    if (!focusBodyFrom) { focusBodyFrom = Date.now(); return; }
    if (Date.now() - focusBodyFrom < 300) return;
    try {
      var choice = f.contentWindow.getSelection();
      // blur() on an iframe does nothing in WebKit: the focus must be given elsewhere.
      if (choice && choice.isCollapsed) { document.getElementById('lecture').focus({ preventScroll: true }); focusBodyFrom = 0; }
    } catch (e) { /* document from another origin: it keeps the focus */ }
  }, 150);
  document.addEventListener('load', function (e) {
    if (e.target.matches && e.target.matches('iframe[data-corps]')) showBody(e.target);
  }, true);
  function documentArrived(f) {
    try {
      var d = f.contentDocument;
      return !!d && d.URL !== 'about:blank' && d.readyState !== 'loading';
    } catch (e) { return false; }
  }
  // Safari paints an iframe white as long as its document is not there, even in dark theme:
  // it stays hidden until then. « load » would wait for the images, and on a page that is opening
  // it
  // may already have passed: we look at the document itself.
  function watchBody() {
    document.querySelectorAll('iframe[data-corps]:not(.pret)').forEach(function (f) {
      if (f.corpsGuette) return;
      f.corpsGuette = true;
      var attempts = 0;
      (function observe() {
        if (!f.isConnected) return;
        if (documentArrived(f) || ++attempts > 100) showBody(f);
        else setTimeout(observe, 30);
      })();
    });
  }
  watchBody();
  // The reading panel scrolls on its own: new content starts at the top.
  var rowOpened = document.querySelector('.lignes .ligne.sel');
  if (rowOpened) rowOpened.scrollIntoView({ block: 'nearest' });
  revealFoundText(document.getElementById('lecture'));
  document.addEventListener('htmx:afterSwap', function (e) {
    watchBody();
    if (e.detail.target && e.detail.target.id === 'lecture') { e.detail.target.scrollTop = 0; revealFoundText(e.detail.target); }
    if (e.detail.target && e.detail.target.id === 'partage-contenu') {
      var input = e.detail.target.querySelector('input:not([type="hidden"]), select');
      if (input) input.focus();
    }
  });
  document.addEventListener('click', function (e) {
    var a = e.target.closest('[data-images]');
    if (a) { var b = a.closest('.bandeau'); if (b) b.hidden = true; }
  });

  // The bar's search field opens the palette (without JavaScript, it remains a form).
  document.addEventListener('focusin', function (e) {
    var q = e.target.closest('[data-ouvre-palette]');
    if (q) { q.blur(); openItPalette(q.value); }
  });

  // Folder dialogs. The form goes out without reloading the page: a refusal is displayed in the
  // dialog, which stays open with the input.
  var inputsFolder = {
    'dossier': { titre: T('Folder name'), bouton: T('Create') },
    'dossier-sous': { titre: T('Subfolder name'), bouton: T('Create') },
    'dossier-renommer': { titre: T('New name'), bouton: T('Rename'), suite: '/renommer' },
    'etiquette': { titre: T('Label name'), bouton: T('Create'), base: '/etiquettes' },
    'carnet': { titre: T('Address book name'), bouton: T('Create'), base: '/contacts/carnets' },
    'groupe-nouveau': { titre: T('Group name'), bouton: T('Create'), base: '/contacts' },
    'agenda': { titre: T('Calendar name'), bouton: T('Create'), base: '/agenda/agendas' },
    'taches-liste': { titre: T('List name'), bouton: T('Create'), base: '/taches/listes' },
    'fichiers-dossier': { titre: T('Folder name'), bouton: T('Create'), base: '/fichiers/d', suite: '/dossier' },
    'fichiers-document': { titre: T('Document name'), bouton: T('Create'), base: '/fichiers/d', suite: '/creer' },
    'fichiers-texte': { titre: T('Text file name'), bouton: T('Create'), base: '/fichiers/d', suite: '/creer' },
    'fichiers-markdown': { titre: T('Markdown file name'), bouton: T('Create'), base: '/fichiers/d', suite: '/creer' },
    'fichier-renommer': { titre: T('New name'), bouton: T('Rename') },
    'etiquette-renommer': { titre: T('New name'), bouton: T('Rename'), base: '/etiquettes', suite: '/renommer' }
  };
  var confirmationsFolder = {
    'dossier-supprimer': { op: 'trash', bouton: T('Delete'), say: function (n) { return Tf('"%s" and its content will go to the trash. You will be able to find them there.', n); } },
    'dossier-restaurer': { op: 'restaurer', bouton: T('Restore'), say: function (n) { return Tf('"%s" will leave the trash, with its content.', n); } },
    'dossier-detruire': { op: 'delete', bouton: T('Delete permanently'), danger: true, say: function (n) { return Tf('"%s" and its content will be deleted permanently. This cannot be undone.', n); } },
    'dossier-jeter': { op: 'trash', bouton: T('Delete'), say: function (n) { return Tf('"%s" and its content will be moved to the trash.', n); } },
    'dossier-retirer': { op: 'retirer', bouton: T('Remove'), say: function (n) { return Tf('"%s" will leave your list. Nothing changes for its owner.', n); } },
    'dossier-vider': { op: 'empty', bouton: T('Empty|action'), danger: true, say: function (n) { return Tf('All the content of "%s" will be deleted permanently. This cannot be undone.', n); } },
    'dossier-vider-mails': { op: 'empty', bouton: T('Empty|action'), danger: true, compte: true },
    'fichier-detruire': { op: 'delete', bouton: T('Delete permanently'), danger: true, say: function (n) { return Tf('"%s" will be deleted permanently, with all its versions. This cannot be undone.', n); } },
    'contacts-detruire': { op: 'delete', bouton: T('Delete permanently'), danger: true, say: function (n) { return Tf('The %d selected records will be deleted permanently. This cannot be undone.', n); } },
    'contact-detruire': { op: 'delete', bouton: T('Delete permanently'), danger: true, say: function (n) { return Tf('"%s" will be deleted permanently. This cannot be undone.', n); } },
    'etiquette-supprimer': { bouton: T('Delete'), danger: true, base: '/etiquettes', suite: '/supprimer', say: function (n) { return Tf('The label "%s" will be removed from all its messages. The messages stay.', n); } }
  };
  // Common confirmation, for what is not a folder: an event, for example.
  window.frontConfirmer = function (text, button, address, occurrence) {
    var d = document.getElementById('nouveau-dossier');
    if (!d) return;
    var f = d.querySelector('form');
    f.setAttribute('action', address);
    f.elements.op.value = '';
    f.elements.o.value = occurrence || '';
    f.querySelector('.erreur').hidden = true;
    var field = f.querySelector('input[name="nom"]');
    field.hidden = f.querySelector('label').hidden = true;
    field.required = false;
    var t = f.querySelector('.dialogue-texte');
    t.hidden = false;
    t.textContent = text;
    var v = f.querySelector('button[type="submit"]');
    v.textContent = button;
    v.classList.add('btn-danger');
    v.classList.remove('btn-accent');
    d.showModal();
    v.focus();
  };
  // Each module's Trash button says what it deletes, and only that goes.
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-action="corbeille-vider"]');
    if (b) window.frontConfirmer(b.dataset.texte, T('Empty|action'), b.dataset.adresse);
  });
  // An .ics or a .vcf attachment (pj_import.go): the dialog shows what it holds, then imports it.
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-import-pj]');
    var d = document.getElementById('import-pj');
    if (!b || !d || !window.htmx) return;
    document.getElementById('import-pj-contenu').textContent = '';
    d.showModal();
    window.htmx.ajax('GET', b.dataset.importPj, { target: '#import-pj-contenu', swap: 'innerHTML', source: document.body });
  });
  function openItShare(id) {
    var d = document.getElementById('partage');
    if (!d || !window.htmx) return;
    document.getElementById('partage-contenu').textContent = '';
    d.showModal();
    window.htmx.ajax('GET', prefix + '/partage/' + encodeURIComponent(id), { target: '#partage-contenu', swap: 'innerHTML', source: document.body });
  }
  // « Move this folder up / down »: the server moves it and says where it stands now. The page is read again to show the order, and
  // the place is announced once it is back (a page read again keeps nothing of the live region).
  function moveFolder(id, direction) {
    fetch(prefix + '/dossiers/' + encodeURIComponent(id) + '/ordre', { method: 'POST', body: new URLSearchParams({ sens: direction }),
      headers: { 'X-CSRF-Token': document.body.dataset.csrf, 'HX-Request': 'true' } }).then(function (r) {
      return r.text().then(function (t) {
        if (r.ok) {
          history.replaceState({ annonce: t }, '', location.pathname + location.search + location.hash); // the state of the page survives its reading again
          location.reload();
          return;
        }
        announce(r.status === 422 ? t : T('The server could not answer. Try again in a moment.'));
      });
    }).catch(function () { announce(T('Cannot connect. Check the network, then try again.')); });
  }
  (function () {
    var said = history.state && history.state.annonce;
    if (!said) return;
    history.replaceState(null, '', location.pathname + location.search + location.hash);
    announce(said);
  })();
  function dialogFolder(action, id, displayName, address, count) {
    var d = document.getElementById('nouveau-dossier');
    if (!d) return;
    var f = d.querySelector('form');
    var field = f.querySelector('input[name="nom"]');
    var tag = f.querySelector('label');
    var text = f.querySelector('.dialogue-texte');
    var validate = f.querySelector('button[type="submit"]');
    var input = inputsFolder[action];
    var conf = confirmationsFolder[action];
    var path = prefix + ((input || conf).base || '/dossiers') + (id && action !== 'dossier-sous' ? '/' + encodeURIComponent(id) : '');
    f.setAttribute('action', address || path + (conf ? conf.suite || '/action' : input.suite || ''));
    f.elements.parent.value = action === 'dossier-sous' ? id : '';
    f.elements.op.value = conf ? conf.op || '' : '';
    f.elements.o.value = '';
    f.querySelector('.erreur').hidden = true;
    field.hidden = tag.hidden = !!conf;
    field.required = !conf;
    field.value = /renommer$/.test(action) ? displayName : '';
    text.hidden = !conf;
    text.textContent = conf && conf.say ? conf.say(displayName) : '';
    // Emptying a mail folder says how many mails go, and that its subfolders stay.
    if (conf && conf.compte) {
      text.textContent = count > 1
        ? Tf('The %d mails of "%s" will be deleted permanently, without going through the trash. Its subfolders stay. This cannot be undone.', count, displayName)
        : Tf('The mail of "%s" will be deleted permanently, without going through the trash. Its subfolders stay. This cannot be undone.', displayName);
    }
    if (input) tag.textContent = input.titre;
    validate.textContent = (input || conf).bouton;
    validate.classList.toggle('btn-danger', !!(conf && conf.danger));
    validate.classList.toggle('btn-accent', !(conf && conf.danger));
    d.showModal();
    if (conf) { validate.focus(); } else { field.focus(); field.select(); }
  }
  document.addEventListener('submit', function (e) {
    var f = e.target.closest('form[data-dialogue]');
    if (!f) return;
    e.preventDefault();
    var failure = f.querySelector('.erreur');
    var validate = f.querySelector('button[type="submit"]');
    function refusal(t) { failure.textContent = t; failure.hidden = false; validate.disabled = false; }
    validate.disabled = true;
    fetch(f.getAttribute('action'), { method: 'POST', body: new URLSearchParams(new FormData(f)), headers: { 'HX-Request': 'true' } }).then(function (r) {
      if (r.ok) { location.href = r.headers.get('HX-Redirect') || location.href; return null; }
      return r.text().then(function (t) { refusal(r.status === 422 ? t : T('The server could not answer. Try again in a moment.')); });
    }).catch(function () { refusal(T('Cannot connect. Check the network, then try again.')); });
  });
  // Choosing a .vcf or .csv file sends it: there is nothing else to fill in.
  document.addEventListener('change', function (e) {
    if (e.target.matches && e.target.matches('#import-contacts input[type="file"]')) e.target.form.submit();
  });
  // The card of a person over an address of the message read, as Classic's tooltip: who it is in
  // the account's contacts or the directory, asked of the front alone after a pause, the address in
  // the body; nothing is fetched from anywhere else. Kept for the page, by address.
  var cards = {}, cardTimer = null, cardFor = null;
  function cardHide() {
    clearTimeout(cardTimer);
    var c = document.getElementById('carte-personne');
    if (c) c.remove();
    if (cardFor) cardFor.removeAttribute('aria-describedby');
    cardFor = null;
  }
  function cardShow(b, html) {
    var old = document.getElementById('carte-personne');
    if (old) old.remove();
    var c = document.createElement('div');
    c.id = 'carte-personne';
    c.className = 'carte-personne';
    c.setAttribute('role', 'tooltip');
    c.innerHTML = html; // the front's own page, escaped by its template
    document.body.appendChild(c);
    var r = b.getBoundingClientRect(), w = c.offsetWidth, h = c.offsetHeight, top = r.bottom + 6;
    c.style.left = Math.max(8, Math.min(window.scrollX + r.left, window.scrollX + document.documentElement.clientWidth - w - 8)) + 'px';
    // The page does not scroll: without room under the address, the card goes over it.
    if (top + h > document.documentElement.clientHeight - 8 && r.top - 6 - h >= 8) top = r.top - 6 - h;
    c.style.top = (window.scrollY + top) + 'px';
    b.setAttribute('aria-describedby', 'carte-personne');
  }
  function cardAsk(b) {
    if (cardFor === b) return;
    cardHide();
    cardFor = b;
    cardTimer = setTimeout(function () {
      var a = (b.dataset.adresse || '').split('|')[0];
      if (!a) return;
      if (cards[a]) { if (cardFor === b) cardShow(b, cards[a]); return; }
      fetch(prefix + '/contacts/carte', { method: 'POST', credentials: 'same-origin', body: new URLSearchParams({ a: a }),
        headers: { 'X-CSRF-Token': document.body.dataset.csrf } })
        .then(function (r) { return r.ok ? r.text() : ''; })
        .then(function (t) { if (!t) return; cards[a] = t; if (cardFor === b) cardShow(b, t); })
        .catch(function () {});
    }, 450);
  }
  function cardLeave(e) {
    var to = e.relatedTarget;
    if (to && to.closest && (to.closest('#carte-personne') || (cardFor && cardFor.contains(to)))) return;
    cardHide();
  }
  document.addEventListener('mouseover', function (e) {
    var b = e.target.closest && e.target.closest('#lecture .adresse[data-adresse]');
    if (b) cardAsk(b);
  });
  document.addEventListener('focusin', function (e) {
    var b = e.target.closest && e.target.closest('#lecture .adresse[data-adresse]');
    if (b) cardAsk(b); else if (!(e.target.closest && e.target.closest('#carte-personne'))) cardHide();
  });
  document.addEventListener('mouseout', function (e) {
    if (e.target.closest && (e.target.closest('#lecture .adresse[data-adresse]') || e.target.closest('#carte-personne'))) cardLeave(e);
  });
  document.addEventListener('keydown', function (e) { if (e.key === 'Escape' && document.getElementById('carte-personne')) cardHide(); });
  document.addEventListener('click', function (e) { if (cardFor && !(e.target.closest && e.target.closest('#carte-personne'))) cardHide(); });
  document.addEventListener('htmx:beforeSwap', cardHide);
  // A record's photo: the image chosen is sent as it is, then the record shows again.
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-photo-choisir]');
    var input = b && b.parentNode.querySelector('input[data-photo-contact]');
    if (input) input.click();
  });
  document.addEventListener('change', function (e) {
    var input = e.target;
    if (!input.matches || !input.matches('input[data-photo-contact]') || !input.files.length) return;
    var file = input.files[0];
    fetch(input.dataset.photoContact, { method: 'POST', body: file, credentials: 'same-origin',
      headers: { 'X-CSRF-Token': document.body.dataset.csrf, 'Content-Type': file.type || 'application/octet-stream', 'HX-Request': 'true' } })
      .then(function (r) {
        return r.text().then(function (t) {
          if (r.ok) { window.htmx.swap('#lecture', t, { swapStyle: 'innerHTML' }); return; }
          announce(r.status === 413 || r.status === 415 || r.status === 422 ? t.trim() : T('The photo could not be saved.'));
        });
      })
      .catch(function () { announce(T('Cannot connect. Check the network, then try again.')); });
  });
  document.addEventListener('contextmenu', function (e) {
    if (!e.target.closest) return;
    var l = e.target.closest('.nav-ligne');
    var b = l && l.querySelector('[data-palette="dossier"]');
    if (b) { e.preventDefault(); b.click(); return; }
    var row = e.target.closest('a.ligne[data-conv]');
    var list = document.querySelector('.liste');
    if (row && list) { e.preventDefault(); openItPalette('', 'plus', '', row); }
  });

  // While a conversation is loading, the displayed action bar is still that of the
  // previous one: a key would act on the wrong message. It therefore waits for the new one.
  var keyPending = null;
  function press(key) {
    if (key === 'suppr') { askDeletion(); return; }
    var b = document.querySelector('[data-touche="' + key + '"]');
    if (b) b.click();
  }
  document.addEventListener('htmx:afterSettle', function (e) {
    if (keyPending === null || !e.detail.target || e.detail.target.id !== 'lecture') return;
    var t = keyPending;
    keyPending = null;
    press(t);
  });
  document.addEventListener('htmx:responseError', function () { keyPending = null; deletionsPending = 0; });
  document.addEventListener('htmx:sendError', function () { keyPending = null; deletionsPending = 0; });

  // Suppr (⌫ on a Mac) puts in the trash what is checked, otherwise the highlighted row. Not
  // the open mail: while the opening waits behind the arrows, it is not the same.
  var deletionInProgress = false, deletionsPending = 0;
  function rowDeletable() { return document.querySelector('.lignes .ligne.sel[data-conv]'); }
  function deleteItem() {
    if (deletionInProgress) { deletionsPending++; return; }
    var ticks = selection(), a = rowDeletable(), sending = null;
    if (ticks.length) {
      sending = act(ticks.join(','), document.querySelector('.liste').dataset.dossier, { op: 'trash' });
    } else if (a && window.htmx) {
      clearTimeout(openingDeferred);
      sending = window.htmx.ajax('POST', a.pathname + '/action' + a.search, { target: '#lecture', swap: 'innerHTML', source: document.body, values: { op: 'trash' } });
    }
    if (!sending) { deletionsPending = 0; return; }
    deletionInProgress = true;
    var end = function () {
      deletionInProgress = false;
      if (deletionsPending > 0) { deletionsPending--; deleteItem(); }
    };
    sending.then(end, end);
  }
  function askDeletion() {
    var ticks = selection(), a = rowDeletable();
    if (!ticks.length && !a) return;
    if (inTrash()) { askDestruction(ticks.length ? ticks : [a.dataset.conv]); return; }
    // From a search, a selection with some of the trash gets one question, the final one (definitif).
    if (searchedInTrash(ticks)) { deleteItem(); return; }
    var direct = false;
    try { direct = localStorage.getItem('front.suppr') === 'direct'; } catch (err) { /* it will ask */ }
    var d = document.getElementById('confirmer-suppr');
    if (direct || !d) { deleteItem(); return; }
    var subject = a && a.querySelector('.objet');
    document.getElementById('suppr-objet').textContent = ticks.length ? selected(ticks.length) : subject ? subject.textContent : '';
    document.getElementById('suppr-toujours').checked = false;
    d.returnValue = '';
    d.showModal();
    d.querySelector('button[type="submit"]').focus();
  }
  // In the trash the follow-up is final. It always asks, whatever Suppr is set to, and Annuler holds
  // the focus: a second press of the key, or Entrée, must not destroy anything.
  function inTrash() { return !!document.querySelector('.nav.on[data-dossier="trash"]'); }
  function searchedInTrash(ids) {
    var list = document.querySelector('.liste');
    return !!list && list.dataset.dossier === 'recherche' && ids.some(function (x) {
      var row = document.querySelector('#lignes a.ligne[data-conv="' + CSS.escape(x) + '"]');
      return !!row && row.dataset.dossierConv === mailTrash;
    });
  }
  // « 2 conversations seront supprimées définitivement, les 3 autres iront à la corbeille. »
  function finalWords(n, others) {
    var words = byMessage() ? Nf(n, '1 message will be deleted permanently', '%d messages will be deleted permanently')
      : Nf(n, '1 conversation will be deleted permanently', '%d conversations will be deleted permanently');
    if (!others) return words + '.';
    return words + ', ' + Nf(others, 'the other one will go to the trash', 'the other %d will go to the trash') + '.';
  }
  // From a search, a selection that has some of the trash: as Classic, that part is deleted for good
  // and the rest goes to the trash, once asked. The server said how many of each, and did nothing.
  document.addEventListener('definitif', function (e) {
    askDestruction(e.detail.ids.split(','), true, e.detail);
  });
  function destructionTargets(button) {
    var ticks = selection(), open = document.querySelector('#lecture .fil');
    if (button.dataset.convCible) return button.dataset.convCible.split(',');
    if (button.dataset.ouverte && open && ticks.indexOf(open.dataset.conv) < 0) return [open.dataset.conv];
    return ticks;
  }
  var destroying = null, mailTrash = '3';
  function askDestruction(ids, listOnly, search) {
    var d = document.getElementById('confirmer-destruction');
    if (!d || !ids.length) return;
    var row = ids.length === 1 && document.querySelector('.ligne[data-conv="' + CSS.escape(ids[0]) + '"] .objet');
    var open = ids.length === 1 && document.querySelector('#lecture .fil[data-conv="' + CSS.escape(ids[0]) + '"] h2');
    document.getElementById('destruction-objet').textContent = search ? finalWords(search.n, search.autres)
      : ids.length > 1 ? selected(ids.length) : (row || open || { textContent: '' }).textContent;
    destroying = { ids: ids, listOnly: !!listOnly, search: !!search };
    d.returnValue = '';
    d.showModal();
    d.querySelector('[data-action="fermer-dialogue"]').focus();
  }
  var destructionBox = document.getElementById('confirmer-destruction');
  if (destructionBox) {
    destructionBox.addEventListener('close', function () {
      var aim = destroying;
      destroying = null;
      if (destructionBox.returnValue !== 'oui' || !aim) return;
      if (aim.search) { act(aim.ids.join(','), 'recherche', { op: 'trash', definitif: '1' }); return; }
      if (aim.ids.length > 1 || aim.listOnly) { act(aim.ids.join(','), mailTrash, { op: 'delete' }); return; }
      clearTimeout(openingDeferred);
      window.htmx.ajax('POST', prefix + '/d/' + mailTrash + '/m/' + encodeURIComponent(aim.ids[0]) + '/action',
        { target: '#lecture', swap: 'innerHTML', source: document.body, values: withList({ op: 'delete' }) });
    });
  }
  var confirmation = document.getElementById('confirmer-suppr');
  if (confirmation) {
    confirmation.addEventListener('close', function () {
      if (confirmation.returnValue !== 'oui') return;
      if (document.getElementById('suppr-toujours').checked) {
        try { localStorage.setItem('front.suppr', 'direct'); } catch (err) { /* it will ask again */ }
      }
      deleteItem();
    });
  }

  var waitingG = false;
  document.addEventListener('keydown', function (e) {
    var input = e.target.closest('input:not([type="checkbox"]), textarea, select, [contenteditable="true"]');
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      openItPalette('');
      return;
    }
    // ⌘P with a conversation, a record or a task open prints it, not the application around it.
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'p' && !document.querySelector('dialog[open]')) {
      var printing = document.querySelector('#lecture [data-imprimer]');
      if (printing) { e.preventDefault(); window.open(printing.href, '_blank', 'noopener'); }
      return;
    }
    var compose = document.getElementById('redaction');
    // An open form keeps control, even if the focus has left its fields: a navigation key
    // would replace it, and the input would be lost. Escape counts as Annuler.
    var form = document.querySelector('#lecture .form-contact');
    if (form && !document.querySelector('dialog[open]')) {
      if (e.key === 'Escape') {
        var cancel = form.querySelector('[data-annuler-form]');
        if (cancel) { e.preventDefault(); cancel.click(); }
      }
      if (!e.metaKey && !e.ctrlKey) return;
    }
    // Nothing acts behind an open dialog; Escape and Enter belong to the dialog itself.
    if (input || e.metaKey || e.ctrlKey || e.altKey || document.querySelector('dialog[open]') || (compose && !compose.hidden)) return;
    // The account turned the shortcuts of a single key off (WCAG 2.1.4), which the server says in a cookie: no letter, digit or sign typed
    // alone does anything. The space bar (it scrolls what is read), the keys that are not characters (arrows, Escape, Delete…) and
    // the combinations above stay.
    if (e.key.length === 1 && e.key !== ' ' && /(?:^|; )front_touches=off(?:;|$)/.test(document.cookie)) return;
    // G then a letter: go to a folder. G then L: choose a label. G then a digit: a module, in the
    // order of the bar; G then R: the settings.
    if (waitingG) {
      waitingG = false;
      // The settings have no bar: the addresses, not its links.
      var place = { 1: '/', 2: '/agenda', 3: '/contacts', 4: '/fichiers', 5: '/taches', r: '/reglages' }[e.key.toLowerCase()];
      // A module the source does not hold has no shortcut either: the page says which on its body (the settings have no bar to read).
      if (place && (document.body.dataset.sansModule || '').split(' ').indexOf(e.key) >= 0) place = '';
      if (place) { e.preventDefault(); location.href = prefix + place; return; }
      var target = { i: 'inbox', s: 'flag', b: 'draft', e: 'sent', a: 'archive', j: 'junk', c: 'trash' }[e.key.toLowerCase()];
      if (e.key.toLowerCase() === 'l') { e.preventDefault(); openItPalette('', 'etiquettes'); return; }
      var link = target && document.querySelector('.nav[data-dossier="' + target + '"]');
      if (link) { e.preventDefault(); link.click(); }
      return;
    }
    if (e.key === 'g') { waitingG = true; setTimeout(function () { waitingG = false; }, 1200); return; }
    // A letter whatever its case: Caps Lock does not change the key, Maj does (Maj+J, Maj+X).
    switch (e.key.length === 1 ? e.key.toLowerCase() : e.key) {
      case 'j': if (e.shiftKey) moveUnread(1); else move(1); break;
      case 'k': if (e.shiftKey) moveUnread(-1); else move(-1); break;
      case 'ArrowDown': if (e.shiftKey ? extend(1) : move(1)) e.preventDefault(); break;
      case 'ArrowUp': if (e.shiftKey ? extend(-1) : move(-1)) e.preventDefault(); break;
      case 'PageDown': if (move(pageOfRows())) e.preventDefault(); break;
      case 'PageUp': if (move(-pageOfRows())) e.preventDefault(); break;
      case 'Home': if (move(-Infinity)) e.preventDefault(); break;
      case 'End': if (move(Infinity)) e.preventDefault(); break;
      case ' ': {
        // The arrows go to the list: the space bar scrolls what is being read.
        var reading = document.getElementById('lecture');
        if (reading && !e.target.closest('button, summary')) { e.preventDefault(); reading.scrollBy({ top: (e.shiftKey ? -0.85 : 0.85) * reading.clientHeight }); }
        break;
      }
      case 'x': {
        if (e.shiftKey) {
          // Every row of the list ticked, or none if they all were: the blanks are read first.
          var tickAll = function () {
            var boxes = document.querySelectorAll('[data-coche]');
            var all = boxes.length && Array.prototype.every.call(boxes, function (c) { return c.checked; });
            boxes.forEach(function (c) { c.checked = !all; });
            updateSelection();
          };
          if (!readGaps(Array.prototype.slice.call(document.querySelectorAll('#lignes li.trou')), tickAll)) tickAll();
          break;
        }
        var current = document.querySelector('.ligne.sel');
        var ticked = current && current.parentElement.querySelector('[data-coche]');
        if (ticked) { ticked.checked = !ticked.checked; updateSelection(); }
        break;
      }
      case 'Escape':
        if (selection().length) {
          document.querySelectorAll('.coche:checked').forEach(function (c) { c.checked = false; });
          updateSelection();
        }
        break;
      case 'Delete':
      case 'Backspace':
        if (e.shiftKey || !document.querySelector('.liste[data-dossier]')) break;
        e.preventDefault();
        // Holding the key down must not empty the box.
        if (e.repeat) break;
        if (document.querySelector('.ligne.htmx-request')) keyPending = 'suppr'; else askDeletion();
        break;
      case '?': e.preventDefault(); location.href = prefix + '/reglages/aide'; break;
      case '!':
        if (keyOnSelection('!')) { e.preventDefault(); break; }
        if (document.querySelector('.ligne.htmx-request')) { e.preventDefault(); keyPending = '!'; break; }
        if (document.querySelector('[data-touche="!"]')) { e.preventDefault(); press('!'); }
        break;
      case 'n': walkThread(1); break;
      case 'p': walkThread(-1); break;
      case '/': e.preventDefault(); openItPalette(''); break;
      default:
        // Page keys: C compose, R A F reply, E S U L V # on the open conversation.
        if (e.key.length !== 1 || !/[a-z;#]/i.test(e.key)) return;
        var key = e.key.toLowerCase();
        if (keyOnSelection(key)) { e.preventDefault(); return; }
        if (document.querySelector('.ligne.htmx-request')) { e.preventDefault(); keyPending = key; return; }
        if (document.querySelector('[data-touche="' + key + '"]')) { e.preventDefault(); press(key); }
    }
  });
})();
