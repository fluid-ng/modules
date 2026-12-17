// zcs-ng (front project) — compose: recipients as badges, completion, minimal editor,
// attachments, draft saved as you go, send cancellable for 10 seconds.
//
// Deferred send is played out here: during the 10 s, the form stays in the page, hidden, and the
// message has not left. A draft is saved beforehand: if the browser dies, nothing is
// lost. If one leaves the page, the send goes out immediately (sendBeacon).
(function () {
  'use strict';

  var SEND_DELAY = 10000;
  var DRAFT_DELAY = 3000;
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

  function post(url, data) {
    return fetch(url, { method: 'POST', body: data, credentials: 'same-origin',
      headers: { 'X-CSRF-Token': csrf(), 'X-Front': '1' } });
  }

  // The editor's body joins the form before any read.
  function prepare(form) {
    var t = form.querySelector('#r-texte');
    if (t) form.querySelector('#r-corps').value = t.innerHTML;
    form.querySelectorAll('.fld[data-champ] input[role="combobox"]').forEach(function (c) { validate(c); });
  }
  function hasContent(form) {
    var t = form.querySelector('#r-texte');
    var withoutSignature = t ? t.cloneNode(true) : null;
    if (withoutSignature) withoutSignature.querySelectorAll('.signature').forEach(function (s) { s.remove(); });
    return !!(form.querySelector('.rcp') || form.querySelector('#r-objet').value.trim() ||
      (withoutSignature && withoutSignature.textContent.trim()) || form.querySelector('.piece'));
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

  function createBadge(field, email, displayName) {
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
    cross.setAttribute('aria-label', 'Retirer ' + label);
    cross.textContent = '×';
    template.append(av, n, cache, cross);
    rcps.insertBefore(template, field);
    reportChange();
  }

  // What remains typed becomes a badge, if it is an address. Otherwise, the text stays visible.
  function validate(field) {
    var v = field.value.trim().replace(/[,;]$/, '');
    if (/^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/.test(v)) {
      createBadge(field, v, '');
      field.value = '';
    }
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
    createBadge(field, sug.dataset.email, sug.dataset.nom);
    field.value = '';
    closeItList(field);
    field.focus();
  }

  // --- Brouillon ---

  function state(t) { var e = document.getElementById('r-etat'); if (e) e.textContent = t; }
  function reportChange() {
    modified = true;
    clearTimeout(timerDraft);
    timerDraft = setTimeout(function () { save(false); }, DRAFT_DELAY);
  }
  // Dropped files join the draft only at closing: an upload identifier is only
  // good once, and Zimbra then renumbers the parts.
  function save(withAttachments) {
    var form = panel();
    if (!form || !modified || !hasContent(form)) return Promise.resolve();
    clearTimeout(timerDraft);
    prepare(form);
    var data = new FormData(form);
    if (!withAttachments) data.delete('pj');
    modified = false;
    return post(prefix + '/redaction/brouillon', data).then(function (r) {
      if (!r.ok) { modified = true; state('Brouillon non enregistré'); return null; }
      return r.json().then(function (j) {
        form.querySelector('[name="id"]').value = j.id;
        state('Brouillon enregistré à ' + j.heure);
      });
    }).catch(function () { modified = true; state('Brouillon non enregistré'); });
  }
  function removePanel() {
    clearTimeout(timerDraft);
    modified = false;
    var z = document.getElementById('redaction-zone');
    if (z) z.textContent = '';
    refresh();
  }
  function closeIt() {
    var form = panel();
    if (!form) return;
    if (!hasContent(form) || !modified) {
      var z = document.getElementById('redaction-zone');
      clearTimeout(timerDraft);
      if (z) z.textContent = '';
      return;
    }
    save(true).then(function () { removePanel(); announce('Brouillon enregistré.'); });
  }

  // --- Envoi annulable ---

  // A send or a draft changes the list and the counters: we reload them with the reading.
  function refresh() {
    var l = document.querySelector('.liste');
    if (!window.htmx || !l || l.dataset.dossier === 'recherche' || /\/nouveau$/.test(location.pathname)) return;
    window.htmx.ajax('GET', location.pathname + location.search + (location.search ? '&' : '?') + 'maj=1', { target: '#lecture', headers: { 'HX-Target': 'lecture' } });
  }
  function partir() {
    var e = sendingPending;
    if (!e) return;
    sendingPending = null;
    clearTimeout(e.minuteur);
    post(e.url, e.donnees).then(function (r) {
      if (!r.ok) throw new Error(String(r.status));
      if (isPanel(e.form) && e.form.isConnected) removePanel(); else refresh();
    }).catch(function () {
      announce('Le message n’est pas parti. Il reste dans vos brouillons.');
      if (isPanel(e.form) && e.form.isConnected) { e.form.hidden = false; showOverlay(true); }
    });
  }
  function showOverlay(yes) {
    var v = document.querySelector('.voile');
    if (v) v.hidden = !yes;
  }
  function defer(form, url, data) {
    if (sendingPending) partir(); // only one at a time: the previous one must not be lost
    sendingPending = { url: url, donnees: data, form: form, minuteur: setTimeout(partir, SEND_DELAY) };
    if (isPanel(form)) { form.hidden = true; showOverlay(false); }
    announce('Message envoyé.', 'Annuler', function () {
      var e = sendingPending;
      if (!e) return;
      sendingPending = null;
      clearTimeout(e.minuteur);
      if (isPanel(e.form)) { e.form.hidden = false; showOverlay(true); }
      else { e.form.querySelector('textarea').value = e.texte || ''; }
    }, SEND_DELAY);
  }
  function sendCompose(form) {
    prepare(form);
    if (!hasRecipients(form)) { announce('Ajoutez au moins un destinataire.'); return; }
    // In any field: a forgotten Cc must not go out without warning.
    var rest = Array.prototype.filter.call(form.querySelectorAll('input[role="combobox"]'), function (c) { return c.value.trim(); })[0];
    if (rest) { announce('Adresse illisible : ' + rest.value.trim()); rest.focus(); return; }
    clearTimeout(timerDraft);
    modified = true;
    save(false).then(function () {
      modified = false;
      defer(form, prefix + '/redaction/envoyer', new FormData(form));
    });
  }
  function sendQuick(form) {
    var t = form.querySelector('textarea');
    var text = t.value.trim();
    if (!text) return;
    var data = new FormData(form);
    defer(form, prefix + '/redaction/rapide', data);
    sendingPending.texte = t.value;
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
    data.set('csrf', csrf());
    navigator.sendBeacon(prefix + '/redaction/brouillon', data);
  });

  function schedule(form, value) {
    prepare(form);
    if (!hasRecipients(form)) { announce('Ajoutez au moins un destinataire.'); return; }
    var data = new FormData(form);
    data.set('quand', value);
    post(prefix + '/redaction/brouillon', data).then(function (r) {
      if (r.status === 422) { announce('Choisissez une date à venir.'); return; }
      if (!r.ok) { announce('Le serveur refuse l’envoi programmé.'); return; }
      removePanel();
      announce('Envoi programmé pour le ' + new Date(value).toLocaleString('fr-FR', { dateStyle: 'long', timeStyle: 'short' }) + '.');
    }).catch(function () { announce('Connexion impossible. Réessayez.'); });
  }
  function hourLocal(d) {
    var two = function (n) { return String(n).padStart(2, '0'); };
    return d.getFullYear() + '-' + two(d.getMonth() + 1) + '-' + two(d.getDate()) + 'T' + two(d.getHours()) + ':' + two(d.getMinutes());
  }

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
    cross.setAttribute('aria-label', 'Retirer ' + file.name);
    cross.textContent = '×';
    card.append(text, cross);
    zone.insertBefore(card, zone.querySelector('.depot'));
    sendsInProgress++;
    var x = new XMLHttpRequest();
    x.open('POST', prefix + '/redaction/joindre?nom=' + encodeURIComponent(file.name));
    x.setRequestHeader('X-CSRF-Token', csrf());
    x.setRequestHeader('Content-Type', file.type || 'application/octet-stream');
    x.upload.addEventListener('progress', function (e) { if (e.lengthComputable) bar.value = 100 * e.loaded / e.total; });
    x.addEventListener('loadend', function () {
      sendsInProgress--;
      if (x.status !== 200) {
        card.remove();
        announce(x.status === 413 ? file.name + ' est trop volumineux.' : file.name + ' n’a pas pu être joint.');
        return;
      }
      var size = document.createElement('span');
      size.className = 'discret';
      size.textContent = file.size < 1048576 ? Math.max(1, Math.round(file.size / 1024)) + ' Ko' : (file.size / 1048576).toFixed(1).replace('.', ',') + ' Mo';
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

  // Attaches a file of the Files module. It stays on the server: only its id travels.
  function attachDocument(form, id, name) {
    var zone = form.querySelector('#r-pieces');
    if (zone.querySelector('input[name="document"][value="' + CSS.escape(id) + '"]')) return;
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
    input.name = 'document';
    input.value = id;
    var remove = document.createElement('button');
    remove.type = 'button';
    remove.className = 'ibtn';
    remove.dataset.action = 'retirer-piece';
    remove.setAttribute('aria-label', 'Retirer ' + name);
    remove.textContent = '×';
    card.append(text, input, remove);
    zone.insertBefore(card, zone.querySelector('.depot'));
    reportChange();
  }

  // --- Events, delegated: the panel arrives and leaves with htmx ---

  document.addEventListener('submit', function (e) {
    var f = e.target.closest('[data-envoi]');
    if (!f) return;
    e.preventDefault();
    if (f.dataset.envoi === 'rapide') sendQuick(f); else sendCompose(f);
  });
  document.addEventListener('click', function (e) {
    var choice = e.target.closest('[data-action="joindre-fichier"]');
    var form = document.getElementById('redaction');
    if (!choice || !form) return;
    attachDocument(form, choice.dataset.id, choice.dataset.nom);
    var palette = document.getElementById('palette');
    if (palette && palette.open) palette.close();
  });
  document.addEventListener('input', function (e) {
    var form = e.target.closest('#redaction');
    if (!form) return;
    if (e.target.getAttribute('role') === 'combobox') autocomplete(e.target);
    if (!e.target.matches('[type="datetime-local"]')) reportChange();
  });
  document.addEventListener('keydown', function (e) {
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
      var f = e.target.closest('[data-envoi]');
      if (f) { e.preventDefault(); if (f.dataset.envoi === 'rapide') sendQuick(f); else sendCompose(f); }
      return;
    }
    var form = panel();
    if (!form) return;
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
      if (e.target.id === 'r-objet') { var text = document.getElementById('r-texte'); if (text) text.focus(); }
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
    // A click on the toolbar must not take the focus (and the selection) away from the editor.
    if (e.target.closest('[data-commande], [data-action="lien"]')) e.preventDefault();
  });
  document.addEventListener('click', function (e) {
    var form = panel();
    var sug = e.target.closest('.sug');
    if (sug) { choose(sug.closest('.fld').querySelector('[role="combobox"]'), sug); return; }
    var cmd = e.target.closest('[data-commande]');
    if (cmd) { document.execCommand(cmd.dataset.commande); reportChange(); return; }
    var q = e.target.closest('[data-quand]');
    if (q && form) {
      var d = new Date();
      var mode = q.dataset.quand;
      if (mode === 'choisi') {
        var v = form.querySelector('#r-quand').value;
        if (!v) { announce('Choisissez une date.'); return; }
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
      case 'reduire':
        form.classList.toggle('reduite');
        form.classList.remove('plein');
        showOverlay(!form.classList.contains('reduite'));
        break;
      case 'plein-ecran': form.classList.toggle('plein'); form.classList.remove('reduite'); showOverlay(true); break;
      case 'retirer': a.closest('.rcp').remove(); reportChange(); break;
      case 'retirer-piece': a.closest('.piece').remove(); reportChange(); break;
      case 'montrer':
        form.querySelector('.fld[data-champ="' + a.dataset.cible + '"]').hidden = false;
        form.querySelector('.fld[data-champ="' + a.dataset.cible + '"] input[role="combobox"]').focus();
        a.hidden = true;
        break;
      case 'joindre': form.querySelector('#r-fichiers').click(); break;
      case 'programmer': {
        var m = form.querySelector('#r-menu');
        m.hidden = !m.hidden;
        a.setAttribute('aria-expanded', String(!m.hidden));
        break;
      }
      case 'lien': {
        var address = window.getSelection().toString().trim();
        if (/^https?:\/\//.test(address)) { document.execCommand('createLink', false, address); reportChange(); }
        else announce('Sélectionnez une adresse en http(s) pour en faire un lien.');
        break;
      }
      case 'abandonner': {
        var id = form.querySelector('[name="id"]').value;
        var data = new FormData();
        data.set('id', id);
        var end = function () { removePanel(); announce('Brouillon supprimé.'); };
        if (id) post(prefix + '/redaction/abandonner', data).then(end); else end();
        break;
      }
    }
  });
  // The signature follows the From choice. What the user wrote stays: only the signature block moves.
  function applySignature(form, id) {
    var editor = form.querySelector('#r-texte');
    var current = editor.querySelector(':scope > .signature');
    var source = id ? form.querySelector('template[data-signature="' + CSS.escape(id) + '"]') : null;
    if (!source) { if (current) current.remove(); return; }
    var block = document.createElement('div');
    block.className = 'signature';
    block.appendChild(source.content.cloneNode(true));
    if (current) current.replaceWith(block);
    else editor.insertBefore(block, editor.children[1] || null);
  }
  document.addEventListener('change', function (e) {
    if (e.target.matches && e.target.matches('#r-de')) {
      applySignature(e.target.closest('#redaction'), e.target.selectedOptions[0].dataset.signature);
      reportChange();
    }
  });
  document.addEventListener('change', function (e) {
    if (e.target.id === 'r-fichiers') {
      Array.prototype.forEach.call(e.target.files, addFile);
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
    document.execCommand('styleWithCSS', false, false);
    document.execCommand('defaultParagraphSeparator', false, 'div');
    var field = form.querySelector('#r-a');
    if (form.querySelector('[name="a"]')) {
      var t = form.querySelector('#r-texte');
      t.focus();
      var s = window.getSelection();
      s.collapse(t, 0);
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
