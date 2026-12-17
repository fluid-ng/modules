// zcs-ng (front project) — the little JavaScript that htmx does not cover: theme, keyboard
// shortcuts, ⌘K palette. No framework, no dependency. Everything works without this file:
// links and forms remain real links and real forms.
(function () {
  'use strict';

  // Theme: system preference by default, explicit choice remembered in this browser.
  var root = document.documentElement;
  root.classList.add('js'); // what only makes sense with JavaScript is displayed under .js
  // htmx no longer keeps pages (see htmx-config): those from earlier versions held mail and calendars
  // in clear, for the next account on this browser.
  try { localStorage.removeItem('htmx-history-cache'); } catch (e) { /* nothing was stored */ }
  try {
    if (localStorage.getItem('front.densite') === 'compacte') root.dataset.densite = 'compacte';
  } catch (e) { /* storage unavailable: default density */ }
  try {
    var folded = localStorage.getItem('front.replie');
    if (folded) root.dataset.replie = folded;
  } catch (e) { /* storage unavailable: everything is expanded */ }
  try {
    var t = localStorage.getItem('front.theme');
    if (t === 'dark' || t === 'light') { root.dataset.theme = t; rememberTheme(t); }
  } catch (e) { /* storage unavailable: we keep the system preference */ }

  // A body's iframe has no script: the server must serve it from the start in the chosen
  // theme, otherwise it displays for a moment in the system's.
  function rememberTheme(value) { document.cookie = 'front_theme=' + value + '; path=/; max-age=31536000; SameSite=Lax'; }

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
    var code = e.detail.xhr ? e.detail.xhr.status : 0;
    announce(code === 404 ? 'Cet élément n’existe plus.' : code === 422 || code === 403 ? e.detail.xhr.responseText : 'Le serveur n’a pas pu répondre. Réessayez dans un instant.');
  });
  document.addEventListener('htmx:afterRequest', function (e) {
    var a = e.detail.elt && e.detail.elt.dataset && e.detail.elt.dataset.annonce;
    if (a && e.detail.successful) announce(a);
  });
  document.addEventListener('htmx:sendError', function () {
    announce('Connexion impossible. Vérifiez le réseau, puis réessayez.');
  });

  // List rows: J / K move the selection and open the conversation.
  function rows() { return Array.prototype.slice.call(document.querySelectorAll('[data-ligne]')); }
  function mark(a) {
    rows().forEach(function (x) { x.classList.remove('sel'); x.removeAttribute('aria-current'); });
    a.classList.add('sel');
    a.setAttribute('aria-current', 'true');
  }
  // Going back restores the page snapshot: the highlighted row there is the one from back then.
  document.addEventListener('htmx:historyRestore', function () {
    var here = location.pathname + location.search;
    var a = rows().filter(function (x) { return x.getAttribute('href') === here; })[0];
    if (a) mark(a);
    setTimeout(monitor, 0); // the snapshot has the age of the page: list and counters update
  });
  // The row follows the key right away; it opens only when stopped. Opening marks as read:
  // going down a list must not mark everything flown over.
  var openingDeferred = null;
  function move(step) {
    var l = rows();
    if (!l.length) return false;
    var i = l.findIndex(function (a) { return a.classList.contains('sel'); });
    i = Math.max(0, Math.min(l.length - 1, i + step));
    mark(l[i]);
    // Focus follows the highlight: otherwise Enter reopens the row that was clicked earlier.
    var focused = document.activeElement;
    if (focused && focused.closest && focused.closest('[data-ligne]')) l[i].focus({ preventScroll: true });
    l[i].scrollIntoView({ block: 'nearest' });
    clearTimeout(openingDeferred);
    var recipient = l[i];
    openingDeferred = setTimeout(function () { recipient.click(); }, 180);
    return true;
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
    document.getElementById('lot-nb').textContent = n + (n > 1 ? ' sélectionnées' : ' sélectionnée');
    var l = document.getElementById('lignes');
    if (l) l.classList.toggle('choix', n > 0);
  }
  function onSelection(op) {
    return act(selection().join(','), document.querySelector('.liste').dataset.dossier, { op: op });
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
    var unread = document.querySelector('.lignes li:has(.coche:checked) .ligne.nonlu');
    if (key === '#' && inTrash()) { askDestruction(selection()); return true; }
    var op = { e: 'archive', s: 'flag', u: unread ? 'read' : '!read', '#': 'trash' }[key];
    if (op) onSelection(op);
    return !!op;
  }
  var lastTicked = null;
  document.addEventListener('click', function (e) {
    var c = e.target.closest('[data-coche]');
    if (!c) return;
    if (e.shiftKey && lastTicked && lastTicked.isConnected) {
      var all = Array.prototype.slice.call(document.querySelectorAll('[data-coche]'));
      var a = all.indexOf(lastTicked), b = all.indexOf(c);
      all.slice(Math.min(a, b), Math.max(a, b) + 1).forEach(function (x) { x.checked = c.checked; });
    }
    lastTicked = c;
    updateSelection();
  });
  function act(ids, folder, values) {
    if (!window.htmx || !ids) return null;
    values.liste = '1';
    return window.htmx.ajax('POST', prefix + '/d/' + encodeURIComponent(folder) + '/m/' + ids + '/action' + location.search,
      { target: '#lecture', swap: 'innerHTML', source: document.body, values: values });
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
    leftovers.forEach(function (n) { n.parentNode.removeChild(n); });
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
    reconcile(target, received);
    // Like a replacement: an action empties the selection, and the batch bar follows.
    if (target.id === 'lignes') target.querySelectorAll('[data-coche]').forEach(function (c) { c.checked = false; });
    e.detail.shouldSwap = false;
  });
  // What is open travels with each action: a selection must not close the reading.
  document.addEventListener('htmx:configRequest', function (e) {
    if (!/\/action(\?|$)/.test(e.detail.path)) return;
    var f = document.querySelector('#lecture .fil');
    if (f) e.detail.parameters.ouverte = f.dataset.conv;
    var l = document.querySelector('.liste');
    if (l && l.dataset.requete) e.detail.parameters.r = l.dataset.requete;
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

  // Undo: what left the folder returns to it.
  var said = { archive: 'archivée', trash: 'supprimée', spam: 'marquée comme indésirable', '!spam': 'remise en boîte de réception', move: 'déplacée' };
  document.addEventListener('detruit', function (e) {
    var n = e.detail.n;
    announce(n > 1 ? n + ' conversations supprimées définitivement.' : 'Conversation supprimée définitivement.');
  });
  document.addEventListener('annuler', function (e) {
    var d = e.detail;
    var n = d.ids.split(',').length;
    // The event precedes the screen update: what is open is still the conversation.
    var f = document.querySelector('#lecture .fil');
    var opened = f && f.dataset.conv === d.ids;
    announce(n > 1 ? n + ' conversations ' + said[d.op] + 's.' : 'Conversation ' + said[d.op] + '.', 'Annuler', function () {
      var values = { op: 'restaurer', cible: d.dossier };
      if (opened) values.rouvrir = '1';
      act(d.ids, d.dossier, values);
    });
  });

  // Dragging one or several conversations onto a folder, a label, or Suivis.
  var TYPE_SWIPE = 'application/x-front-conversations';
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
    e.dataTransfer.effectAllowed = 'move';
    var subject = a.querySelector('.objet');
    window.frontDragGhost(e, ids.length > 1 ? ids.length + ' conversations' : subject ? subject.textContent : '1 conversation');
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
    });
  });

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
  function followPage() {
    var zone = document.querySelector('[data-suivi]');
    if (!zone || !canFollow()) return;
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

  // The server says when the mailbox changes. Changes come in bursts: one refresh is enough.
  // Only a visible tab listens. A hidden one shows nothing new anyway (see surveiller), and each
  // stream holds one of the browser's six connections to a host and one of Zimbra's five sessions
  // for an account: a few tabs would otherwise push each other out.
  var stream = null;
  function stopListening() {
    if (stream) stream.close();
    stream = null;
  }
  function listenForChanges() {
    if (refreshPace || stream || document.hidden || !window.EventSource || !document.querySelector('.liste, [data-suivi]')) return;
    var saved = null;
    try { saved = sessionStorage.getItem('front.session'); } catch (e) { /* a new one will do */ }
    var source = new EventSource(prefix + '/evenements' + (saved ? '?session=' + encodeURIComponent(saved) : ''));
    stream = source;
    var pending = null;
    source.addEventListener('session', function (e) {
      try { sessionStorage.setItem('front.session', e.data); } catch (err) { /* a new one will do */ }
    });
    source.addEventListener('change', function () {
      clearTimeout(pending);
      pending = setTimeout(catchUp, 300);
    });
    source.addEventListener('end', stopListening);
  }
  listenForChanges();
  // Coming back to the tab, after the editor for instance, shows the present.
  window.addEventListener('focus', catchUp);
  document.addEventListener('visibilitychange', function () {
    if (document.hidden) stopListening(); else listenForChanges();
    catchUp();
  });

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
  var invites = { 'dossiers-fichiers': 'Choisir le dossier…', 'joindre-fichiers': 'Chercher un fichier à joindre…', etiqueter: 'Choisir une étiquette, ou taper un nom pour la créer…', etiquettes: 'Aller à l’étiquette…', deplacer: 'Déplacer vers…', carnets: 'Déplacer vers…', listes: 'Déplacer vers…' };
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
    var tag = document.getElementById('fil-etiquette');
    document.getElementById('palette-tag').value = tag && mode && !picked.length ? tag.dataset.tags : '';
    if (!mode && list) document.getElementById('palette-dossier').value = list.dataset.dossier || list.dataset.dossierFichiers || '';
    if (target) document.getElementById('palette-dossier').value = target;
    document.getElementById('palette-adresse').value = address || '';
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

  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-action="theme"]');
    if (b) {
      toggleTheme();
      if (palette && palette.open) palette.close();
      return;
    }
    if (e.target.closest('[data-action="tiroir"]')) { drawer(); return; }
    if (e.target.closest('[data-action="imprimer"]')) {
      var body = e.target.closest('.msg').querySelector('iframe[data-corps]');
      if (body && body.contentWindow) body.contentWindow.print(); else window.print();
      return;
    }
    var chosen = e.target.closest('[data-ligne]');
    if (chosen && !e.defaultPrevented) mark(chosen);
    if (e.target.closest('[data-action="importer"]')) {
      var imp = document.getElementById('import-vcf');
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
    var renameFile = e.target.closest('[data-action="fichier-renommer"]');
    if (renameFile) { dialogFolder('fichier-renommer', '', renameFile.dataset.nom, renameFile.dataset.url); return; }
    var newDoc = e.target.closest('[data-action="fichiers-document"]');
    if (newDoc) { dialogFolder('fichiers-document', newDoc.dataset.id, '', prefix + '/fichiers/d/' + encodeURIComponent(newDoc.dataset.id) + '/creer?genre=' + newDoc.dataset.genre); return; }
    var dos = e.target.closest('[data-action^="dossier"], [data-action^="etiquette"], [data-action="carnet"], [data-action="agenda"], [data-action="taches-liste"], [data-action="fichiers-dossier"]');
    if (dos) {
      if (palette && palette.open) palette.close();
      if (dos.dataset.action === 'dossier-partager') openItShare(dos.dataset.id);
      else dialogFolder(dos.dataset.action, dos.dataset.id || '', dos.dataset.nom || '');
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
    var destruction = e.target.closest('[data-action="conversation-detruire"]');
    if (destruction) {
      if (palette && palette.open) palette.close();
      askDestruction(destructionTargets(destruction), !!destruction.dataset.liste);
      return;
    }
    var pal = e.target.closest('[data-palette]');
    if (pal) { openItPalette('', pal.dataset.palette, pal.dataset.id); return; }
    var under = e.target.closest('[data-action^="palette-"]');
    if (under) { openItPalette('', under.dataset.action.slice(8), '', paletteRow); return; }
    if (e.target.closest('[data-ferme-palette]') && palette) { palette.close(); return; }
    var ap = e.target.closest('[data-apercu]');
    if (ap) {
      var box = document.getElementById('apercu');
      if (box) {
        e.preventDefault();
        box.querySelector('img').src = ap.href;
        box.querySelector('img').alt = ap.querySelector('.pj-nom').textContent;
        box.showModal();
      }
      return;
    }
    var d = e.target.closest('[data-action="deplier"]');
    if (d) {
      var thread = Array.prototype.slice.call(document.querySelectorAll('#lecture details.msg'));
      var allOpened = thread.every(function (m) { return m.open; });
      thread.forEach(function (m) { m.open = !allOpened; });
      d.firstChild.textContent = allOpened ? 'Tout déplier' : 'Tout replier';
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
    } catch (e) { /* idem */ }
  }
  function showBody(f) { prepareBody(f); f.classList.add('pret'); }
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
  document.addEventListener('htmx:afterSwap', function (e) {
    watchBody();
    if (e.detail.target && e.detail.target.id === 'lecture') e.detail.target.scrollTop = 0;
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
    'dossier': { titre: 'Nom du dossier', bouton: 'Créer' },
    'dossier-sous': { titre: 'Nom du sous-dossier', bouton: 'Créer' },
    'dossier-renommer': { titre: 'Nouveau nom', bouton: 'Renommer', suite: '/renommer' },
    'etiquette': { titre: 'Nom de l’étiquette', bouton: 'Créer', base: '/etiquettes' },
    'carnet': { titre: 'Nom du carnet', bouton: 'Créer', base: '/contacts/carnets' },
    'agenda': { titre: 'Nom de l’agenda', bouton: 'Créer', base: '/agenda/agendas' },
    'taches-liste': { titre: 'Nom de la liste', bouton: 'Créer', base: '/taches/listes' },
    'fichiers-dossier': { titre: 'Nom du dossier', bouton: 'Créer', base: '/fichiers/d', suite: '/dossier' },
    'fichiers-document': { titre: 'Nom du document', bouton: 'Créer', base: '/fichiers/d', suite: '/creer' },
    'fichier-renommer': { titre: 'Nouveau nom', bouton: 'Renommer' },
    'etiquette-renommer': { titre: 'Nouveau nom', bouton: 'Renommer', base: '/etiquettes', suite: '/renommer' }
  };
  var confirmationsFolder = {
    'dossier-supprimer': { op: 'trash', bouton: 'Supprimer', texte: ' et son contenu iront à la corbeille. Vous pourrez les y retrouver.' },
    'dossier-restaurer': { op: 'restaurer', bouton: 'Restaurer', texte: ' quittera la corbeille, avec son contenu.' },
    'dossier-detruire': { op: 'delete', bouton: 'Supprimer définitivement', danger: true, texte: ' et son contenu seront supprimés définitivement. Cela ne s’annule pas.' },
    'dossier-jeter': { op: 'trash', bouton: 'Supprimer', texte: ' et son contenu seront mis à la corbeille.' },
    'dossier-retirer': { op: 'retirer', bouton: 'Retirer', texte: ' quittera votre liste. Rien ne change chez son propriétaire.' },
    'dossier-vider': { op: 'empty', bouton: 'Vider', danger: true, avant: 'Tout le contenu de ', texte: ' sera supprimé définitivement. Cela ne s’annule pas.' },
    'fichier-detruire': { op: 'delete', bouton: 'Supprimer définitivement', danger: true, texte: ' sera supprimé définitivement, avec toutes ses versions. Cela ne s’annule pas.' },
    'contact-detruire': { op: 'delete', bouton: 'Supprimer définitivement', danger: true, texte: ' sera supprimé définitivement. Cela ne s’annule pas.' },
    'etiquette-supprimer': { bouton: 'Supprimer', danger: true, base: '/etiquettes', suite: '/supprimer', avant: 'L’étiquette ', texte: ' sera retirée de tous ses messages. Les messages restent.' }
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
    if (b) window.frontConfirmer(b.dataset.texte, 'Vider', b.dataset.adresse);
  });
  function openItShare(id) {
    var d = document.getElementById('partage');
    if (!d || !window.htmx) return;
    document.getElementById('partage-contenu').textContent = '';
    d.showModal();
    window.htmx.ajax('GET', prefix + '/partage/' + encodeURIComponent(id), { target: '#partage-contenu', swap: 'innerHTML', source: document.body });
  }
  function dialogFolder(action, id, displayName, address) {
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
    text.textContent = conf ? (conf.avant || '') + '« ' + displayName + ' »' + conf.texte : '';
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
      return r.text().then(function (t) { refusal(r.status === 422 ? t : 'Le serveur n’a pas pu répondre. Réessayez dans un instant.'); });
    }).catch(function () { refusal('Connexion impossible. Vérifiez le réseau, puis réessayez.'); });
  });
  // Choosing a .vcf file sends it: there is nothing else to fill in.
  document.addEventListener('change', function (e) {
    if (e.target.matches && e.target.matches('#import-vcf input[type="file"]')) e.target.form.submit();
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
    var direct = false;
    try { direct = localStorage.getItem('front.suppr') === 'direct'; } catch (err) { /* it will ask */ }
    var d = document.getElementById('confirmer-suppr');
    if (direct || !d) { deleteItem(); return; }
    var subject = a && a.querySelector('.objet');
    document.getElementById('suppr-objet').textContent = ticks.length ? ticks.length + (ticks.length > 1 ? ' conversations sélectionnées' : ' conversation sélectionnée') : subject ? subject.textContent : '';
    document.getElementById('suppr-toujours').checked = false;
    d.returnValue = '';
    d.showModal();
    d.querySelector('button[type="submit"]').focus();
  }
  // In the trash the follow-up is final. It always asks, whatever Suppr is set to, and Annuler holds
  // the focus: a second press of the key, or Entrée, must not destroy anything.
  function inTrash() { return !!document.querySelector('.nav.on[data-dossier="trash"]'); }
  function destructionTargets(button) {
    var ticks = selection(), open = document.querySelector('#lecture .fil');
    if (button.dataset.convCible) return button.dataset.convCible.split(',');
    if (button.dataset.ouverte && open && ticks.indexOf(open.dataset.conv) < 0) return [open.dataset.conv];
    return ticks;
  }
  var destroying = null, mailTrash = '3';
  function askDestruction(ids, listOnly) {
    var d = document.getElementById('confirmer-destruction');
    if (!d || !ids.length) return;
    var row = ids.length === 1 && document.querySelector('.ligne[data-conv="' + CSS.escape(ids[0]) + '"] .objet');
    var open = ids.length === 1 && document.querySelector('#lecture .fil[data-conv="' + CSS.escape(ids[0]) + '"] h2');
    document.getElementById('destruction-objet').textContent = ids.length > 1 ? ids.length + ' conversations sélectionnées' : (row || open || { textContent: '' }).textContent;
    destroying = { ids: ids, listOnly: !!listOnly };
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
      if (aim.ids.length > 1 || aim.listOnly) { act(aim.ids.join(','), mailTrash, { op: 'delete' }); return; }
      clearTimeout(openingDeferred);
      window.htmx.ajax('POST', prefix + '/d/' + mailTrash + '/m/' + encodeURIComponent(aim.ids[0]) + '/action' + location.search,
        { target: '#lecture', swap: 'innerHTML', source: document.body, values: { op: 'delete' } });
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
    // G then a letter: go to a folder. G then L: choose a label.
    if (waitingG) {
      waitingG = false;
      var target = { i: 'inbox', s: 'flag', b: 'draft', e: 'sent', a: 'archive', j: 'junk', c: 'trash' }[e.key.toLowerCase()];
      if (e.key.toLowerCase() === 'l') { e.preventDefault(); openItPalette('', 'etiquettes'); return; }
      var link = target && document.querySelector('.nav[data-dossier="' + target + '"]');
      if (link) { e.preventDefault(); link.click(); }
      return;
    }
    if (e.key === 'g') { waitingG = true; setTimeout(function () { waitingG = false; }, 1200); return; }
    switch (e.key) {
      case 'j': move(1); break;
      case 'k': move(-1); break;
      case 'ArrowDown': if (move(1)) e.preventDefault(); break;
      case 'ArrowUp': if (move(-1)) e.preventDefault(); break;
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
