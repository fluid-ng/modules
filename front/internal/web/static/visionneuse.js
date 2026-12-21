// SPDX-License-Identifier: AGPL-3.0-or-later
// Attachment viewer: an attachment opens in a panel beside the message, not in another tab. Images
// are drawn by the page, text (.txt, .csv…) is set by the page as text, never as HTML, and PDFs (and
// Office documents, converted to PDF by fluid-ng-convert or, without it, by Document Server) by the
// browser's own viewer, which brings pages, zoom and printing. Without JavaScript, the links open
// the attachment in a new tab, as before.
(function () {
  'use strict';
  var panel = document.getElementById('visionneuse');
  if (!panel) return;
  var bodyBox = panel.querySelector('[data-vis-corps]');
  var state = panel.querySelector('[data-vis-etat]');
  var corps = panel.closest('.corps');
  var items = [];   // the previewable attachments of the message being viewed
  var index = -1;
  var opener = null; // the link that opened the panel, to give the focus back
  // The request of the preview being prepared: dropped when another attachment is shown or the
  // panel closes, so that the server stops a conversion no one waits for.
  var pending = null;

  function drop() { if (pending) { pending.abort(); pending = null; } }

  function el(tag, cls) { var e = document.createElement(tag); if (cls) e.className = cls; return e; }

  function setState(text, withDownload, loading) {
    state.textContent = text || '';
    state.hidden = !text;
    state.classList.toggle('en-cours', !!loading);
    if (withDownload && items[index]) {
      var a = el('a', 'btn');
      a.href = items[index].dataset.telecharger;
      a.textContent = T('Download');
      state.appendChild(document.createElement('br'));
      state.appendChild(a);
    }
  }

  function clearView() {
    Array.prototype.slice.call(bodyBox.children).forEach(function (c) { if (c !== state) bodyBox.removeChild(c); });
  }

  function show(i) {
    var link = items[i];
    if (!link) return;
    drop();
    index = i;
    var name = link.querySelector('.pj-nom').textContent;
    var kind = link.dataset.visionneuse;
    panel.querySelector('[data-vis-nom]').textContent = name;
    panel.querySelector('[data-vis-nom]').title = name;
    var ext = panel.querySelector('[data-vis-ext]');
    ext.className = 'ext ext-' + (link.dataset.ext || '');
    ext.textContent = link.dataset.ext || '';
    panel.querySelector('[data-vis-pos]').textContent = items.length > 1 ? (i + 1) + ' / ' + items.length : '';
    panel.querySelector('[data-vis="telecharger"]').href = link.dataset.telecharger;
    panel.querySelector('[data-vis="precedent"]').disabled = i === 0;
    panel.querySelector('[data-vis="suivant"]').disabled = i === items.length - 1;
    panel.querySelector('[data-vis="imprimer"]').hidden = kind === 'image' || kind === 'texte';
    panel.dataset.genre = kind;
    items.forEach(function (it) { var p = it.closest('.pj'); if (p) p.classList.toggle('pj-vue', it === link); });
    clearView();
    if (kind === 'image') {
      setState('');
      var img = el('img', 'vis-image');
      img.alt = name;
      img.src = link.href;
      img.addEventListener('error', function () { setState(T('This image cannot be shown.'), true); });
      // A click switches between the whole image and its real size.
      img.addEventListener('click', function () { bodyBox.classList.toggle('vis-reelle'); });
      bodyBox.classList.remove('vis-reelle');
      bodyBox.appendChild(img);
    } else if (kind === 'texte' && window.fetch) {
      setState(T('Loading…'), false, true);
      var shownText = i;
      var ctrlText = window.AbortController ? new AbortController() : null;
      pending = ctrlText;
      var doneText = function () { if (pending === ctrlText) pending = null; };
      // text: the server's words, when it says why (not text, unreadable).
      var failedText = function (text) {
        if (index !== shownText) return;
        setState(text || T('This text could not be read.'), true);
      };
      fetch(link.href, { credentials: 'same-origin', signal: ctrlText && ctrlText.signal }).then(function (r) {
        if ((r.headers.get('Content-Type') || '').indexOf('text/plain') !== 0) { doneText(); failedText(); return; }
        var cut = r.headers.get('X-Apercu-Coupe') === '1';
        r.text().then(function (t) {
          doneText();
          if (index !== shownText) return;
          if (!r.ok) { failedText(t.trim().slice(0, 300)); return; }
          if (!t.trim()) { setState(T('This attachment is empty.'), true); return; }
          setState('');
          var pre = el('pre', 'apercu-texte vis-texte');
          pre.textContent = t;
          bodyBox.appendChild(pre);
          if (cut) {
            var note = el('p', 'secondaire vis-coupe');
            note.textContent = T('Only the first 256 KB are shown: download the attachment to read it in full.');
            bodyBox.appendChild(note);
          }
        }, function () { doneText(); failedText(); });
      }, function () { doneText(); failedText(); });
    } else {
      setState(kind === 'bureau' ? T('Preparing the preview…') : T('Loading…'), false, true);
      var shown = i;
      // text: the server's words, when it says why (too big, no preview, busy, too long).
      var failed = function (text) {
        if (index !== shown) return;
        clearView();
        panel.querySelector('[data-vis="imprimer"]').hidden = true;
        setState(text || T('The preview of this document could not be prepared.'), true);
      };
      var load = function () {
        if (index !== shown) return; // another attachment was chosen meanwhile
        var frame = el('iframe', 'vis-pdf');
        frame.title = Tf('Preview of %s', name);
        frame.addEventListener('load', function () { setState(''); frame.classList.add('pret'); });
        // Open parameters of PDF viewers (Adobe's, followed by Chrome and Firefox): fit the page
        // width, without the thumbnails column, which would take half of the panel.
        frame.src = link.href + '#view=FitH&navpanes=0';
        bodyBox.appendChild(frame);
      };
      if (kind === 'bureau' && window.fetch) {
        // A frame cannot tell a failed conversion from a document: ask first, without reading the
        // PDF. The frame's own request then finds the conversion kept, by Document Server or by
        // the front.
        var ctrl = window.AbortController ? new AbortController() : null;
        pending = ctrl;
        // This request is over: never another one's, shown since.
        var settle = function () { if (ctrl) ctrl.abort(); if (pending === ctrl) pending = null; };
        fetch(link.href, { credentials: 'same-origin', signal: ctrl && ctrl.signal }).then(function (r) {
          var type = r.headers.get('Content-Type') || '';
          if (r.ok && type.indexOf('application/pdf') === 0) {
            settle();
            load();
            return;
          }
          // A refusal in plain text says why, in words for the reader: they are shown as they are.
          if (type.indexOf('text/plain') !== 0) {
            settle();
            failed();
            return;
          }
          r.text().then(function (t) { settle(); failed(t.trim().slice(0, 300)); }, function () { settle(); failed(); });
        }, function () { settle(); failed(); });
      } else {
        load();
      }
    }
  }

  function open(link) {
    var scope = link.closest('.msg') || link.closest('#lecture') || document;
    items = Array.prototype.slice.call(scope.querySelectorAll('[data-visionneuse]'));
    opener = link;
    panel.hidden = false;
    if (corps) corps.classList.add('avec-visionneuse');
    show(items.indexOf(link));
    panel.focus({ preventScroll: true });
  }

  function close() {
    if (panel.hidden) return;
    drop();
    if (document.fullscreenElement === panel) document.exitFullscreen();
    panel.hidden = true;
    if (corps) corps.classList.remove('avec-visionneuse');
    items.forEach(function (it) { var p = it.closest('.pj'); if (p) p.classList.remove('pj-vue'); });
    clearView();
    items = [];
    index = -1;
    if (opener && document.contains(opener)) opener.focus({ preventScroll: true });
    opener = null;
  }

  document.addEventListener('click', function (e) {
    var link = e.target.closest && e.target.closest('[data-visionneuse]');
    // A middle click or ⌘-click still opens a tab, as any link does.
    if (link && !e.metaKey && !e.ctrlKey && !e.shiftKey && e.button === 0) {
      e.preventDefault();
      open(link);
      return;
    }
    var b = e.target.closest && e.target.closest('[data-vis]');
    if (!b || !panel.contains(b)) return;
    switch (b.dataset.vis) {
      case 'precedent': show(index - 1); break;
      case 'suivant': show(index + 1); break;
      case 'fermer': close(); break;
      case 'plein-ecran':
        if (document.fullscreenElement === panel) document.exitFullscreen();
        else if (panel.requestFullscreen) panel.requestFullscreen();
        break;
      case 'imprimer':
        var frame = bodyBox.querySelector('iframe.pret');
        try { if (frame) { frame.contentWindow.focus(); frame.contentWindow.print(); } }
        catch (err) { window.open(items[index].href, '_blank', 'noopener'); }
        break;
    }
  });

  document.addEventListener('keydown', function (e) {
    if (panel.hidden || e.metaKey || e.ctrlKey || e.altKey) return;
    var t = e.target;
    if ((t.closest && t.closest('input, textarea, select, [contenteditable="true"]')) || document.querySelector('dialog[open]')) return;
    if (e.key === 'Escape') { e.preventDefault(); close(); }
    else if (e.key === 'ArrowLeft' && index > 0) { e.preventDefault(); show(index - 1); }
    else if (e.key === 'ArrowRight' && index < items.length - 1) { e.preventDefault(); show(index + 1); }
  });

  // Another message replaces the one being read: its attachments are not ours any more.
  document.addEventListener('htmx:afterSwap', function (e) {
    if (!panel.hidden && e.detail.target && e.detail.target.id === 'lecture') close();
  });
  document.addEventListener('fullscreenchange', function () {
    panel.classList.toggle('plein-ecran', document.fullscreenElement === panel);
  });
})();
