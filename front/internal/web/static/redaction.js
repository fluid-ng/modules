// SPDX-License-Identifier: AGPL-3.0-or-later
// fluid-ng (front project) — compose: recipients as badges, completion, HTML editor with Classic's bar,
// attachments, draft saved as you go, send cancellable for 10 seconds.
//
// Deferred send is played out here: during the 10 s, the form stays in the page, hidden, and the
// message has not left. A draft is saved beforehand: if the browser dies, nothing is
// lost. If one leaves the page, the send goes out immediately (sendBeacon).
(function () {
  'use strict';

  var SEND_DELAY = 10000;
  var DRAFT_DELAY = 3000;
  var WATCH_DELAY = 500; // the page reads the editing frame this often (see setupFrame)
  var bodyPage = document.body;
  var prefix = bodyPage.dataset.prefixe || '';
  function csrf() { return bodyPage.dataset.csrf; }
  function announce(t, a, f, d) { if (window.frontAnnoncer) window.frontAnnoncer(t, a, f, d); }

  function panel() { return document.getElementById('redaction'); }
  // Not form.id: the form has a field named « id », and that is what the property would return.
  function isPanel(form) { return form.dataset.envoi === 'redaction'; }
  var timerDraft = null;
  var modified = false;
  var sendsInProgress = 0;
  var sendingPending = null; // { donnees, url, form, minuteur }

  // Every request that writes goes through front.js (fetch, in front.js): the account of the page, the
  // renewal of the token after a refusal. Here, only what is the composer's.
  function post(url, data, keepalive) {
    return fetch(url, { method: 'POST', body: data, credentials: 'same-origin', keepalive: !!keepalive,
      headers: { 'X-CSRF-Token': csrf(), 'X-Front': '1' } });
  }
  // A request that must not die with the page (keepalive) is bounded by the browser to 64 KiB for all that are in flight (Fetch,
  // 4.5), counted in octets: UTF-8 for a text, and the multipart's own envelope for each field. Only what fits with room to spare
  // goes so; the rest goes as it did.
  var KEEPALIVE_MAX = 40000;
  function fitsKeepalive(data) {
    var n = 0, enc = new TextEncoder();
    data.forEach(function (v, k) { n += 200 + enc.encode(k).length + (typeof v === 'string' ? enc.encode(v).length : 1e6); });
    return n < KEEPALIVE_MAX;
  }
  // randomToken names a sending, for the server to know the one it has made already.
  function randomToken() {
    var b = new Uint8Array(16);
    crypto.getRandomValues(b);
    return Array.prototype.map.call(b, function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
  }

  // The copy of what a refused sending or draft held, kept in this tab with the account that wrote it:
  // the text is not lost when the page goes. Never in localStorage, never sent anywhere.
  var COPY = 'front.secours';
  function keepCopy(form) {
    if (!form || !form.isConnected) return;
    try {
      prepare(form);
      var rcp = [];
      form.querySelectorAll('input[name="a"], input[name="cc"], input[name="cci"]').forEach(function (i) { if (i.value) rcp.push(i.value); });
      var subject = form.querySelector('[name="objet"]');
      var plain = isPlain(form);
      var body = plain ? (form.querySelector('#r-brut') || {}).value : (form.querySelector('#r-corps') || {}).value;
      sessionStorage.setItem(COPY, JSON.stringify({ compte: bodyPage.dataset.compte || '', objet: subject ? subject.value : '', a: rcp, plain: plain, corps: body || '' }));
    } catch (e) { /* no storage: the text stays on screen */ }
  }
  function clearCopy() { try { sessionStorage.removeItem(COPY); } catch (e) { /* nothing was kept */ } }
  // Signing out takes the copy with it: the next account on this tab must not find it (nor see it).
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (f && f.getAttribute && /\/deconnexion$/.test(f.getAttribute('action') || '')) clearCopy();
  }, true);
  // A composer opened again in this tab, by the same account, takes the text back: no gesture.
  function restoreCopy() {
    var form = panel();
    var raw = null;
    try { raw = sessionStorage.getItem(COPY); } catch (e) { return; }
    if (!form || !raw || form.dataset.recupere) return;
    var c = null;
    try { c = JSON.parse(raw); } catch (e) { clearCopy(); return; }
    if (!c || c.compte !== (bodyPage.dataset.compte || '')) { clearCopy(); return; }  // another account: never given back
    if (hasContent(form)) return;
    form.dataset.recupere = '1';
    var subject = form.querySelector('[name="objet"]');
    if (subject && c.objet) subject.value = c.objet;
    var put = function () {
      var text = c.plain ? c.corps : new DOMParser().parseFromString(c.corps || '', 'text/html').body.textContent;
      if (isPlain(form)) {
        var t = form.querySelector('#r-brut');
        if (t && text) t.value = text;
        return true;
      }
      var ed = editorOf(form);
      if (!ed) return false;
      if (!c.corps) return true;
      if (!c.plain) { ed.innerHTML = c.corps; return true; }
      ed.textContent = '';
      text.split('\n').forEach(function (line) {
        var p = ed.ownerDocument.createElement('p');
        p.textContent = line;
        ed.appendChild(p);
      });
      return true;
    };
    if (!put()) setTimeout(put, 400); // the editor is ready at once, or a moment later
    modified = true;
    var names = c.a.map(function (x) { var i = x.indexOf('|'), name = i < 0 ? '' : x.slice(i + 1); return name || (i < 0 ? x : x.slice(0, i)); }).join(', ');
    announce(c.a.length ? Tf('The text of the message that did not go is back; add the recipients again: %s. The attachments and the images do not come back.', names)
      : T('The text of the message that did not go is back. The attachments and the images do not come back.'));
  }
  document.addEventListener('htmx:afterSettle', function () { if (panel()) setTimeout(restoreCopy, 50); });
  setTimeout(function () { if (panel()) restoreCopy(); }, 300); // a composer that the page opens itself

  // Plain text: the textarea is the body, sent as is; the HTML editor stays out of the form.
  function isPlain(form) { var f = form.querySelector('#r-format'); return !!f && f.value === 'texte'; }
  // The editor lives in a frame of its own (docs/editeur-html.md): its document allows the styles
  // of the text, the page's does not. The page drives it, and nothing runs inside it. The text the
  // composer opens with waits in an inert <template> until the frame is ready.
  function frameOf(form) { return form ? form.querySelector('#r-cadre') : null; }
  // editorOf is the frame's body once it holds the text; null before.
  function editorOf(form) {
    var f = frameOf(form);
    var d = f && f.contentDocument;
    return d && d.body && d.body.classList.contains('zone') && d.body.dataset.pret ? d.body : null;
  }
  // htmlOf reads the text, from the frame or, before it is ready, from what it will receive.
  function htmlOf(form) {
    if (inSource(form)) return withImages(form, sourceOf(form).value);
    var ed = editorOf(form);
    if (ed) return ed.innerHTML;
    var t = form.querySelector('#r-initial');
    return t ? t.innerHTML : '';
  }
  // inert parses HTML in a <template>: an image read there is not fetched.
  function inert(html) {
    var t = document.createElement('template');
    t.innerHTML = html;
    return t;
  }
  // The editor's body joins the form before any read.
  function prepare(form) {
    if (frameOf(form)) form.querySelector('#r-corps').value = isPlain(form) ? '' : bodyOut(form);
    form.querySelectorAll('.fld[data-champ] input[role="combobox"]').forEach(function (c) { validate(c); });
  }
  // The body as it leaves: an image put in from the computer is called by its Content-ID, and its
  // upload rides along in a field of its own (« image »). The editor keeps showing it from its data:
  // address. One still uploading stays out.
  function bodyOut(form) {
    var copy = inert(htmlOf(form));
    var fields = form.querySelector('#r-images');
    if (fields) fields.textContent = '';
    copy.content.querySelectorAll('img[data-cid]').forEach(function (img) {
      if (!img.dataset.depot) { img.remove(); return; }
      if (fields && !fields.querySelector('input[data-cid="' + CSS.escape(img.dataset.cid) + '"]')) {
        var input = document.createElement('input');
        input.type = 'hidden';
        input.name = 'image';
        input.dataset.cid = img.dataset.cid;
        input.value = 'a=' + encodeURIComponent(img.dataset.depot) + '&c=' + encodeURIComponent(img.dataset.cid);
        fields.append(input);
      }
      img.setAttribute('src', 'cid:' + img.dataset.cid);
      ['data-cid', 'data-depot', 'class'].forEach(function (n) { img.removeAttribute(n); });
    });
    // What the bar's commands leave: Chrome empties a style it takes off (style=""), and a
    // « Par défaut » leaves its element without any attribute, which then does nothing.
    copy.content.querySelectorAll('[style=""]').forEach(function (el) { el.removeAttribute('style'); });
    copy.content.querySelectorAll('font, span').forEach(function (el) {
      if (!el.attributes.length) el.replaceWith.apply(el, Array.prototype.slice.call(el.childNodes));
    });
    return copy.innerHTML;
  }
  function hasContent(form) {
    var written = '';
    if (isPlain(form)) {
      written = form.querySelector('#r-brut').value;
      var cut = written.indexOf('-- \n');
      if (cut >= 0) written = written.slice(0, cut); // the signature alone is not content
    } else {
      var withoutSignature = inert(htmlOf(form)).content;
      withoutSignature.querySelectorAll('.signature').forEach(function (s) { s.remove(); });
      written = withoutSignature.textContent + (withoutSignature.querySelector('img') ? 'image' : '');
    }
    return !!(form.querySelector('.rcp') || form.querySelector('#r-objet').value.trim() ||
      written.trim() || form.querySelector('.piece'));
  }
  // Switching format: the server converts, with the same code as the sent text.
  function switchFormat(form, select) {
    var toPlain = select.value === 'texte';
    var frame = frameOf(form), raw = form.querySelector('#r-brut');
    var data = new FormData();
    data.set('vers', select.value);
    if (toPlain) data.set('corps', htmlOf(form)); else data.set('texte', raw.value);
    // An image of the signature does not go in plain text, not even as its alt: the person is told.
    var losesImage = toPlain && !!inert(htmlOf(form)).content.querySelector('.signature img');
    select.disabled = true;
    post(prefix + '/redaction/format', data).then(function (r) {
      if (!r.ok) throw new Error(String(r.status));
      return r.json();
    }).then(function (j) {
      // Back to HTML: the server's conversion, cleaned like any body, enters the frame.
      // Back to HTML, the signature chosen comes back whole, with its image (the text had only its words), as
      // Classic does at the change of format; one the person took out of the text does not come back.
      if (toPlain) raw.value = j.texte; else whenReady(form, function (ed) {
        ed.innerHTML = j.html;
        var id = selectedSignature(form); // none: the « -- » is the person's own, and stays as it is
        if (id && ed.querySelector('.signature')) swapSignature(form, id);
      });
      if (inSource(form)) sourceMode(form, false); // its text has been read: it goes
      frame.hidden = toPlain;
      raw.hidden = !toPlain;
      raw.disabled = !toPlain;
      closePalette(form, false);
      closeLink(form, false);
      closeTable(form, false);
      form.querySelector('#r-outils').hidden = toPlain;
      // The keys that send are named in plain text only: in HTML the frame does not give them to the page in every browser.
      Array.prototype.forEach.call(form.querySelectorAll('kbd.r-touche'), function (k) { k.hidden = !toPlain; });
      if (!toPlain) rove(form.querySelector('#r-outils'));
      if (toPlain) { raw.focus(); raw.setSelectionRange(0, 0); } else whenReady(form, function () { focusEditor(form); });
      reportChange();
      if (losesImage) announce(T('The image of the signature does not go in plain text: it stays in the HTML format.'));
    }).catch(function () {
      select.value = toPlain ? 'html' : 'texte';
      announce(T('The format could not be changed.'));
    }).then(function () { select.disabled = false; });
  }
  function hasRecipients(form) { return !!form.querySelector('.rcp'); }

  // --- Badges and completion ---

  // Same rules as the server: a person keeps their avatar from one screen to the next.
  function initials(displayName, email) {
    var m = (displayName || '').split(/[\s-]+/).filter(Boolean);
    if (!m.length) m = email.split('@')[0].split(/[._-]+/).filter(Boolean);
    return (m.length > 1 ? m[0][0] + m[m.length - 1][0] : (m[0] || '').slice(0, 2)).toUpperCase();
  }
  function tint(email) { // 32-bit FNV-1a
    var h = 2166136261;
    var s = email.toLowerCase();
    for (var i = 0; i < s.length; i++) { h ^= s.charCodeAt(i); h = Math.imul(h, 16777619) >>> 0; }
    return 'av-c' + (h % 8);
  }

  // A list (list) gets a button that puts its members in its place (expandList).
  function createBadge(field, email, displayName, list) {
    var rcps = field.closest('.rcps');
    var template = document.createElement('span');
    template.className = 'rcp';
    var label = displayName || email;
    var av = document.createElement('span');
    av.className = 'av av-xs ' + tint(email);
    av.setAttribute('aria-hidden', 'true');
    av.textContent = initials(displayName, email);
    var n = document.createElement('span');
    n.className = 'rcp-nom';
    n.title = email;
    n.textContent = label;
    var cache = document.createElement('input');
    cache.type = 'hidden';
    cache.name = field.closest('.fld').dataset.champ;
    cache.value = email + '|' + (displayName || '');
    var cross = document.createElement('button');
    cross.type = 'button';
    cross.className = 'ibtn';
    cross.dataset.action = 'retirer';
    cross.setAttribute('aria-label', Tf('Remove %s', label));
    cross.textContent = '×';
    template.append(av, n, cache);
    if (list) {
      var expand = document.createElement('button');
      expand.type = 'button';
      expand.className = 'ibtn';
      expand.dataset.action = 'developper';
      expand.setAttribute('aria-label', Tf('Replace the list %s with its members', label));
      expand.title = T('Replace with its members');
      expand.textContent = '+';
      template.append(expand);
    }
    template.append(cross);
    rcps.insertBefore(template, field);
    reportChange();
    return template;
  }

  // Classic's expanded list: its members take its place in the same field, those already there
  // once. The list stays when its members cannot be read, and the server says why.
  function expandList(form, badge) {
    var champ = badge.closest('.fld').dataset.champ;
    var email = badge.querySelector('input[type="hidden"]').value.split('|')[0];
    var label = badge.querySelector('.rcp-nom').textContent;
    fetch(prefix + '/redaction/liste?adresse=' + encodeURIComponent(email), { credentials: 'same-origin' })
      .then(function (r) {
        return r.text().then(function (t) {
          if (!r.ok) throw new Error(r.status === 400 || r.status === 404 || r.status === 409 ? t.trim() : T('The list could not be expanded. Try again.'));
          return JSON.parse(t);
        });
      })
      .then(function (members) {
        if (!badge.isConnected) return;
        var field = fieldOf(form, champ).querySelector('input[role="combobox"]'), added = 0;
        members.forEach(function (m) {
          if (badgeOf(form, champ, m)) return;
          badge.before(createBadge(field, m, ''));
          added++;
        });
        badge.remove();
        reportChange();
        announce(added > 1 ? Tf('%s replaced by %d members.', label, added) : added === 1 ? Tf('%s replaced by one member.', label) : Tf('%s replaced by its members, already there.', label));
      })
      .catch(function (e) { announce(e.message); });
  }

  // A pasted or typed list: addresses apart by a comma, a semicolon or a line break, outside the quotes of a name and
  // the angle brackets of an address.
  // Outlook writes « Dupont, Jean <j@x.fr>; Martin, Paul <p@x.fr> »: with a semicolon in the list, the commas belong to the names.
  function splitAddresses(text) {
    var parts = [], cur = '', quote = false, angle = false, semicolon = false, i, c;
    for (i = 0; i < text.length; i++) {
      c = text.charAt(i);
      if (c === '"') quote = !quote;
      else if (!quote && c === '<') angle = true;
      else if (!quote && c === '>') angle = false;
      else if (!quote && !angle && c === ';') semicolon = true;
    }
    var cut = semicolon ? /[;\r\n]/ : /[,;\r\n]/;
    quote = false; angle = false;
    for (i = 0; i < text.length; i++) {
      c = text.charAt(i);
      if (c === '"') quote = !quote;
      else if (!quote && c === '<') angle = true;
      else if (!quote && c === '>') angle = false;
      if (!quote && !angle && cut.test(c)) { parts.push(cur); cur = ''; } else cur += c;
    }
    parts.push(cur);
    return parts.map(function (p) { return p.trim(); }).filter(Boolean);
  }
  // « address » or « Name <address> » (the name may be in quotes); null when it is neither.
  function readAddress(part) {
    // Not « | »: the badge is written « address|name » and the server cuts at the first one.
    var plain = '[^\\s@<>|]+@[^\\s@<>|]+\\.[^\\s@<>|]+';
    var bare = part.replace(/^(['"])([^'"]*)\1$/, '$2'); // 'jean@x.fr' copied with its quotes
    if (new RegExp('^' + plain + '$').test(bare)) return { email: bare, name: '' };
    var m = new RegExp('^(.*?)\\s*<(' + plain + ')>$').exec(part);
    // A name with an « @ » is an address that lost its way (« jean@x, Paul <p@x.fr> »): it stays in the field.
    if (!m) return null;
    var name = m[1].trim().replace(/^(['"])(.*)\1$/, '$2').trim();
    // Unless that name is the address itself (« jean@x.fr <jean@x.fr> »): the badge then has no name.
    if (name.indexOf('@') >= 0) return name.toLowerCase() === m[2].toLowerCase() ? { email: m[2], name: '' } : null;
    return { email: m[2], name: name };
  }

  // What is typed or pasted becomes a badge for each address in it. What is not an address stays in the field, visible,
  // and is said when other addresses came out of the same text.
  function validate(field, text) {
    var form = field.closest('form'), champ = field.closest('.fld').dataset.champ, rest = [], added = 0;
    splitAddresses(text === undefined ? field.value : text).forEach(function (part) {
      // « a@x.fr, b@x.fr; Name <c@x.fr> »: the semicolon kept the commas, but a piece made only of addresses is theirs.
      var pieces = part.indexOf(',') < 0 ? [part] : part.split(',').map(function (p) { return p.trim(); });
      var all = pieces.map(readAddress);
      if (all.indexOf(null) >= 0) { pieces = [part]; all = [readAddress(part)]; }
      all.forEach(function (a, i) {
        if (!a) { rest.push(pieces[i]); return; }
        if (!badgeOf(form, champ, a.email)) createBadge(field, a.email, a.name);
        added++;
      });
    });
    field.value = rest.join(', ');
    if (rest.length && (added || rest.length > 1)) announce(Tf('Not a valid address: %s', rest.join(', ')));
  }

  function listOf(field) { return field.closest('.fld').querySelector('.sugs'); }
  function closeItList(field) {
    var l = listOf(field);
    l.hidden = true;
    l.textContent = '';
    field.setAttribute('aria-expanded', 'false');
  }
  var timerAutocompletion = null;
  var entryExpected = null; // field where ↵ was pressed before the suggestion arrived
  function autocomplete(field) {
    clearTimeout(timerAutocompletion);
    entryExpected = null;
    var q = field.value.trim();
    if (q.length < 2) { closeItList(field); return; }
    timerAutocompletion = setTimeout(function () {
      fetch(prefix + '/suggestions?q=' + encodeURIComponent(q), { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.text() : ''; })
        .then(function (t) {
          if (field.value.trim() !== q) return; // a more recent keystroke took over
          var l = listOf(field);
          l.innerHTML = t;
          var o = l.querySelectorAll('.sug');
          if (!o.length) { entryExpected = null; closeItList(field); return; }
          o[0].setAttribute('aria-selected', 'true');
          l.hidden = false;
          field.setAttribute('aria-expanded', 'true');
          if (entryExpected === field) { entryExpected = null; choose(field, o[0]); }
        })
        .catch(function () { closeItList(field); });
    }, 120);
  }
  function moveSuggestion(field, step) {
    var o = Array.prototype.slice.call(listOf(field).querySelectorAll('.sug'));
    if (!o.length) return;
    var i = o.findIndex(function (x) { return x.getAttribute('aria-selected') === 'true'; });
    var j = Math.max(0, Math.min(o.length - 1, i + step));
    o.forEach(function (x, k) { x.setAttribute('aria-selected', k === j ? 'true' : 'false'); });
    o[j].scrollIntoView({ block: 'nearest' });
  }
  function choose(field, sug) {
    createBadge(field, sug.dataset.email, sug.dataset.nom, sug.dataset.liste === '1');
    field.value = '';
    closeItList(field);
    field.focus();
  }

  // --- Brouillon ---

  function state(t) { var e = document.getElementById('r-etat'); if (e) e.textContent = t; }
  // A draft that could not be written (the mail server is cut for a few minutes, an update) is tried again by itself, 10 s
  // then 20, 40, 60 apart, until it is: the person who waits finds it saved, and a keystroke replaces it with the usual save, 3 s after.
  var RETRY_FIRST = 10000;
  var retryDelay = RETRY_FIRST;
  function retrySoon() {
    clearTimeout(timerDraft);
    timerDraft = setTimeout(function () { save(false); }, retryDelay);
    retryDelay = Math.min(retryDelay * 2, 60000);
  }
  function reportChange() {
    modified = true;
    clearTimeout(timerDraft);
    timerDraft = setTimeout(function () { save(false); }, DRAFT_DELAY);
  }
  // Dropped files join the draft only at closing: an upload identifier is only
  // good once, and Zimbra then renumbers the parts.
  // One save at a time: a second POST sent while the first is out carries the same old identifier, and the server makes two
  // drafts of it, one of them orphaned. The next save waits for the one in flight, and reads the identifier it brings back.
  var saving = null;
  function save(withAttachments) {
    if (saving) return saving.then(function () { return save(withAttachments); });
    var p = write(withAttachments);
    saving = p;
    var done = function (ok) { if (saving === p) saving = null; return ok; };
    p.then(done, done);
    return p;
  }
  // Resolves to false when the draft could not be written: what is open must then stay open.
  function write(withAttachments) {
    var form = panel();
    if (!form || !modified || !hasContent(form)) return Promise.resolve(true);
    clearTimeout(timerDraft);
    prepare(form);
    var data = new FormData(form);
    // Pasted images too: their uploads are good once, like the attachments'.
    if (!withAttachments) { data.delete('pj'); data.delete('image'); }
    modified = false;
    return post(prefix + '/redaction/brouillon', data).then(function (r) {
      // The sign-in ended: the server answers 401, or sends to the sign-in page. The text stays on screen and in the copy; no new try.
      if (r.status === 401 || r.redirected) {
        modified = true; state(T('Draft not saved')); keepCopy(form);
        announce(T('Your session has expired: sign in again.'));
        return false;
      }
      if (!r.ok) {
        modified = true; state(T('Draft not saved')); keepCopy(form);
        // A refusal that says why (a file the server no longer has) is said and not tried again; a server that does not answer is.
        if (r.status >= 500) retrySoon();
        else if (r.status === 422) r.text().then(function (t) { if (t) announce(t); });
        return false;
      }
      return r.json().then(function (j) {
        form.querySelector('[name="id"]').value = j.id;
        state(!withAttachments && hasUnjoined(form) ? Tf('Draft saved at %s; the attachments are not saved yet', j.heure) : Tf('Draft saved at %s', j.heure));
        retryDelay = RETRY_FIRST;
        clearCopy();
        return true;
      });
    }).catch(function (err) {
      modified = true; state(T('Draft not saved')); keepCopy(form);
      // No answer at all (the network, the server cut): tried again. An answer that is not the draft's (the sign-in page) is not.
      if (err instanceof TypeError) retrySoon();
      else announce(T('Your session has expired: sign in again.'));
      return false;
    });
  }
  // « Cancel the scheduled sending »: the draft is saved again at once, with no sending time, which
  // is what takes it off the server's schedule; the message then stays open, as a draft.
  function cancelSchedule(form) {
    form.removeAttribute('data-annuler-programmation');
    var run = function () {
      if (!hasContent(form)) { announce(T('Nothing to save.')); return; }
      modified = true;
      save(true).then(function (ok) {
        announce(ok ? T('Scheduled sending cancelled.') : T('Draft not saved: the message stays open.'));
      });
    };
    if (isPlain(form)) run();
    else if (frameOf(form)) whenReady(form, run);
    else announce(T('Draft not saved: the message stays open.'));
  }
  // « Enregistrer dans les brouillons »: with the attachments, then the panel closes, as when
  // closing it. Kept open, the next save would send upload identifiers already used.
  function saveAndClose(form) {
    if (!hasContent(form)) { announce(T('Nothing to save.')); return; }
    modified = true;
    save(true).then(function (ok) {
      if (ok) { removePanel(); announce(T('Draft saved.')); }
      else announce(T('Draft not saved: the message stays open.'));
    });
  }
  function removePanel() {
    clearCopy();
    clearTimeout(timerDraft);
    modified = false;
    var z = document.getElementById('redaction-zone');
    if (z) z.textContent = '';
    refresh();
  }
  // Files and pasted images that an automatic save leaves out: they join the draft only when the panel is closed or
  // saved by hand, so a panel that is not modified may still hold some.
  function hasUnjoined(form) {
    return !!form.querySelector('[name="pj"]') || !!inert(htmlOf(form)).content.querySelector('img[data-depot]');
  }
  function closeIt() {
    var form = panel();
    if (!form) return;
    var frame = frameOf(form);
    if (frame && frame.look) frame.look();
    if (!hasContent(form) || (!modified && !hasUnjoined(form))) {
      var z = document.getElementById('redaction-zone');
      clearTimeout(timerDraft);
      if (z) z.textContent = '';
      return;
    }
    modified = true; // an automatic save may have cleared it, with files still to join
    save(true).then(function (ok) {
      if (ok) { removePanel(); announce(T('Draft saved.')); }
      else announce(T('Draft not saved: the message stays open.'));
    });
  }

  // --- Envoi annulable ---

  // A send or a draft changes the list and the counters: we reload them with the reading.
  function refresh() {
    var l = document.querySelector('.liste');
    if (!window.htmx || !l || l.dataset.dossier === 'recherche' || /\/nouveau$/.test(location.pathname)) return;
    window.htmx.ajax('GET', location.pathname + location.search + (location.search ? '&' : '?') + 'maj=1', { target: '#lecture', headers: { 'HX-Target': 'lecture' } });
  }
  // offerUndo says that the message is sent and can be taken back for a while, and takes the form away when that is over.
  function offerUndo(e, token, delay) {
    var over = setTimeout(function () {
      if (isPanel(e.form) && e.form.isConnected) removePanel(); else refresh();
    }, delay);
    announce(T('Message sent.'), T('Undo'), function () {
      clearTimeout(over);
      var data = new FormData();
      data.set('undo', token);
      post(prefix + '/redaction/annuler', data).then(function (r) {
        if (!r.ok) {
          return r.text().then(function (t) { throw t; }, function () { throw ''; }).catch(function (t) {
            announce(String(t || '').replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ').trim().slice(0, 160) || T('The message has already left: it can no longer be taken back.'));
            if (isPanel(e.form) && e.form.isConnected) removePanel(); else refresh();
          });
        }
        return r.json().then(function (j) {
          // Back in the drafts: the form is the writer's again, and names that draft.
          var id = e.form.isConnected && e.form.querySelector('[name="id"]');
          if (!id && e.form.isConnected && j && j.id) { // a quick reply has none: it takes the draft it is back in, to replace it when sent again
            id = document.createElement('input');
            id.type = 'hidden';
            id.name = 'id';
            e.form.appendChild(id);
          }
          if (id && j && j.id) id.value = j.id;
          if (isPanel(e.form) && e.form.isConnected) { e.form.hidden = false; showOverlay(true); }
          else if (e.texte && e.form.isConnected) { var q = e.form.querySelector('textarea'); if (q && !q.value) q.value = e.texte; }
        });
      }).catch(function () {
        announce(T('Cannot connect. Try again.'));
        if (isPanel(e.form) && e.form.isConnected) removePanel(); else refresh();
      });
    }, delay);
  }
  function partir() {
    var e = sendingPending;
    if (!e) return;
    sendingPending = null;
    clearTimeout(e.minuteur);
    // Held by the server, it goes at once: a tab closed before the answer must not cut it. A browser that refuses the keepalive (its
    // quota is shared) is asked again without: the server knows a composition it has sent, by its token, and sends it once.
    var keep = e.held && fitsKeepalive(e.donnees);
    post(e.url, e.donnees, keep).catch(function (err) {
      if (keep && err instanceof TypeError) return post(e.url, e.donnees, false);
      throw err;
    }).then(function (r) {
      // A session that ended: the answer is the login page, never a sending.
      if (r.redirected || r.status === 401) throw { status: 401, why: '' };
      if (!r.ok) {
        // The server says why in a few words: its answer is kept with the code.
        // A refused message keeps its text in a draft of its own: the header names it.
        var kept = r.headers.get('X-Draft') || '';
        return r.text().then(function (t) { throw { status: r.status, why: t, draft: kept }; }, function () { throw { status: r.status, why: '', draft: kept }; });
      }
      // Sent, the archiving failed: the message is gone all the same, the conversation stays.
      if (r.headers.get('X-Front-Archive') === 'echec') announce(T('Message sent, but the conversation was not archived.'));
      clearCopy();
      // Held by the server: it can be taken back until the delay ends, and the form stays, hidden, until then.
      var undo = r.headers.get('X-Undo');
      if (e.held) {
        if (undo) { offerUndo(e, undo, (parseInt(r.headers.get('X-Undo-Delay'), 10) || 0) * 1000); return; }
        announce(T('Message sent.'));
      }
      if (isPanel(e.form) && e.form.isConnected) removePanel(); else refresh();
    }).catch(function (err) {
      keepCopy(e.form);
      if (err && err.status === 401) {
        announce(T('The message did not go: your session has expired. Sign in again in another tab, then send it again: the text stays on screen.'));
        if (isPanel(e.form) && e.form.isConnected) { e.form.hidden = false; showOverlay(true); }
        else if (e.texte && e.form.isConnected) { var q = e.form.querySelector('textarea'); if (q && !q.value) q.value = e.texte; }
        return;
      }
      // « In your drafts » only when a draft was written: otherwise the text is only in what is open.
      if (err && err.draft) {
        var own = e.form.isConnected && e.form.querySelector('[name="id"]');
        if (own) own.value = err.draft;
        e.brouillon = true;
      }
      if (err && err.status) {
        var detail = String(err.why || '').replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ').trim().slice(0, 160);
        announce(e.brouillon ? Tf('The message did not go: %s (error %d). It stays in your drafts.', detail, err.status)
          : Tf('The message did not go: %s (error %d). It is not in your drafts: the text stays on screen.', detail, err.status));
      } else {
        announce(e.brouillon ? T('The message did not go: the server did not answer. It stays in your drafts.')
          : T('The message did not go: the server did not answer. It is not in your drafts: the text stays on screen.'));
      }
      if (isPanel(e.form) && e.form.isConnected) { e.form.hidden = false; showOverlay(true); }
      else if (e.texte && e.form.isConnected) { var t = e.form.querySelector('textarea'); if (t && !t.value) t.value = e.texte; }
    });
  }
  function showOverlay(yes) {
    var v = document.querySelector('.voile');
    if (v) v.hidden = !yes;
  }
  // archive: « Envoyer et archiver », the conversation answered archived with the sending, at the end
  // of the delay; Annuler undoes both, nothing has left.
  // extra: what the failure tells the writer (brouillon: a draft was written; texte: the text of a quick reply, which leaves the field).
  function defer(form, url, data, archive, extra) {
    if (sendingPending) partir(); // only one at a time: the previous one must not be lost
    if (archive) data.set('archiver', '1');
    // The server holds the message, when it can and nothing has to follow the sending: it goes at once, and the undo is the server's.
    if (form.dataset.retenu && !archive && !data.get('proposition')) {
      data.set('retenu', '1');
      sendingPending = Object.assign({ url: url, donnees: data, form: form, held: true }, extra);
      if (isPanel(form)) { form.hidden = true; showOverlay(false); }
      partir();
      return;
    }
    sendingPending = Object.assign({ url: url, donnees: data, form: form, minuteur: setTimeout(partir, SEND_DELAY) }, extra);
    if (isPanel(form)) { form.hidden = true; showOverlay(false); }
    announce(archive ? T('Message sent, conversation archived.') : T('Message sent.'), T('Undo'), function () {
      var e = sendingPending;
      if (!e) return;
      sendingPending = null;
      clearTimeout(e.minuteur);
      if (isPanel(e.form)) { e.form.hidden = false; showOverlay(true); }
      else { e.form.querySelector('textarea').value = e.texte || ''; }
    }, SEND_DELAY);
  }
  function sendCompose(form, reminded, archive) {
    var ed = editorOf(form);
    if (ed && ed.querySelector('img[data-cid]:not([data-depot])')) { announce(T('An image is still being sent. Try again in a moment.')); return; }
    prepare(form);
    if (!hasRecipients(form)) { announce(T('Add at least one recipient.')); return; }
    // In any field: a forgotten Cc must not go out without warning.
    var rest = Array.prototype.filter.call(form.querySelectorAll('input[role="combobox"]'), function (c) { return c.value.trim(); })[0];
    if (rest) { announce(Tf('Unreadable address: %s', rest.value.trim())); rest.focus(); return; }
    if (!reminded && remind(form, function () { sendCompose(form, true, archive); })) return;
    clearTimeout(timerDraft);
    modified = true;
    save(false).then(function (ok) {
      modified = false;
      var id = form.querySelector('[name="id"]');
      // Whether the message is in the drafts is known now, not when the sending fails.
      defer(form, prefix + '/redaction/envoyer', new FormData(form), archive, { brouillon: !!(ok && id && id.value) });
    });
  }
  function sendQuick(form, archive) {
    var t = form.querySelector('textarea');
    var text = t.value.trim();
    if (!text) return;
    // A sending asked twice must be made once: the form names this one.
    var sending = form.querySelector('[data-sending-id]');
    if (sending) sending.value = randomToken();
    var data = new FormData(form);
    defer(form, prefix + '/redaction/rapide', data, archive, { texte: t.value });
    t.value = '';
  }
  window.addEventListener('pagehide', function () {
    var e = sendingPending;
    if (e) {
      sendingPending = null;
      e.donnees.set('csrf', csrf());
      navigator.sendBeacon(e.url, e.donnees);
      return;
    }
    // What was just typed did not wait for the next draft save.
    var form = panel();
    if (!form || !modified || !hasContent(form)) return;
    modified = false;
    prepare(form);
    var data = new FormData(form);
    data.delete('pj');
    data.delete('image');
    data.set('csrf', csrf());
    navigator.sendBeacon(prefix + '/redaction/brouillon', data);
  });

  // Leaving the page (closing the tab, reloading, going back) loses the files still going up and cannot upload
  // the ones not yet joined: the browser asks first.
  window.addEventListener('beforeunload', function (e) {
    var form = panel();
    if (sendingPending || !form || !(hasUnjoined(form) || sendsInProgress > 0)) return;
    e.preventDefault();
    e.returnValue = '';
  });

  function schedule(form, value, reminded) {
    prepare(form);
    if (!hasRecipients(form)) { announce(T('Add at least one recipient.')); return; }
    if (!reminded && remind(form, function () { schedule(form, value, true); })) return;
    var data = new FormData(form);
    data.set('quand', value);
    post(prefix + '/redaction/brouillon', data).then(function (r) {
      if (r.status === 422) { announce(T('Choose a date in the future.')); return; }
      if (!r.ok) { announce(T('The server refuses the scheduled sending.')); return; }
      removePanel();
      announce(Tf('Sending scheduled for %s.', new Date(value).toLocaleString(document.documentElement.lang || undefined, { dateStyle: 'long', timeStyle: 'short' })));
    }).catch(function () { announce(T('Cannot connect. Try again.')); });
  }
  function hourLocal(d) {
    var two = function (n) { return String(n).padStart(2, '0'); };
    return d.getFullYear() + '-' + two(d.getMonth() + 1) + '-' + two(d.getDate()) + 'T' + two(d.getHours()) + ':' + two(d.getMinutes());
  }

  // --- The forgotten attachment ---
  // Classic's « Alerte de pièce jointe » zimlet asks before a message leaves when its text speaks of
  // a file and none is attached. Here only what the user wrote counts: not the message quoted or
  // forwarded, not the signature. And phrases rather than one word: « joindre » alone is also
  // « me joindre au 06… ». A browser without lookbehind (before Safari 16.4) has no reminder.
  var MENTION = null;
  try {
    MENTION = new RegExp('(?<![\\p{L}\\p{N}_])(?:' + [
      'pi[eè]ces?[\\s\\u2011-]+jointes?', // pièce jointe, pièces jointes
      'ci[\\s\\u2011-]?jointe?s?', // ci-joint, ci-jointes
      '(?:en|voir|cf\\.?)\\s+(?:(?:la|les)\\s+)?p\\.?\\s?j\\.?', // en PJ, voir la P.J.
      '(?:je|nous)\\s+(?:vous\\s+|te\\s+|lui\\s+|leur\\s+)?(?:joins|joignons)',
      '(?:fichiers?|documents?|photos?|images?)\\s+joint(?:e|s|es)?', // le fichier joint
      'joint(?:e|s|es)?\\s+(?:à|a)\\s+(?:ce|cet|cette|mon|ma|notre)\\s+(?:message|mail|e-?mail|courriel|envoi)',
      'en\\s+annexe', 'ci[\\s\\u2011-]?annex[ée]e?s?',
      'attach(?:ed|ments?|ing)?', 'enclosed'
    ].join('|') + ')(?![\\p{L}\\p{N}_])', 'iu');
  } catch (e) { /* no reminder */ }
  // The header of a forwarded message, or of the original below a reply of Classic.
  var FORWARDED = /^\s*-{3,}\s*(?:Mail transféré|Mail original|Message d[’']origine|Message transféré|Original Message|Forwarded Message)\s*-{3,}/i;
  var WROTE = /^\s*(?:Le|On)\s[\s\S]{0,300}(?:a écrit|wrote)\s*:\s*$/i;
  // ownText is what the user wrote, block by block; image: it carries a picture of its own.
  function ownText(form) {
    if (isPlain(form)) {
      var rows = form.querySelector('#r-brut').value.split('\n'), kept = [], signature = false;
      for (var i = 0; i < rows.length; i++) {
        var row = rows[i];
        if (FORWARDED.test(row)) break; // the rest is the forwarded message
        if (row === '-- ') { signature = true; continue; }
        if (signature) { signature = row.trim() !== ''; continue; } // up to its blank row (applySignatureText)
        if (!/^\s*>/.test(row) && !WROTE.test(row)) kept.push(row);
      }
      return { text: kept.join('\n'), image: false };
    }
    var body = inert(htmlOf(form)).content;
    body.querySelectorAll('.signature, ' + QUOTE).forEach(function (n) { n.remove(); });
    // A forward: its header and what follows. Classic's draft has a rule above « De : ».
    var cut = Array.prototype.find.call(body.children, function (c, i, all) {
      return FORWARDED.test(c.textContent) ||
        c.nodeName === 'HR' && all[i + 1] && /^\s*(?:De|From)\s*:/.test(all[i + 1].textContent);
    });
    while (cut) { var next = cut.nextSibling; cut.remove(); cut = next; }
    Array.prototype.slice.call(body.children).forEach(function (c) { if (WROTE.test(c.textContent)) c.remove(); });
    var parts = [];
    (function walk(n) {
      n.childNodes.forEach(function (c) {
        if (c.nodeType === 3) { parts.push(c.data); return; }
        if (c.nodeType !== 1) return;
        var block = c.matches(BLOCK + ', br, tr, ul, ol, table');
        if (block) parts.push('\n');
        walk(c);
        if (block) parts.push('\n');
      });
    })(body);
    return { text: parts.join(''), image: !!body.querySelector('img') };
  }
  // forgotten gives the phrase that speaks of a file, as written, when none is attached.
  function forgotten(form) {
    if (!MENTION || !form.querySelector('#r-oubli') || form.querySelector('.piece')) return '';
    var own = ownText(form);
    var m = own.image ? null : MENTION.exec(own.text);
    return m ? m[0].replace(/\s+/g, ' ') : '';
  }
  // remind asks, when a file seems forgotten: then is what « Envoyer quand même » does.
  var afterReminder = null;
  function remind(form, then) {
    var phrase = forgotten(form), d = form.querySelector('#r-oubli');
    if (!phrase) return false;
    if (d.open) return true;
    var menu = form.querySelector('#r-menu'); // « Envoyer plus tard » has been chosen: it closes
    if (menu && !menu.hidden) {
      menu.hidden = true;
      form.querySelector('[data-action="programmer"]').setAttribute('aria-expanded', 'false');
    }
    d.querySelector('#r-oubli-mot').textContent = phrase;
    afterReminder = then;
    d.showModal();
    d.querySelector('[data-oubli="joindre"]').focus();
    return true;
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-oubli]');
    if (!b) return;
    var form = b.closest('#redaction'), then = afterReminder;
    afterReminder = null;
    b.closest('dialog').close();
    if (b.dataset.oubli === 'joindre') form.querySelector('#r-fichiers').click();
    else if (b.dataset.oubli === 'envoyer' && then) then();
  });

  // --- The address book (carnet.go) ---
  // Classic's « Sélectionner des adresses »: a search in an address book or the directory, and each
  // address joins À, Cc or Cci, or leaves it again. The dialog stays open to pick several.
  var bookTimer = null, bookAsked = 0;
  function bookOf(form) { return form.querySelector('#r-carnet'); }
  function fieldOf(form, champ) { return form.querySelector('.fld[data-champ="' + champ + '"]'); }
  function badgeOf(form, champ, email) {
    return Array.prototype.find.call(fieldOf(form, champ).querySelectorAll('.rcp input[type="hidden"]'), function (i) {
      return i.value.split('|')[0].toLowerCase() === email.toLowerCase();
    });
  }
  function openBook(form) {
    var d = bookOf(form);
    if (!d || d.open) return;
    var source = d.querySelector('#r-carnet-source');
    d.querySelector('#r-carnet-etat').textContent = '';
    d.showModal();
    d.querySelector('#r-carnet-q').focus();
    if (source.options.length) { searchBook(form, 0); return; }
    fetch(prefix + '/redaction/carnets', { credentials: 'same-origin' })
      .then(function (r) { if (!r.ok) throw new Error(String(r.status)); return r.text(); })
      .then(function (t) { source.innerHTML = t; searchBook(form, 0); })
      .catch(function () { d.querySelector('#r-carnet-etat').textContent = T('The address book could not be opened. Try again.'); });
  }
  // searchBook reads a page of results: from the top, or the rest after start.
  function searchBook(form, start) {
    var d = bookOf(form), zone = d.querySelector('#r-carnet-resultats');
    var asked = ++bookAsked;
    var url = prefix + '/redaction/carnet?carnet=' + encodeURIComponent(d.querySelector('#r-carnet-source').value) +
      '&q=' + encodeURIComponent(d.querySelector('#r-carnet-q').value.trim()) + (start ? '&debut=' + start : '');
    zone.setAttribute('aria-busy', 'true');
    fetch(url, { credentials: 'same-origin' })
      .then(function (r) { if (!r.ok) throw new Error(String(r.status)); return r.text(); })
      .then(function (t) {
        if (asked !== bookAsked) return; // a later search took over
        var more = zone.querySelector('[data-carnet="suite"]'), before = zone.querySelectorAll('.r-carnet-ligne').length;
        if (start && more) {
          var keyboard = document.activeElement === more;
          more.insertAdjacentHTML('beforebegin', t);
          more.remove();
          var first = zone.querySelectorAll('.r-carnet-ligne')[before];
          if (keyboard && first) first.querySelector('button').focus();
        } else {
          zone.innerHTML = t;
          zone.scrollTop = 0;
        }
        pressed(form);
      })
      .catch(function () {
        if (asked === bookAsked) d.querySelector('#r-carnet-etat').textContent = T('The search did not succeed. Try again.');
      })
      .finally(function () { if (asked === bookAsked) zone.removeAttribute('aria-busy'); });
  }
  // pressed shows, on each button, whether the address is already in that field.
  function pressed(form) {
    bookOf(form).querySelectorAll('[data-carnet="a"], [data-carnet="cc"], [data-carnet="cci"]').forEach(function (b) {
      b.setAttribute('aria-pressed', String(!!badgeOf(form, b.dataset.carnet, b.dataset.email)));
    });
  }
  function pickFromBook(form, b) {
    var champ = b.dataset.carnet, fld = fieldOf(form, champ), label = b.dataset.nom || b.dataset.email;
    var name = { a: T('To'), cc: T('Cc'), cci: T('Bcc') }[champ], said;
    var present = badgeOf(form, champ, b.dataset.email);
    if (present) {
      present.closest('.rcp').remove();
      reportChange();
      said = Tf('%s removed from %s.', label, name);
    } else {
      if (fld.hidden) {
        fld.hidden = false;
        var toggle = form.querySelector('[data-action="montrer"][data-cible="' + champ + '"]');
        if (toggle) toggle.hidden = true;
      }
      createBadge(fld.querySelector('input[role="combobox"]'), b.dataset.email, b.dataset.nom);
      said = Tf('%s added to %s.', label, name);
    }
    bookOf(form).querySelector('#r-carnet-etat').textContent = said;
    pressed(form);
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-carnet]');
    var form = b && b.closest('#redaction');
    if (!form) return;
    switch (b.dataset.carnet) {
      case 'fermer': bookOf(form).close(); break;
      case 'suite': searchBook(form, Number(b.dataset.debut) || 0); break;
      default: pickFromBook(form, b);
    }
  });

  // --- Attachments ---

  function addFile(file) {
    var form = panel();
    if (!form) return;
    var zone = form.querySelector('#r-pieces');
    var card = document.createElement('div');
    card.className = 'pj piece';
    var text = document.createElement('span');
    text.className = 'pj-texte';
    var displayName = document.createElement('span');
    displayName.className = 'pj-nom';
    displayName.textContent = file.name;
    var bar = document.createElement('progress');
    bar.max = 100;
    bar.value = 0;
    text.append(displayName, bar);
    var cross = document.createElement('button');
    cross.type = 'button';
    cross.className = 'ibtn';
    cross.dataset.action = 'retirer-piece';
    cross.setAttribute('aria-label', Tf('Remove %s', file.name));
    cross.textContent = '×';
    card.append(text, cross);
    zone.insertBefore(card, zone.querySelector('.depot'));
    sendsInProgress++;
    var x = new XMLHttpRequest();
    x.open('POST', prefix + '/redaction/joindre');
    x.setRequestHeader('X-File-Name', encodeURIComponent(file.name)); // never in the address: a proxy logs it
    x.setRequestHeader('X-CSRF-Token', csrf());
    x.setRequestHeader('Content-Type', file.type || 'application/octet-stream');
    x.upload.addEventListener('progress', function (e) { if (e.lengthComputable) bar.value = 100 * e.loaded / e.total; });
    x.addEventListener('loadend', function () {
      sendsInProgress--;
      if (x.status !== 200) {
        card.remove();
        announce(x.status === 413 ? Tf('%s is too big.', file.name) : Tf('%s could not be attached.', file.name));
        return;
      }
      var size = document.createElement('span');
      size.className = 'discret';
      size.textContent = file.size < 1048576 ? Tf('%d KB', Math.max(1, Math.round(file.size / 1024))) : Tf('%s MB', new Intl.NumberFormat(document.documentElement.lang || undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 }).format(file.size / 1048576));
      bar.replaceWith(size);
      var cache = document.createElement('input');
      cache.type = 'hidden';
      cache.name = 'pj';
      cache.value = JSON.parse(x.responseText).aid;
      card.insertBefore(cache, cross);
      reportChange();
    });
    x.send(file);
  }

  // --- Images in the body ---

  // Where an image goes: the editor's caret, kept while a file dialog has the focus (setupFrame).
  var caret = null;
  // The formats every mail client shows.
  var IMAGE_TYPES = /^image\/(png|gif|jpeg|webp)$/;
  // A Content-ID unique in the world (RFC 2392): twelve random bytes, at the account's domain.
  function newCID(form) {
    var a = new Uint8Array(12);
    crypto.getRandomValues(a);
    return Array.prototype.map.call(a, function (b) { return b.toString(16).padStart(2, '0'); }).join('') + '@' + (form.dataset.domaine || 'fluid-ng');
  }
  // insertImage shows the file at once, from its data: address, and uploads it. The upload joins
  // the message only when it leaves (bodyOut): it is good once.
  function insertImage(form, file) {
    if (!form) return;
    if (!IMAGE_TYPES.test(file.type)) { announce(Tf('%s: only PNG, JPEG, GIF or WebP images go in the text.', file.name || T('This file'))); return; }
    var editor = editorOf(form);
    if (!editor || frameOf(form).hidden) { announce(T('Images go in an HTML message.')); return; }
    var doc = editor.ownerDocument;
    var img = doc.createElement('img');
    img.alt = '';
    img.className = 'r-image-envoi';
    img.dataset.cid = newCID(form);
    var reader = new FileReader();
    reader.onload = function () { img.src = reader.result; };
    reader.readAsDataURL(file);
    var range = caret && editor.contains(caret.startContainer) ? caret : null;
    if (range) {
      range.deleteContents();
      range.insertNode(img);
      range.setStartAfter(img);
      range.collapse(true);
      var s = doc.getSelection();
      s.removeAllRanges();
      s.addRange(range);
    } else {
      editor.append(img);
    }
    sendsInProgress++;
    var x = new XMLHttpRequest();
    x.open('POST', prefix + '/redaction/joindre');
    x.setRequestHeader('X-File-Name', encodeURIComponent(file.name || 'image'));
    x.setRequestHeader('X-CSRF-Token', csrf());
    x.setRequestHeader('Content-Type', file.type);
    x.addEventListener('loadend', function () {
      sendsInProgress--;
      if (x.status !== 200) {
        img.remove();
        announce(x.status === 413 ? T('This image is too big.') : T('The image could not be added.'));
        return;
      }
      img.dataset.depot = JSON.parse(x.responseText).aid;
      img.classList.remove('r-image-envoi');
      reportChange();
    });
    x.send(file);
  }
  // Pasting an image, a screen capture or one copied elsewhere, puts it in the body.
  function pasteImages(form, e) {
    if (!e.clipboardData) return;
    var files = Array.prototype.filter.call(e.clipboardData.files || [], function (f) { return IMAGE_TYPES.test(f.type); });
    if (!files.length) return;
    e.preventDefault();
    files.forEach(function (f) { insertImage(form, f); });
  }

  // --- The frame ---

  // whenReady runs fn with the frame's body once it holds the text, at once if it does.
  function whenReady(form, fn) {
    var f = frameOf(form);
    if (!f) return;
    var ed = editorOf(form);
    if (ed) { fn(ed); return; }
    (f.pending = f.pending || []).push(fn);
  }
  function focusEditor(form) {
    var ed = editorOf(form);
    if (!ed) return;
    frameOf(form).contentWindow.focus();
    ed.focus();
    ed.ownerDocument.getSelection().collapse(ed, 0);
  }
  // The frame's theme is the page's, but on a sheet (an account colour that is not a neutral
  // black), which is light as in reading.
  function theme(doc, frame) {
    var t = frame && frame.classList.contains('feuille') ? 'light' : document.documentElement.dataset.theme;
    if (t) doc.documentElement.dataset.theme = t; else delete doc.documentElement.dataset.theme;
  }
  new MutationObserver(function () {
    var f = frameOf(panel());
    if (f && f.contentDocument && f.contentDocument.documentElement) theme(f.contentDocument, f);
  }).observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
  // The keys the panel answers to reach it from the frame: ⌘↵ sends, ⌘S keeps, Échap closes. The
  // others stay in the frame, where ⌘B, ⌘I and ⌘Z are the browser's own.
  function relayKey(frame, e) {
    var mod = (e.metaKey || e.ctrlKey) && !e.altKey;
    if (e.key !== 'Escape' && !(mod && (e.key === 'Enter' || e.key === 's' || e.key === 'S'))) return;
    e.preventDefault();
    frame.dispatchEvent(new KeyboardEvent('keydown', { key: e.key, metaKey: e.metaKey, ctrlKey: e.ctrlKey,
      shiftKey: e.shiftKey, altKey: e.altKey, bubbles: true, cancelable: true }));
  }
  // setupFrame fills the frame once it has loaded, and listens to it.
  function setupFrame(form) {
    var f = frameOf(form);
    if (!f) return;
    function ready() {
      var d = f.contentDocument;
      if (!d || !d.body || !d.body.classList.contains('zone') || d.body.dataset.pret) return;
      d.body.innerHTML = form.querySelector('#r-initial').innerHTML;
      d.body.dataset.pret = '1';
      theme(d, f);
      // The account's font, which the message leaves in (Classic's wrapper, put on by the server):
      // the text is written as it will be read. Its colour shows on a sheet only.
      d.body.style.fontFamily = f.dataset.police || '';
      d.body.style.fontSize = f.dataset.taille || '';
      if (f.classList.contains('feuille')) {
        d.body.style.color = f.dataset.couleur || '';
        d.body.style.padding = '12px 14px 24px';
      }
      if (f.dataset.ecriture === 'rtl') d.body.dir = 'rtl';
      d.execCommand('styleWithCSS', false, false);
      d.execCommand('defaultParagraphSeparator', false, 'div');
      // The caret is kept for when the frame loses the focus (a file dialog, a list of the bar), and
      // the bar shows what it stands in. WebKit sends no selectionchange from the frame, which has no
      // scripts of its own: the mouse and the keys tell too.
      function track() {
        var s = d.getSelection();
        if (s && s.rangeCount && d.body.contains(s.anchorNode)) caret = s.getRangeAt(0).cloneRange();
        reflectSoon(form);
      }
      // What a change of the text does. Read after it, so that the watch below, which compares, does
      // not take what this itself wrote for one more change. What is typed while the frame loads
      // goes in after this (pending, below), and so reads as a change: it is one.
      var seen = d.body.innerHTML;
      function edited() {
        sized(d.body);
        if (sentinels) dropSentinels(d.body);
        reportChange();
        track();
        seen = d.body.innerHTML;
      }
      d.addEventListener('input', edited);
      // WebKit fires none of the page's listeners on the document of a frame sandboxed without
      // allow-scripts (the frame's policy lets no script run, and that is kept): no input, no key, no
      // selection change. The page reads the frame instead, as it already writes to it, and does what
      // those listeners would have: the text changed, so the draft goes on its way; the caret moved,
      // so the bar follows it. In Chrome the listeners fire and the page has done it when this reads
      // (seen), so it finds nothing to do.
      var caretAt = [null, 0, null, 0];
      var watch = null;
      function look() {
        if (!f.isConnected || f.contentDocument !== d) { clearInterval(watch); return; }
        if (document.hidden || !d.body) return;
        if (d.body.innerHTML !== seen) edited();
        var s = d.getSelection();
        var at = s && s.rangeCount ? [s.anchorNode, s.anchorOffset, s.focusNode, s.focusOffset] : [null, 0, null, 0];
        if (at.some(function (v, i) { return v !== caretAt[i]; })) { caretAt = at; track(); }
      }
      watch = setInterval(look, WATCH_DELAY);
      f.look = look; // closing reads the frame once more: the last half second is not lost
      d.addEventListener('paste', function (e) { if (!pasteText(form, e)) pasteImages(form, e); });
      d.addEventListener('keydown', function (e) {
        // ⌘K opens the link box, as in Classic; the page's own ⌘K (the palette) stays outside.
        if ((e.metaKey || e.ctrlKey) && !e.altKey && (e.key === 'k' || e.key === 'K')) { e.preventDefault(); openLink(form); return; }
        relayKey(f, e);
      });
      ['selectionchange', 'mouseup', 'keyup'].forEach(function (t) { d.addEventListener(t, track); });
      // A click in the text puts the caret elsewhere: a size chosen for what would be typed next is
      // forgotten by the browser, and so here; an open palette closes.
      d.addEventListener('mousedown', function () { sizing = null; closePalette(form, false); closeLink(form, false); closeTable(form, false); });
      // A link of the text (a quoted one) does not open from the editor: a click places the caret.
      d.addEventListener('click', function (e) { if (e.target.closest && e.target.closest('a')) e.preventDefault(); });
      var pending = f.pending || [];
      f.pending = [];
      pending.forEach(function (fn) { fn(d.body); });
    }
    f.addEventListener('load', ready);
    ready();
  }

  // --- The formatting bar (docs/editeur-html.md, « Les commandes ») ---

  // restore gives the frame back the selection it had when a tool of the page took the focus (a
  // list, the palette, the keyboard), and the focus too unless stay. It returns the frame's document.
  function restore(form, stay) {
    var ed = editorOf(form);
    if (!ed || frameOf(form).hidden) return null;
    var d = ed.ownerDocument;
    var s = d.getSelection();
    // The frame kept the focus (a button of the bar does not take it): its selection is the one.
    if (d.hasFocus() && s.rangeCount && ed.contains(s.anchorNode)) return d;
    var kept = caret && ed.contains(caret.startContainer) ? caret : null;
    if (!stay) {
      frameOf(form).contentWindow.focus();
      ed.focus({ preventScroll: true });
    }
    s = d.getSelection();
    if (kept) { s.removeAllRanges(); s.addRange(kept); } else if (!s.rangeCount || !ed.contains(s.anchorNode)) s.collapse(ed, 0);
    return d;
  }
  // remember keeps the selection a command leaves. The kept range is live: the command's markup
  // folds it, and selectionchange, which would renew it, comes later than a second key may.
  function remember(d) {
    var s = d.getSelection();
    if (s && s.rangeCount) caret = s.getRangeAt(0).cloneRange();
  }
  // within is the element matching sel around the caret, if any.
  function within(d, sel) {
    var s = d.getSelection();
    var n = s && s.rangeCount ? s.anchorNode : null;
    var el = n && (n.nodeType === 1 ? n : n.parentElement);
    var found = el && el.closest(sel);
    return found && d.body.contains(found) ? found : null;
  }
  // An indent of the browser is a <blockquote> too, with a fixed style (Blink and WebKit write
  // « margin: 0 0 0 40px; border: none; padding: 0px; »); any other is a quote, even styled (a
  // centred paragraph made a quote keeps its text-align).
  var QUOTE = 'blockquote:not([style*="border: none"])';
  // command runs one of the browser's editing commands in the frame. The quote button undoes the
  // quote it stands in.
  // A background colour needs styleWithCSS in Firefox; the rest of the text keeps the HTML tags.
  function command(form, name, value, stay) {
    var d = restore(form, stay);
    if (!d) return;
    if (name === 'formatBlock' && value === 'blockquote' && within(d, QUOTE)) name = 'outdent';
    var css = name === 'hiliteColor';
    if (css) d.execCommand('styleWithCSS', false, true);
    d.execCommand(name, false, value);
    if (css) d.execCommand('styleWithCSS', false, false);
    if (sentinels) dropSentinels(d.body);
    remember(d);
    reportChange();
    reflect(form);
  }

  // « Par défaut » takes a font or a colour off: the command applies a sentinel, which replaces
  // whatever the selection held, and the sentinel then goes, leaving the text without any.
  var SENTINEL_FONT = 'fluid-ng-defaut';
  var SENTINEL_COLOR = '#010203';
  var SENTINEL_RGB = 'rgb(1, 2, 3)';
  var sentinels = false;
  function byDefault(form, name, stay) {
    sentinels = true;
    command(form, name, name === 'fontName' ? SENTINEL_FONT : SENTINEL_COLOR, stay);
  }
  function dropSentinels(ed) {
    ed.querySelectorAll('font[face="' + SENTINEL_FONT + '"]').forEach(function (f) { f.removeAttribute('face'); });
    ed.querySelectorAll('font[color="' + SENTINEL_COLOR + '"]').forEach(function (f) { f.removeAttribute('color'); });
    ed.querySelectorAll('[style*="' + SENTINEL_FONT + '"], [style*="' + SENTINEL_RGB + '"]').forEach(function (el) {
      if (el.style.fontFamily.indexOf(SENTINEL_FONT) >= 0) el.style.removeProperty('font-family');
      if (el.style.color === SENTINEL_RGB) el.style.removeProperty('color');
      if (el.style.backgroundColor === SENTINEL_RGB) el.style.removeProperty('background-color');
      if (!el.getAttribute('style')) el.removeAttribute('style');
    });
  }

  // Sizes are Classic's, in points, where fontSize knows only 1 to 7: 7 marks the selection, then
  // the mark takes its size in points, and as a fallback, for a client that reads no style, the
  // nearest of the seven. On a caret alone, the mark comes with the next text typed: sizing waits
  // for it.
  var SIZE_MARK = 'font[size="7"], [style*="xxx-large"]';
  var LEGACY_PX = [10, 13, 16, 18, 24, 32, 48]; // what sizes 1 to 7 measure
  var sizing = null; // { pt, before }: the size chosen, and the marks already in the text
  function legacySize(pt) {
    var px = pt * 4 / 3, best = 0;
    LEGACY_PX.forEach(function (v, i) { if (Math.abs(v - px) < Math.abs(LEGACY_PX[best] - px)) best = i; });
    return best + 1;
  }
  function fontSize(form, pt, stay) {
    var d = restore(form, stay);
    if (!d) return;
    sizing = { pt: pt, before: new Set(d.body.querySelectorAll(SIZE_MARK)) };
    d.execCommand('fontSize', false, '7');
    sized(d.body);
    remember(d);
    reportChange();
    reflect(form);
  }
  function sized(ed) {
    if (!sizing) return;
    var done = false;
    ed.querySelectorAll(SIZE_MARK).forEach(function (el) {
      if (sizing.before.has(el)) return;
      done = true;
      if (sizing.pt) el.style.fontSize = sizing.pt + 'pt'; else el.style.removeProperty('font-size');
      if (el.localName === 'font') {
        if (sizing.pt) el.setAttribute('size', String(legacySize(sizing.pt))); else el.removeAttribute('size');
      }
      if (!el.getAttribute('style')) el.removeAttribute('style');
    });
    if (done) sizing = null;
  }

  // A box of the bar opens above it, under the button that opened it, inside the panel.
  function place(form, box, opener) {
    var bar = form.querySelector('#r-outils');
    box.style.left = Math.max(8, Math.min(opener.offsetLeft, bar.clientWidth - box.offsetWidth - 8)) + 'px';
  }
  // The palette serves both colours; it remembers which button opened it.
  var paletteFor = null;
  function openPalette(form, opener, byKeyboard) {
    var p = form.querySelector('#r-palette');
    var again = paletteFor === opener;
    closePalette(form, false);
    closeLink(form, false);
    closeTable(form, false);
    if (again) return;
    paletteFor = opener;
    opener.setAttribute('aria-expanded', 'true');
    p.setAttribute('aria-label', opener.getAttribute('aria-label'));
    p.hidden = false;
    place(form, p, opener);
    if (byKeyboard) p.querySelector('button').focus();
  }

  // The link box: an address and the text shown. On a link, it shows them, and offers to take the
  // link off. An address is http(s) or mailto; « exemple.fr » and « nom@exemple.fr » are completed.
  function linkAddress(v) {
    v = v.trim();
    if (/\s/.test(v)) return '';
    if (/^(https?:\/\/[^\/\s]+|mailto:[^@\s]+@[^@\s]+)/i.test(v)) return v;
    if (/^[^@\/:]+@[^@\/:]+\.[^@\/:]+$/.test(v)) return 'mailto:' + v;
    if (/^[a-z0-9-]+(\.[a-z0-9-]+)+([\/?#]\S*)?$/i.test(v)) return 'https://' + v;
    return '';
  }
  function linkBox(form) { return form && form.querySelector('#r-lien'); }
  function openLink(form) {
    var box = linkBox(form);
    var opener = form.querySelector('[data-action="lien"]');
    var ed = editorOf(form);
    if (!box || !ed || frameOf(form).hidden) return;
    if (!box.hidden) { closeLink(form, true); return; }
    closePalette(form, false);
    closeTable(form, false);
    var d = restore(form, true);
    remember(d); // the field is about to take the focus: the selection is kept as it is now
    var a = within(d, 'a[href]');
    var shown = d.getSelection().toString().trim();
    box.querySelector('#r-lien-adresse').value = a ? a.getAttribute('href') : (linkAddress(shown) ? shown : '');
    box.querySelector('#r-lien-texte').value = a ? a.textContent : shown;
    box.querySelector('[data-action="lien-retirer"]').hidden = !a;
    opener.setAttribute('aria-expanded', 'true');
    box.hidden = false;
    place(form, box, opener);
    var first = box.querySelector('#r-lien-adresse');
    first.focus();
    first.select();
  }
  function closeLink(form, back) {
    var box = linkBox(form);
    if (!box || box.hidden) return;
    box.hidden = true;
    var opener = form.querySelector('[data-action="lien"]');
    opener.setAttribute('aria-expanded', 'false');
    if (back) restore(form);
  }
  // The link around the caret is replaced as a whole: its address, or its text, changes.
  function selectLink(d) {
    var a = within(d, 'a[href]');
    if (!a) return null;
    var r = d.createRange();
    r.selectNode(a);
    var s = d.getSelection();
    s.removeAllRanges();
    s.addRange(r);
    return a;
  }
  function applyLink(form) {
    var box = linkBox(form);
    var address = linkAddress(box.querySelector('#r-lien-adresse').value);
    if (!address) { announce(T('Give an http(s) address, or an email address.')); box.querySelector('#r-lien-adresse').focus(); return; }
    var text = box.querySelector('#r-lien-texte').value.trim();
    closeLink(form, false);
    var d = restore(form);
    if (!d) return;
    selectLink(d);
    var s = d.getSelection();
    if (!s.isCollapsed && (!text || text === s.toString().trim())) {
      d.execCommand('createLink', false, address);
    } else {
      var a = d.createElement('a');
      a.setAttribute('href', address);
      a.textContent = text || address.replace(/^mailto:/i, '');
      d.execCommand('insertHTML', false, a.outerHTML);
    }
    remember(d);
    reportChange();
    reflect(form);
  }
  function removeLink(form) {
    closeLink(form, false);
    var d = restore(form);
    if (!d || !selectLink(d)) return;
    d.execCommand('unlink');
    remember(d);
    reportChange();
    reflect(form);
  }

  // « Coller en texte »: while it is pressed, what is pasted comes in as its text alone.
  function pasteText(form, e) {
    var on = form.querySelector('[data-action="coller-texte"][aria-pressed="true"]');
    var text = on && e.clipboardData ? e.clipboardData.getData('text/plain') : '';
    if (!text) return false;
    e.preventDefault();
    e.target.ownerDocument.execCommand('insertText', false, text);
    return true;
  }

  // The writing direction goes on the blocks the selection covers (dir), not on the text: a
  // paragraph is read one way. Text right in the body gets a block of its own first.
  var BLOCK = 'p, div, h1, h2, h3, h4, h5, h6, li, pre, blockquote, td, th';
  function blocksOf(d) {
    var s = d.getSelection();
    var r = s.getRangeAt(0);
    var found = Array.prototype.filter.call(d.body.querySelectorAll(BLOCK), function (b) {
      return r.intersectsNode(b) && !b.querySelector(BLOCK);
    });
    if (!found.length) {
      var n = r.startContainer;
      var b = (n.nodeType === 1 ? n : n.parentElement).closest(BLOCK);
      if (b && d.body.contains(b)) found = [b];
    }
    return found;
  }
  function direction(form, dir) {
    var d = restore(form);
    if (!d) return;
    var blocks = blocksOf(d);
    if (!blocks.length) {
      d.execCommand('formatBlock', false, 'div');
      blocks = blocksOf(d);
    }
    blocks.forEach(function (b) { b.setAttribute('dir', dir); });
    remember(d);
    reportChange();
    reflect(form);
  }

  // Tables. Outside a table, the box offers a grid up to 8 × 8; in one, what a row or a column
  // can do. The table is Classic's (table_default_attributes and _styles), and goes in through
  // insertHTML, which undo knows; rows and columns change by hand, which it does not.
  var TABLE_SIZE = 8;
  var TABLE_OPEN = '<table border="1" cellpadding="3" style="width: 90%; table-layout: fixed; border-collapse: collapse;"><tbody>';
  function tableBox(form) { return form && form.querySelector('#r-tableau'); }
  function openTable(form, byKeyboard) {
    var box = tableBox(form);
    var opener = form.querySelector('[data-action="tableau"]');
    var ed = editorOf(form);
    if (!box || !ed || frameOf(form).hidden) return;
    if (!box.hidden) { closeTable(form, true); return; }
    closePalette(form, false);
    closeLink(form, false);
    var d = restore(form, true);
    remember(d);
    var inCell = !!within(d, 'td, th');
    var grid = box.querySelector('.r-grille');
    if (!grid.firstChild) {
      for (var l = 1; l <= TABLE_SIZE; l++) {
        for (var c = 1; c <= TABLE_SIZE; c++) {
          var b = document.createElement('button');
          b.type = 'button';
          b.className = 'r-case';
          b.dataset.lignes = l;
          b.dataset.colonnes = c;
          b.setAttribute('aria-label', Tf('%s, %s', Nf(l, '%d row', '%d rows'), Nf(c, '%d column', '%d columns')));
          grid.append(b);
        }
      }
    }
    markGrid(box, 0, 0);
    grid.hidden = inCell;
    box.querySelector('.r-grille-taille').hidden = inCell;
    box.querySelector('.r-tableau-actions').hidden = !inCell;
    opener.setAttribute('aria-expanded', 'true');
    box.hidden = false;
    place(form, box, opener);
    if (byKeyboard) (inCell ? box.querySelector('.r-tableau-actions button') : grid.firstChild).focus();
  }
  function closeTable(form, back) {
    var box = tableBox(form);
    if (!box || box.hidden) return;
    box.hidden = true;
    form.querySelector('[data-action="tableau"]').setAttribute('aria-expanded', 'false');
    if (back) restore(form);
  }
  function markGrid(box, rows, cols) {
    box.querySelectorAll('.r-case').forEach(function (b) {
      b.classList.toggle('on', +b.dataset.lignes <= rows && +b.dataset.colonnes <= cols);
    });
    box.querySelector('.r-grille-taille').textContent = rows ? rows + ' × ' + cols : T('Choose the size');
  }
  function caretIn(d, node) {
    var r = d.createRange();
    r.selectNodeContents(node);
    r.collapse(true);
    var s = d.getSelection();
    s.removeAllRanges();
    s.addRange(r);
  }
  function insertTable(form, rows, cols) {
    closeTable(form, false);
    var d = restore(form);
    if (!d) return;
    var before = new Set(d.body.querySelectorAll('table'));
    var row = '<tr>' + new Array(cols + 1).join('<td><br></td>') + '</tr>';
    d.execCommand('insertHTML', false, TABLE_OPEN + new Array(rows + 1).join(row) + '</tbody></table><div><br></div>');
    var made = Array.prototype.find.call(d.body.querySelectorAll('table'), function (t) { return !before.has(t); });
    if (made) caretIn(d, made.querySelector('td'));
    remember(d);
    reportChange();
    reflect(form);
  }
  function tableAction(form, what) {
    closeTable(form, false);
    var d = restore(form);
    var cell = d && within(d, 'td, th');
    if (!cell) return;
    var row = cell.parentElement, table = cell.closest('table'), at = cell.cellIndex, target = null;
    function blank(like) {
      var c = d.createElement(like && like.localName === 'th' ? 'th' : 'td');
      c.append(d.createElement('br'));
      return c;
    }
    switch (what) {
      case 'ligne-avant':
      case 'ligne-apres': {
        var tr = d.createElement('tr');
        Array.prototype.forEach.call(row.cells, function () { tr.append(blank(null)); });
        row.parentNode.insertBefore(tr, what === 'ligne-avant' ? row : row.nextSibling);
        target = tr.cells[at];
        break;
      }
      case 'ligne-moins': {
        var next = row.nextElementSibling || row.previousElementSibling;
        row.remove();
        target = next && (next.cells[at] || next.cells[next.cells.length - 1]);
        break;
      }
      case 'colonne-avant':
      case 'colonne-apres':
        Array.prototype.forEach.call(table.rows, function (tr) {
          var ref = tr.cells[at], c = blank(ref);
          if (!ref) tr.append(c); else tr.insertBefore(c, what === 'colonne-avant' ? ref : ref.nextSibling);
          if (tr === row) target = c;
        });
        break;
      case 'colonne-moins':
        Array.prototype.forEach.call(table.rows, function (tr) { if (tr.cells[at]) tr.cells[at].remove(); });
        target = row.cells[at] || row.cells[row.cells.length - 1];
        break;
    }
    // A table left without a cell goes, as asked for the whole table.
    if (what === 'tableau-moins' || !table.querySelector('td, th')) {
      var r = d.createRange();
      r.setStartBefore(table);
      r.collapse(true);
      table.remove();
      var s = d.getSelection();
      s.removeAllRanges();
      s.addRange(r);
    } else if (target) caretIn(d, target);
    remember(d);
    reportChange();
    reflect(form);
  }

  // The HTML source. Its images are shown by placeholders (cid:fluid-ng-source-N), not by their
  // data: or their address on the front: the text stays readable, and the server's cleaning, on
  // the way back, would drop an address it does not know. The source goes back to the editor
  // cleaned by the server (/redaction/format, vers=source); sent as it is, it is cleaned at sending.
  var sourceImages = null; // placeholder → { src, cid, cls } of each image, while the source shows
  function sourceOf(form) { return form && form.querySelector('#r-source'); }
  function inSource(form) { var t = sourceOf(form); return !!t && !t.hidden; }
  function sourceMode(form, on) {
    var bar = form.querySelector('#r-outils');
    var button = bar.querySelector('[data-action="source"]');
    bar.querySelectorAll(':scope > button, :scope > select').forEach(function (c) {
      if (c !== button && c.dataset.action !== 'plus-outils') c.disabled = on;
    });
    button.setAttribute('aria-pressed', String(on));
    frameOf(form).hidden = on;
    sourceOf(form).hidden = !on;
    if (!on) sourceImages = null;
  }
  function toSource(form) {
    var ed = editorOf(form);
    if (!ed) return;
    closePalette(form, false);
    closeLink(form, false);
    closeTable(form, false);
    var copy = inert(ed.innerHTML);
    var n = 0;
    sourceImages = {};
    copy.content.querySelectorAll('img').forEach(function (img) {
      var src = img.getAttribute('src') || '';
      if (/^cid:/i.test(src)) return;
      var key = 'cid:fluid-ng-source-' + (++n);
      sourceImages[key] = { src: src, cid: img.dataset.cid || '', cls: img.getAttribute('class') || '' };
      img.setAttribute('src', key);
      ['data-cid', 'data-depot', 'class'].forEach(function (a) { img.removeAttribute(a); });
    });
    var t = sourceOf(form);
    t.value = copy.innerHTML;
    sourceMode(form, true);
    t.focus();
    t.setSelectionRange(0, 0);
  }
  // withImages puts the images back in HTML from the source. An upload that ended meanwhile is
  // read from the editor, which kept its images.
  function withImages(form, html) {
    var copy = inert(html);
    var ed = editorOf(form);
    copy.content.querySelectorAll('img').forEach(function (img) {
      var o = sourceImages && sourceImages[img.getAttribute('src')];
      if (!o) return;
      img.setAttribute('src', o.src);
      if (o.cls) img.setAttribute('class', o.cls);
      if (!o.cid) return;
      img.dataset.cid = o.cid;
      var live = ed && ed.querySelector('img[data-cid="' + CSS.escape(o.cid) + '"]');
      if (live && live.dataset.depot) img.dataset.depot = live.dataset.depot;
    });
    return copy.innerHTML;
  }
  function fromSource(form) {
    var t = sourceOf(form);
    var button = form.querySelector('[data-action="source"]');
    var data = new FormData();
    data.set('vers', 'source');
    data.set('corps', t.value);
    button.disabled = true;
    post(prefix + '/redaction/format', data).then(function (r) {
      if (!r.ok) throw new Error(String(r.status));
      return r.json();
    }).then(function (j) {
      var ed = editorOf(form);
      ed.innerHTML = withImages(form, j.html);
      sourceMode(form, false);
      focusEditor(form);
      reportChange();
    }).catch(function () {
      announce(T('The source could not go back into the editor. Try again.'));
    }).then(function () { button.disabled = false; });
  }
  function closePalette(form, back) {
    var p = form && form.querySelector('#r-palette');
    if (!p || p.hidden) return;
    p.hidden = true;
    var opener = paletteFor;
    paletteFor = null;
    if (!opener) return;
    opener.setAttribute('aria-expanded', 'false');
    if (back) opener.focus();
  }
  function moveInPalette(button, key) {
    var all = Array.prototype.slice.call(button.parentElement.querySelectorAll('button'));
    var i = all.indexOf(button);
    var step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -8, ArrowDown: 8 }[key];
    var j = Math.max(0, Math.min(all.length - 1, i + step));
    all[j].focus();
  }

  // reflect shows on the bar what the text around the caret holds: pressed buttons, its font, size
  // and paragraph style, or the lists' first line when it is none of theirs.
  var reflecting = false;
  function reflectSoon(form) {
    if (reflecting) return;
    reflecting = true;
    requestAnimationFrame(function () { reflecting = false; reflect(form); });
  }
  function flat(family) { return family.replace(/["']/g, '').replace(/\s*,\s*/g, ',').trim().toLowerCase(); }
  function pick(select, test) {
    var o = Array.prototype.find.call(select.options, function (x) { return x.value && test(x.value); });
    select.value = o ? o.value : select.options[0].value;
  }
  // styledBy is the element whose style the selection shows: that of the first text it holds. WebKit
  // starts a selection at the end of the text before it, whose style is not the one chosen.
  function styledBy(range) {
    var c = range.startContainer, o = range.startOffset;
    var first = c;
    if (!range.collapsed && !(c.nodeType === 3 && o < c.data.length)) {
      var from = c.nodeType === 1 ? c.childNodes[o] : null; // what the range starts before
      var w = c.ownerDocument.createTreeWalker(range.commonAncestorContainer, NodeFilter.SHOW_TEXT);
      w.currentNode = from || c;
      first = from && from.nodeType === 3 ? from : w.nextNode();
      if (!first || !range.intersectsNode(first)) first = c;
    }
    return first.nodeType === 1 ? first : first.parentElement;
  }
  function reflect(form) {
    var ed = editorOf(form);
    var bar = form && form.querySelector('#r-outils');
    if (!ed || !bar || bar.hidden) return;
    var d = ed.ownerDocument;
    var s = d.getSelection();
    if (!s || !s.rangeCount || !ed.contains(s.anchorNode)) return;
    bar.querySelectorAll('[data-commande][aria-pressed]').forEach(function (b) {
      var on = false;
      if (b.dataset.valeur === 'blockquote') on = !!within(d, QUOTE);
      else try { on = d.queryCommandState(b.dataset.commande); } catch (_) { on = false; }
      b.setAttribute('aria-pressed', on ? 'true' : 'false');
    });
    var style = d.defaultView.getComputedStyle(styledBy(s.getRangeAt(0)));
    bar.querySelectorAll('[data-sens]').forEach(function (b) { b.setAttribute('aria-pressed', String(style.direction === b.dataset.sens)); });
    var family = flat(style.fontFamily);
    pick(bar.querySelector('[data-choix="fontName"]'), function (v) { return flat(v) === family; });
    var pt = String(Math.round(parseFloat(style.fontSize) * 7.5) / 10);
    pick(bar.querySelector('[data-choix="fontSize"]'), function (v) { return v === pt; });
    var block = '';
    try { block = String(d.queryCommandValue('formatBlock')).toLowerCase(); } catch (_) { block = ''; }
    pick(bar.querySelector('[data-choix="formatBlock"]'), function (v) { return v === block; });
  }

  // The bar is one stop of the tab order (a toolbar): the arrows move along it.
  function tools(bar) {
    return Array.prototype.filter.call(bar.querySelectorAll(':scope > button, :scope > select'), function (c) {
      return c.getClientRects().length > 0 && !c.disabled;
    });
  }
  function rove(bar, current) {
    var all = bar.querySelectorAll(':scope > button, :scope > select');
    var visible = tools(bar);
    if (visible.indexOf(current) < 0) current = visible[0] || bar.querySelector(':scope > button:not(.r-sec)');
    all.forEach(function (c) { c.tabIndex = c === current ? 0 : -1; });
  }
  ['mouseover', 'focusin'].forEach(function (t) {
    document.addEventListener(t, function (e) {
      var square = e.target.closest && e.target.closest('#r-tableau .r-case');
      if (square) markGrid(square.closest('#r-tableau'), +square.dataset.lignes, +square.dataset.colonnes);
    });
  });
  document.addEventListener('focusin', function (e) {
    var bar = e.target.parentElement;
    if (bar && bar.id === 'r-outils') rove(bar, e.target);
  });
  function moveTool(bar, from, key) {
    var visible = tools(bar);
    var i = visible.indexOf(from);
    var j = key === 'Home' ? 0 : key === 'End' ? visible.length - 1 : (i + (key === 'ArrowRight' ? 1 : -1) + visible.length) % visible.length;
    rove(bar, visible[j]);
    visible[j].focus();
  }


  // Attaches what stays on the server, only its id travelling: a file of the Files module
  // (document), a mail whole (message), a contact as a vCard (contact).
  function attachDocument(form, id, name, field) {
    var zone = form.querySelector('#r-pieces');
    if (zone.querySelector('input[name="' + field + '"][value="' + CSS.escape(id) + '"]')) return null;
    var card = document.createElement('div');
    card.className = 'pj piece';
    var text = document.createElement('span');
    text.className = 'pj-texte';
    var label = document.createElement('span');
    label.className = 'pj-nom';
    label.textContent = name;
    text.append(label);
    var input = document.createElement('input');
    input.type = 'hidden';
    input.name = field;
    input.value = id;
    var remove = document.createElement('button');
    remove.type = 'button';
    remove.className = 'ibtn';
    remove.dataset.action = 'retirer-piece';
    remove.setAttribute('aria-label', Tf('Remove %s', name));
    remove.textContent = '×';
    card.append(text, input, remove);
    zone.insertBefore(card, zone.querySelector('.depot'));
    reportChange();
    return card;
  }

  // --- Events, delegated: the panel arrives and leaves with htmx ---

  // The button that sent says whether to archive too (data-archiver), whichever is the main one.
  function sendFrom(f, archive) {
    archive = archive && f.hasAttribute('data-archivable');
    if (f.dataset.envoi === 'rapide') sendQuick(f, archive); else sendCompose(f, false, archive);
  }
  document.addEventListener('submit', function (e) {
    var f = e.target.closest('[data-envoi]');
    if (!f) return;
    e.preventDefault();
    sendFrom(f, !!(e.submitter && e.submitter.hasAttribute('data-archiver')));
  });
  document.addEventListener('click', function (e) {
    var choice = e.target.closest('[data-action="joindre-fichier"], [data-action="joindre-mail"], [data-action="joindre-contact"]');
    var form = document.getElementById('redaction');
    if (!choice || !form) return;
    var field = { 'joindre-fichier': 'document', 'joindre-mail': 'message', 'joindre-contact': 'contact' }[choice.dataset.action];
    attachDocument(form, choice.dataset.id, choice.dataset.nom, field);
    var palette = document.getElementById('palette');
    if (field === 'message') { // several mails in one go: the palette stays, the chosen one says so
      markAttachedMails();
      return;
    }
    if (palette && palette.open) palette.close();
  });
  // The mails already attached say so in the palette, after every answer of the search too.
  function markAttachedMails() {
    var form = document.getElementById('redaction'), palette = document.getElementById('palette');
    if (!form || !palette) return;
    var joined = {};
    form.querySelectorAll('#r-pieces input[name="message"]').forEach(function (i) { joined[i.value] = true; });
    palette.querySelectorAll('[data-action="joindre-mail"]').forEach(function (row) {
      var mark = row.querySelector('.it-joint');
      if (!joined[row.dataset.id]) {
        if (mark) mark.remove();
        row.removeAttribute('data-joint');
        return;
      }
      row.setAttribute('data-joint', '');
      if (!mark) {
        mark = document.createElement('span');
        mark.className = 'it-joint';
        mark.textContent = 'joint';
        row.append(mark);
      }
    });
  }
  document.addEventListener('htmx:afterSwap', function (e) {
    if (e.target && e.target.closest && e.target.closest('#palette')) markAttachedMails();
  });
  document.addEventListener('input', function (e) {
    var form = e.target.closest('#redaction');
    if (!form) return;
    if (e.target.id === 'r-carnet-q') { // the address book's search is not the message
      clearTimeout(bookTimer);
      bookTimer = setTimeout(function () { searchBook(form, 0); }, 200);
      return;
    }
    if (e.target.getAttribute('role') === 'combobox') autocomplete(e.target);
    if (!e.target.matches('[type="datetime-local"]')) reportChange();
  });
  document.addEventListener('keydown', function (e) {
    if ((e.metaKey || e.ctrlKey) && !e.altKey && (e.key === 's' || e.key === 'S') && panel()) {
      e.preventDefault(); // the browser would save the page
      saveAndClose(panel());
      return;
    }
    // ⌘↵ sends, ⌘⇧↵ sends and archives, whatever the main button is.
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
      var f = e.target.closest('[data-envoi]');
      if (f) { e.preventDefault(); sendFrom(f, e.shiftKey); }
      return;
    }
    var form = panel();
    if (!form) return;
    // The table box, the link box, the palette, then the bar, take their keys before the panel.
    var tbox = tableBox(form);
    if (tbox && !tbox.hidden && (e.key === 'Escape' || /^Arrow/.test(e.key) && e.target.closest && e.target.closest('.r-grille, .r-tableau-actions'))) {
      e.preventDefault();
      if (e.key === 'Escape') closeTable(form, !!(e.target.closest && e.target.closest('#r-tableau')));
      else if (e.target.closest('.r-grille')) moveInPalette(e.target, e.key);
      else {
        var acts = Array.prototype.slice.call(tbox.querySelectorAll('.r-tableau-actions button'));
        var k = acts.indexOf(e.target) + (e.key === 'ArrowDown' || e.key === 'ArrowRight' ? 1 : -1);
        acts[(k + acts.length) % acts.length].focus();
      }
      return;
    }
    var box = linkBox(form);
    if (box && !box.hidden && (e.key === 'Escape' || e.key === 'Enter' && e.target.closest && e.target.closest('#r-lien input'))) {
      e.preventDefault();
      if (e.key === 'Escape') closeLink(form, true); else applyLink(form);
      return;
    }
    if (paletteFor && (e.key === 'Escape' || /^Arrow/.test(e.key) && e.target.closest && e.target.closest('#r-palette'))) {
      e.preventDefault();
      if (e.key === 'Escape') closePalette(form, !!(e.target.closest && e.target.closest('#r-palette')));
      else moveInPalette(e.target, e.key);
      return;
    }
    var bar = e.target.closest && e.target.closest('#r-outils');
    if (bar && /^(ArrowLeft|ArrowRight|Home|End)$/.test(e.key) && !e.target.closest('#r-palette, #r-lien, #r-tableau')) {
      e.preventDefault();
      moveTool(bar, e.target, e.key);
      return;
    }
    if (e.key === 'Escape' && !form.hidden) {
      var opened = form.querySelector('.sugs:not([hidden])');
      if (opened) { closeItList(opened.closest('.fld').querySelector('[role="combobox"]')); return; }
      if (document.querySelector('dialog[open]')) return;
      closeIt();
      return;
    }
    // ↵ implicitly submits a form: in the subject or the De selector, it would send the
    // message. The subject leads to the body, as expected.
    if (e.key === 'Enter' && e.target.closest('#redaction') && e.target.matches('input:not([role="combobox"]), select')) {
      e.preventDefault();
      if (e.target.id === 'r-objet') focusEditor(panel());
      if (e.target.id === 'r-carnet-q') { clearTimeout(bookTimer); searchBook(panel(), 0); }
      return;
    }
    if (e.target.getAttribute('role') !== 'combobox') return;
    var field = e.target;
    var active = listOf(field).querySelector('.sug[aria-selected="true"]');
    var openedList = !listOf(field).hidden;
    if (e.key === 'ArrowDown' && openedList) { e.preventDefault(); moveSuggestion(field, 1); }
    else if (e.key === 'ArrowUp' && openedList) { e.preventDefault(); moveSuggestion(field, -1); }
    else if ((e.key === 'Enter' || e.key === 'Tab') && openedList && active) { e.preventDefault(); choose(field, active); }
    else if (e.key === 'Enter' || e.key === ',' || e.key === ';') {
      if (field.value.trim()) {
        e.preventDefault();
        validate(field);
        if (e.key === 'Enter' && field.value.trim()) entryExpected = field;
      } else if (e.key === 'Enter') e.preventDefault();
    } else if (e.key === 'Backspace' && !field.value) {
      var last = field.previousElementSibling;
      if (last && last.classList.contains('rcp')) { last.remove(); reportChange(); }
    }
  });
  // A list pasted in a recipient field: the field would swallow the line breaks and keep one text, so each address of it is
  // taken at once. A single address pasted goes in the field as usual.
  document.addEventListener('paste', function (e) {
    var field = e.target;
    if (!field.getAttribute || field.getAttribute('role') !== 'combobox' || !field.closest('#redaction') || !field.closest('.fld[data-champ]')) return;
    var pasted = e.clipboardData ? e.clipboardData.getData('text') : '';
    if (!/[,;\r\n]/.test(pasted)) return;
    e.preventDefault();
    var v = field.value, from = field.selectionStart === null ? v.length : field.selectionStart, to = field.selectionEnd === null ? v.length : field.selectionEnd;
    validate(field, v.slice(0, from) + pasted + v.slice(to));
    closeItList(field);
  });
  document.addEventListener('focusout', function (e) {
    if (e.target.getAttribute && e.target.getAttribute('role') === 'combobox' && e.target.closest('#redaction')) {
      var field = e.target;
      setTimeout(function () {
        if (!field.isConnected) return;
        if (!listOf(field).contains(document.activeElement)) { closeItList(field); validate(field); }
      }, 150);
    }
  });
  document.addEventListener('mousedown', function (e) {
    // A click on the bar must not take the focus (and the selection) away from the editor. Its
    // lists open as lists do; restore() gives the selection back.
    if (e.target.closest('#r-outils') && !e.target.closest('select, input, label')) e.preventDefault();
  });
  document.addEventListener('click', function (e) {
    var form = panel();
    var sug = e.target.closest('.sug');
    if (sug) { choose(sug.closest('.fld').querySelector('[role="combobox"]'), sug); return; }
    if (paletteFor && !e.target.closest('#r-palette, [data-teintes]')) closePalette(form, false);
    if (!e.target.closest('#r-lien, [data-action="lien"]')) closeLink(form, false);
    if (!e.target.closest('#r-tableau, [data-action="tableau"]')) closeTable(form, false);
    var square = e.target.closest('#r-tableau .r-case');
    if (square) { insertTable(form, +square.dataset.lignes, +square.dataset.colonnes); return; }
    var op = e.target.closest('#r-tableau [data-tableau]');
    if (op) { tableAction(form, op.dataset.tableau); return; }
    var sens = e.target.closest('#redaction [data-sens]');
    if (sens) { direction(form, sens.dataset.sens); return; }
    var swatch = e.target.closest('#r-palette [data-teinte]');
    if (swatch && paletteFor) {
      var name = paletteFor.dataset.teintes;
      closePalette(form, false);
      if (swatch.dataset.teinte) command(form, name, swatch.dataset.teinte); else byDefault(form, name);
      return;
    }
    var colours = e.target.closest('#redaction [data-teintes]');
    if (colours) { openPalette(form, colours, e.detail === 0); return; }
    var cmd = e.target.closest('#redaction [data-commande]');
    if (cmd) { command(form, cmd.dataset.commande, cmd.dataset.valeur); return; }
    // The menu's other sending: Envoyer et archiver, or Envoyer when that is the main button.
    var other = e.target.closest('#r-menu [data-envoyer]');
    if (other && form) {
      form.querySelector('#r-menu').hidden = true;
      form.querySelector('[data-action="programmer"]').setAttribute('aria-expanded', 'false');
      sendFrom(form, other.dataset.envoyer === 'archiver');
      return;
    }
    var q = e.target.closest('[data-quand]');
    if (q && form) {
      var d = new Date();
      var mode = q.dataset.quand;
      if (mode === 'choisi') {
        var v = form.querySelector('#r-quand').value;
        if (!v) { announce(T('Choose a date.')); return; }
        schedule(form, v);
        return;
      }
      d.setHours(8, 0, 0, 0);
      d.setDate(d.getDate() + (mode === 'demain' ? 1 : ((8 - d.getDay()) % 7 || 7)));
      schedule(form, hourLocal(d));
      return;
    }
    var a = e.target.closest('[data-action]');
    if (!a || !form) return;
    switch (a.dataset.action) {
      case 'fermer-redaction': closeIt(); break;
      case 'enregistrer-brouillon': saveAndClose(form); break;
      case 'reduire':
        form.classList.toggle('reduite');
        form.classList.remove('plein');
        showOverlay(!form.classList.contains('reduite'));
        break;
      case 'plein-ecran': form.classList.toggle('plein'); form.classList.remove('reduite'); showOverlay(true); break;
      case 'retirer': a.closest('.rcp').remove(); reportChange(); break;
      case 'developper': expandList(form, a.closest('.rcp')); break;
      case 'retirer-piece': a.closest('.piece').remove(); reportChange(); break;
      case 'carnet-destinataires': openBook(form); break; // not « carnet »: front.js creates one
      case 'montrer':
        form.querySelector('.fld[data-champ="' + a.dataset.cible + '"]').hidden = false;
        form.querySelector('.fld[data-champ="' + a.dataset.cible + '"] input[role="combobox"]').focus();
        a.hidden = true;
        break;
      case 'plus-outils': {
        var bar = form.querySelector('#r-outils');
        bar.classList.toggle('tout');
        a.setAttribute('aria-expanded', String(bar.classList.contains('tout')));
        rove(bar, a);
        break;
      }
      case 'joindre': form.querySelector('#r-fichiers').click(); break;
      case 'image': form.querySelector('#r-fichier-image').click(); break;
      case 'programmer': {
        var m = form.querySelector('#r-menu');
        m.hidden = !m.hidden;
        a.setAttribute('aria-expanded', String(!m.hidden));
        break;
      }
      case 'lien': openLink(form); break;
      case 'lien-poser': applyLink(form); break;
      case 'lien-retirer': removeLink(form); break;
      case 'tableau': openTable(form, e.detail === 0); break;
      case 'source': if (inSource(form)) fromSource(form); else toSource(form); break;
      case 'coller-texte': a.setAttribute('aria-pressed', String(a.getAttribute('aria-pressed') !== 'true')); break;
      case 'abandonner': {
        var id = form.querySelector('[name="id"]').value;
        var data = new FormData();
        data.set('id', id);
        var end = function () { removePanel(); announce(T('Draft deleted.')); };
        if (id) post(prefix + '/redaction/abandonner', data).then(end); else end();
        break;
      }
    }
  });
  // The signature follows the From choice. What the user wrote stays: only the signature block moves.
  function applySignature(form, id) {
    applyCard(form, id);
    if (isPlain(form)) { applySignatureText(form, id); return; }
    swapSignature(form, id);
  }
  // The signature the From choice brings, its id: none for a choice without one.
  function selectedSignature(form) {
    var de = form.querySelector('#r-de');
    return de && de.selectedOptions[0] ? de.selectedOptions[0].dataset.signature : '';
  }
  // The signature block of the HTML body becomes the signature of id, or goes when there is none.
  function swapSignature(form, id) {
    var editor = editorOf(form) || form.querySelector('#r-initial').content;
    var current = Array.prototype.find.call(editor.children, function (c) { return c.classList.contains('signature'); });
    var source = id ? form.querySelector('template[data-signature="' + CSS.escape(id) + '"]') : null;
    if (!source) { if (current) current.remove(); return; }
    var block = (editor.ownerDocument || document).createElement('div');
    block.className = 'signature';
    block.appendChild((editor.ownerDocument || document).importNode(source.content, true));
    if (current) current.replaceWith(block);
    else editor.insertBefore(block, editor.children[1] || null);
  }
  // The signature's card (vCard) follows it: the one of the signature left goes, the new one's
  // comes, as Classic attaches it.
  function applyCard(form, id) {
    form.querySelectorAll('#r-pieces .piece[data-carte]').forEach(function (p) { p.remove(); });
    var source = id ? form.querySelector('template[data-signature="' + CSS.escape(id) + '"]') : null;
    if (!source || !source.dataset.carte) return;
    var card = attachDocument(form, source.dataset.carte, T('Business card.vcf'), 'contact');
    if (card) card.dataset.carte = '';
  }
  // In plain text the signature is the paragraph that starts with « -- »: it is replaced,
  // removed, or put before the quoted text when there was none.
  function applySignatureText(form, id) {
    var raw = form.querySelector('#r-brut'), v = raw.value;
    var source = id ? form.querySelector('template[data-signature="' + CSS.escape(id) + '"]') : null;
    var sig = source ? source.dataset.texte : '';
    // A signature with an image brings its words only: the format is not changed under the person's hands, who is told.
    if (source && source.content.querySelector('img')) announce(T('The image of this signature does not go in plain text: only its text is added.'));
    var start = v.indexOf('-- \n');
    if (start >= 0) {
      var end = v.indexOf('\n\n', start);
      if (end < 0) end = v.length;
      if (sig) raw.value = v.slice(0, start) + sig + v.slice(end);
      else raw.value = v.slice(0, start).replace(/\n+$/, '\n\n') + v.slice(end).replace(/^\n+/, '');
      return;
    }
    if (!sig) return;
    var quote = v.search(/\n((?:Le|On) .* (?:a écrit|wrote)\s?:|----- (?:Mail transféré|Forwarded message) -----)\n/);
    raw.value = quote >= 0 ? v.slice(0, quote) + '\n' + sig + '\n' + v.slice(quote) : v.replace(/\n*$/, '') + '\n\n' + sig;
  }
  // The copy an identity brings goes with it: the address of the identity left is taken away, the new one's put in, never twice.
  // What the writer typed is not touched: only the badges that came with an identity carry data-identite.
  function applyIdentityBcc(form, option) {
    var field = fieldOf(form, 'cci');
    if (!field) return;
    field.querySelectorAll('.rcp[data-identite]').forEach(function (b) { b.remove(); });
    (option.dataset.cci || '').split(',').filter(Boolean).forEach(function (a) {
      if (badgeOf(form, 'a', a) || badgeOf(form, 'cc', a) || badgeOf(form, 'cci', a)) return;
      createBadge(field.querySelector('input[role="combobox"]'), a, '', false).dataset.identite = '';
      field.hidden = false;
    });
  }
  document.addEventListener('change', function (e) {
    if (e.target.matches && e.target.matches('#r-de')) {
      applyIdentityBcc(e.target.closest('#redaction'), e.target.selectedOptions[0]);
      applySignature(e.target.closest('#redaction'), e.target.selectedOptions[0].dataset.signature);
      reportChange();
    }
    if (e.target.id === 'r-format') switchFormat(e.target.closest('#redaction'), e.target);
    if (e.target.id === 'r-carnet-source') searchBook(e.target.closest('#redaction'), 0);
    // The bar's lists: the first line of each takes the value off. Chosen with the mouse, the text
    // gets the focus back; with the keyboard, the list keeps it, or the next key typed (« 18 » for
    // 18 pt) would land in the text, over the selection.
    var list = e.target.closest && e.target.closest('#redaction [data-choix]');
    if (!list) return;
    var form = list.closest('#redaction');
    var v = list.value;
    if (list.dataset.choix === 'fontSize') fontSize(form, v ? Number(v) : 0, listKeyed);
    else if (list.dataset.choix === 'fontName' && !v) byDefault(form, 'fontName', listKeyed);
    else command(form, list.dataset.choix, v, listKeyed);
  });
  var listKeyed = false;
  document.addEventListener('keydown', function (e) { if (e.target.closest && e.target.closest('[data-choix]')) listKeyed = true; }, true);
  document.addEventListener('mousedown', function (e) { if (e.target.closest && e.target.closest('[data-choix]')) listKeyed = false; }, true);
  document.addEventListener('change', function (e) {
    if (e.target.id === 'r-fichiers') {
      Array.prototype.forEach.call(e.target.files, addFile);
      e.target.value = '';
    }
    if (e.target.id === 'r-fichier-image') {
      var f = e.target.closest('#redaction');
      Array.prototype.forEach.call(e.target.files, function (file) { insertImage(f, file); });
      e.target.value = '';
    }
  });
  // File drop on the panel.
  ['dragenter', 'dragover'].forEach(function (t) {
    document.addEventListener(t, function (e) {
      var z = e.target.closest && e.target.closest('#r-zone');
      if (z && e.dataTransfer && Array.prototype.indexOf.call(e.dataTransfer.types, 'Files') >= 0) { e.preventDefault(); z.classList.add('survol'); }
    });
  });
  ['dragleave', 'drop'].forEach(function (t) {
    document.addEventListener(t, function (e) {
      var z = document.getElementById('r-zone');
      if (z) z.classList.remove('survol');
      if (t === 'drop' && e.target.closest && e.target.closest('#r-zone') && e.dataTransfer.files.length) {
        e.preventDefault();
        Array.prototype.forEach.call(e.dataTransfer.files, addFile);
      }
    });
  });
  // What is typed while the panel arrives goes back to it, instead of triggering shortcuts.
  var buffer = null;
  document.addEventListener('htmx:beforeRequest', function (e) {
    if (e.detail.target && e.detail.target.id === 'redaction-zone') buffer = '';
  });
  document.addEventListener('htmx:afterRequest', function (e) {
    if (e.detail.target && e.detail.target.id === 'redaction-zone' && !e.detail.successful) buffer = null;
  });
  document.addEventListener('keydown', function (e) {
    if (buffer === null || e.key.length !== 1 || e.metaKey || e.ctrlKey || e.altKey) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    buffer += e.key;
  }, true);
  function initialize() {
    var form = panel();
    if (!form) return;
    modified = false;
    caret = null;
    sizing = null;
    sentinels = false;
    paletteFor = null;
    sourceImages = null;
    var bar = form.querySelector('#r-outils');
    if (bar) rove(bar);
    setupFrame(form);
    if (form.hasAttribute('data-annuler-programmation')) cancelSchedule(form);
    var field = form.querySelector('#r-a');
    if (form.querySelector('[name="a"]') && !isPlain(form)) {
      // What is typed meanwhile waits for the frame, then goes into it. A frame that never comes
      // must not keep the keyboard: after a few seconds, typing goes back to the page.
      setTimeout(function () { if (!editorOf(form)) buffer = null; }, 4000);
      whenReady(form, function (ed) {
        focusEditor(form);
        var waiting = buffer;
        buffer = null;
        if (waiting) ed.ownerDocument.execCommand('insertText', false, waiting);
      });
      return;
    }
    if (form.querySelector('[name="a"]')) {
      var raw = form.querySelector('#r-brut');
      raw.focus();
      raw.setSelectionRange(0, 0);
    } else if (field) field.focus();
    var keystroke = buffer;
    buffer = null;
    if (keystroke) document.execCommand('insertText', false, keystroke);
  }
  document.addEventListener('htmx:afterSwap', function (e) {
    if (e.detail.target && e.detail.target.id === 'redaction-zone') initialize();
  });
  initialize();
})();
