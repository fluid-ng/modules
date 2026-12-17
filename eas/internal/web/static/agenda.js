// Agenda: places the events in the grid, opens the records, and allows creating or moving
// with the mouse. The CSP forbids writing the positions in the template: they go through the CSSOM.
(function () {
  'use strict';
  var HOUR = 48; // height of one hour, to keep equal to the stylesheet's
  var STEP = 15;   // minutes
  var body = document.getElementById('ag-corps');
  var dialog = document.getElementById('evenement');
  var content = document.getElementById('evenement-contenu');
  var prefix = document.body.dataset.prefixe || '';

  // On a phone, a seven-column week is hard to read: we start with the list.
  if (!location.search && window.matchMedia('(max-width: 760px)').matches) {
    location.replace(location.pathname + '?vue=liste');
    return;
  }

  function set(ev) {
    var col = +ev.dataset.col || 0;
    var cols = +ev.dataset.cols || 1;
    ev.style.top = (+ev.dataset.minute / 60 * HOUR) + 'px';
    ev.style.height = Math.max(+ev.dataset.duree / 60 * HOUR - 2, 18) + 'px';
    ev.style.left = (col / cols * 100) + '%';
    ev.style.width = 'calc(' + (100 / cols) + '% - 4px)';
  }
  function twoDigits(n) { return (n < 10 ? '0' : '') + n; }

  if (body) {
    body.querySelectorAll('.ev').forEach(set);
    body.scrollTop = 7.5 * HOUR;
    var row = document.createElement('div');
    row.className = 'ag-maintenant';
    var todayColumn = body.querySelector('.ag-jour.auj');
    var place = function () {
      var d = new Date();
      row.style.top = ((d.getHours() * 60 + d.getMinutes()) / 60 * HOUR) + 'px';
    };
    if (todayColumn) { todayColumn.appendChild(row); place(); setInterval(place, 60000); }
    // What came in from elsewhere has no place yet, and the rest has lost its own.
    document.addEventListener('front:suivi', function () {
      body.querySelectorAll('.ev').forEach(set);
      var today = body.querySelector('.ag-jour.auj');
      if (today) { today.appendChild(row); place(); }
    });
  }

  // A loaded record or form is displayed in the dialog.
  document.addEventListener('htmx:afterSwap', function (e) {
    if (e.detail.target !== content) return;
    if (!dialog.open) dialog.showModal();
    var t = content.querySelector('[autofocus]');
    if (t) t.focus();
    dayWhole();
    repeat();
  });
  function dayWhole() {
    var c = content.querySelector('[data-jour-entier]');
    if (!c) return;
    content.querySelectorAll('[data-heure]').forEach(function (h) { h.hidden = c.checked; });
  }
  // The repetition shows only what concerns it. Hidden, a field is no longer to be filled in: left
  // invalid, it would block Enregistrer without anything saying so.
  function repeat(choiceChanged) {
    var f = content.querySelector('.ev-form');
    var choice = f && f.querySelector('#e-frequence');
    if (!choice) return;
    var end = f.querySelector('#e-fintype').value;
    f.dataset.frequence = choice.value;
    f.dataset.fin = end;
    f.querySelector('#e-intervalle').disabled = !choice.value;
    f.querySelector('#e-findate').disabled = !choice.value || end !== 'date';
    f.querySelector('#e-nombre').disabled = !choice.value || end !== 'nombre';
    var days = f.querySelector('.rep-jours');
    days.disabled = choice.value !== 'JOU';
    // Choosing the days starts from the event's. Not on return from an error: we would keep
    // the box that was just unchecked.
    var start = new Date(f.querySelector('#e-datedebut').value + 'T12:00');
    if (choiceChanged && choice.value === 'JOU' && !days.querySelector(':checked') && !isNaN(start)) {
      var c = days.querySelector('[value="' + ['SU', 'MO', 'TU', 'WE', 'TH', 'FR', 'SA'][start.getDay()] + '"]');
      if (c) c.checked = true;
    }
  }
  document.addEventListener('change', function (e) {
    if (!e.target.matches) return;
    if (e.target.matches('[data-jour-entier]')) dayWhole();
    if (e.target.matches('#e-frequence, #e-fintype')) repeat(e.target.id === 'e-frequence');
  });

  // Participants: one address per line, the current line is completed from the contacts.
  var timerSug = null;
  function listSug() { return document.getElementById('ev-sugs'); }
  function closeItSug() { clearTimeout(timerSug); var l = listSug(); if (l) { l.hidden = true; l.textContent = ''; } }
  function rowCurrent(t) {
    var cursor = t.selectionStart;
    var start = cursor ? t.value.lastIndexOf('\n', cursor - 1) + 1 : 0;
    var end = t.value.indexOf('\n', cursor);
    if (end < 0) end = t.value.length;
    return { debut: start, fin: end, texte: t.value.slice(start, end).trim() };
  }
  function address(displayName, email) {
    if (!displayName) return email;
    if (/[,;:<>()\[\]@\\".]/.test(displayName)) displayName = '"' + displayName.replace(/\\/g, '\\\\').replace(/"/g, '\\"') + '"';
    return displayName + ' <' + email + '>';
  }
  function autocompleteParticipant(t) {
    closeItSug();
    var q = rowCurrent(t).texte;
    if (q.length < 2 || q.indexOf('@') > 0 && q.indexOf('>') > 0) return;
    timerSug = setTimeout(function () {
      fetch(prefix + '/suggestions?q=' + encodeURIComponent(q), { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.text() : ''; })
        .then(function (html) {
          var l = listSug();
          if (!l || document.activeElement !== t || rowCurrent(t).texte !== q) return;
          l.innerHTML = html;
          var o = l.querySelector('.sug');
          if (o) { o.setAttribute('aria-selected', 'true'); l.hidden = false; } else closeItSug();
        })
        .catch(closeItSug);
    }, 120);
  }
  function chooseParticipant(t, sug) {
    var l = rowCurrent(t);
    var text = address(sug.dataset.nom, sug.dataset.email) + '\n';
    t.value = t.value.slice(0, l.debut) + text + t.value.slice(l.fin).replace(/^\n/, '');
    t.selectionStart = t.selectionEnd = l.debut + text.length;
    closeItSug();
    t.focus();
  }
  document.addEventListener('input', function (e) {
    if (e.target.id === 'e-participants') autocompleteParticipant(e.target);
  });
  document.addEventListener('focusout', function (e) {
    if (e.target.id === 'e-participants') closeItSug();
  });
  document.addEventListener('keydown', function (e) {
    var l = listSug();
    if (e.target.id !== 'e-participants' || !l || l.hidden) return;
    var o = Array.prototype.slice.call(l.querySelectorAll('.sug'));
    var i = o.findIndex(function (x) { return x.getAttribute('aria-selected') === 'true'; });
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      var j = Math.max(0, Math.min(o.length - 1, i + (e.key === 'ArrowDown' ? 1 : -1)));
      o.forEach(function (x, k) { x.setAttribute('aria-selected', k === j ? 'true' : 'false'); });
      o[j].scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault();
      if (o[i]) chooseParticipant(e.target, o[i]);
    } else if (e.key === 'Escape') {
      e.preventDefault(); // la liste se ferme, le formulaire reste
      closeItSug();
    }
  });
  // L'appui ne doit pas sortir du champ : la fermeture au focusout viderait la liste sous le clic.
  document.addEventListener('mousedown', function (e) {
    if (e.target.closest && e.target.closest('#ev-sugs')) e.preventDefault();
  });
  document.addEventListener('click', function (e) {
    var s = e.target.closest && e.target.closest('#ev-sugs .sug');
    if (s) chooseParticipant(document.getElementById('e-participants'), s);
  });

  function openItCreation(query) {
    if (window.htmx) window.htmx.ajax('GET', prefix + '/agenda/nouveau?' + query, { target: '#evenement-contenu', source: document.body });
  }

  // A calendar checked or unchecked changes what is seen: the server kept the choice, we reload.
  document.addEventListener('htmx:afterRequest', function (e) {
    if (e.detail.successful && e.target.matches && e.target.matches('.ag-coche input')) location.reload();
  });

  // Deleting goes through the confirmation common to folders.
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-action="ev-supprimer"]');
    if (!b) return;
    dialog.close();
    window.frontConfirmer('« ' + b.dataset.nom + ' » ' + (b.dataset.o ? 'sera retiré à cette date.' : b.dataset.prevenir ? 'sera supprimé, et ses participants prévenus.' : 'sera supprimé.'), 'Supprimer', b.dataset.url, b.dataset.o);
  });

  // Month and « jour » band: dragging from one cell to another chooses several whole days.
  var span = null;
  function bounds(p) { return p.debut < p.fin ? [p.debut, p.fin] : [p.fin, p.debut]; }
  function markSpan(p) {
    var b = bounds(p);
    p.cases.forEach(function (c) { c.classList.toggle('ag-choisie', c.dataset.date >= b[0] && c.dataset.date <= b[1]); });
  }
  function finishSpan() {
    var p = span;
    span = null;
    if (p) p.cases.forEach(function (c) { c.classList.remove('ag-choisie'); });
    return p;
  }
  document.addEventListener('pointerdown', function (e) {
    var c = e.button === 0 && e.target.closest && e.target.closest('.ag-entier, .ag-case');
    if (!c || e.target !== c) return;
    var grid = c.closest('.ag-entiers, .ag-mois');
    span = { debut: c.dataset.date, fin: c.dataset.date, cases: Array.prototype.slice.call(grid.querySelectorAll('.ag-entier, .ag-case')) };
  });
  document.addEventListener('pointermove', function (e) {
    if (!span) return;
    var under = document.elementFromPoint(e.clientX, e.clientY);
    var c = under && under.closest('.ag-entier, .ag-case');
    if (!c || span.cases.indexOf(c) < 0 || c.dataset.date === span.fin) return;
    span.fin = c.dataset.date;
    markSpan(span);
  });
  document.addEventListener('pointerup', function () {
    var p = finishSpan();
    // Back at its starting cell, it is a simple click: it keeps its meaning.
    if (p && p.fin !== p.debut) openItCreation('d=' + bounds(p)[0] + '&f=' + bounds(p)[1] + '&jour=1');
  });
  document.addEventListener('pointercancel', finishSpan);

  // Month: clicking an empty cell creates an event on that day.
  document.addEventListener('click', function (e) {
    var c = e.target.closest && e.target.closest('.ag-case');
    if (c && e.target === c) openItCreation('d=' + c.dataset.date);
    var j = e.target.closest && e.target.closest('.ag-entier');
    if (j && e.target === j) openItCreation('d=' + j.dataset.date + '&jour=1');
  });

  document.addEventListener('keydown', function (e) {
    if (e.target.closest('input, textarea, select, [contenteditable="true"]') || e.metaKey || e.ctrlKey || e.altKey || dialog.open) return;
    var l = e.key === 'ArrowLeft' ? 'ag-avant' : e.key === 'ArrowRight' ? 'ag-apres' : '';
    if (l) location.href = document.getElementById(l).href;
  });

  if (!body) return;

  // Grid: dragging on empty space chooses a slot, dragging an event moves it, its handle
  // lengthens it. A simple click keeps its meaning: record, or creation of one hour.
  function minuteOf(day, y) {
    var r = day.getBoundingClientRect();
    var m = Math.round((y - r.top) / HOUR * 60 / STEP) * STEP;
    return Math.max(0, Math.min(24 * 60, m));
  }
  function dayUnder(x) {
    var l = body.querySelectorAll('.ag-jour');
    for (var i = 0; i < l.length; i++) {
      var r = l[i].getBoundingClientRect();
      if (x >= r.left && x < r.right) return l[i];
    }
    return null;
  }
  function clockTime(m) { return twoDigits(Math.floor(m / 60)) + ':' + twoDigits(m % 60); }

  var gesture = null;
  body.addEventListener('pointerdown', function (e) {
    if (e.button !== 0) return;
    var ev = e.target.closest('.ev');
    var day = e.target.closest('.ag-jour');
    if (!day) return;
    if (ev) {
      if (!ev.classList.contains('ev-mobile')) return;
      gesture = { genre: e.target.closest('.ev-poignee') ? 'etirer' : 'deplacer', ev: ev, jour: day, x: e.clientX, y: e.clientY, bouge: false,
        minute: +ev.dataset.minute, duree: +ev.dataset.duree, prise: minuteOf(day, e.clientY) - +ev.dataset.minute };
    } else {
      var d = minuteOf(day, e.clientY);
      gesture = { genre: 'creer', jour: day, debut: d, fin: d + 60, x: e.clientX, y: e.clientY, bouge: false };
    }
    gesture.pointeur = e.pointerId;
  });
  body.addEventListener('pointermove', function (e) {
    if (!gesture) return;
    if (!gesture.bouge && Math.abs(e.clientY - gesture.y) + Math.abs(e.clientX - gesture.x) < 6) return;
    // The pointer is captured only here: captured from the press, it would take the click away from
    // the
    // event's button, whose record would no longer open.
    if (!gesture.bouge) body.setPointerCapture(gesture.pointeur);
    gesture.bouge = true;
    if (gesture.genre === 'creer') {
      var f = minuteOf(gesture.jour, e.clientY);
      gesture.fin = Math.max(f, gesture.debut + STEP);
      if (!gesture.ombre) {
        gesture.ombre = document.createElement('div');
        gesture.ombre.className = 'ev-ombre';
        gesture.jour.appendChild(gesture.ombre);
      }
      gesture.ombre.style.top = (gesture.debut / 60 * HOUR) + 'px';
      gesture.ombre.style.height = ((gesture.fin - gesture.debut) / 60 * HOUR) + 'px';
      gesture.ombre.textContent = clockTime(gesture.debut) + ' – ' + clockTime(gesture.fin);
      return;
    }
    if (gesture.genre === 'etirer') {
      gesture.duree = Math.max(minuteOf(gesture.jour, e.clientY) - gesture.minute, STEP);
    } else {
      var j = dayUnder(e.clientX) || gesture.jour;
      if (j !== gesture.jour) { j.appendChild(gesture.ev); gesture.jour = j; }
      gesture.minute = Math.max(0, Math.min(24 * 60 - gesture.duree, minuteOf(gesture.jour, e.clientY) - gesture.prise));
    }
    gesture.ev.dataset.minute = gesture.minute;
    gesture.ev.dataset.duree = gesture.duree;
    gesture.ev.dataset.col = 0;
    gesture.ev.dataset.cols = 1;
    set(gesture.ev);
  });
  body.addEventListener('click', function (e) {
    // The click that follows a drag must not open the record.
    if (body.dataset.glisse) { e.preventDefault(); e.stopImmediatePropagation(); delete body.dataset.glisse; }
  }, true);
  body.addEventListener('pointerup', function () {
    var g = gesture;
    gesture = null;
    if (!g) return;
    if (g.ombre) g.ombre.remove();
    if (g.genre === 'creer') {
      var d = g.jour.dataset.date;
      openItCreation('debut=' + d + 'T' + clockTime(g.debut) + '&fin=' + d + 'T' + clockTime(Math.min(g.fin, 24 * 60 - 1)));
      return;
    }
    if (!g.bouge) return;
    body.dataset.glisse = '1';
    setTimeout(function () { delete body.dataset.glisse; }, 0);
    var midnight = +g.jour.dataset.minuit;
    var start = midnight + g.minute * 60000;
    var bodyReq = new URLSearchParams({ debut: start, fin: start + g.duree * 60000, o: g.ev.dataset.o || '' });
    fetch(prefix + '/agenda/e/' + encodeURIComponent(g.ev.dataset.id) + '/horaire', { method: 'POST', body: bodyReq, headers: { 'HX-Request': 'true', 'X-CSRF-Token': document.body.dataset.csrf } }).then(function (r) {
      if (r.ok) { location.reload(); return null; }
      return r.text().then(function (t) { window.frontAnnoncer(r.status === 422 || r.status === 403 ? t : 'Le serveur n’a pas pu répondre. Réessayez dans un instant.'); location.reload(); });
    }).catch(function () { window.frontAnnoncer('Connexion impossible. Vérifiez le réseau, puis réessayez.'); });
  });
  body.addEventListener('pointercancel', function () { if (gesture && gesture.ombre) gesture.ombre.remove(); gesture = null; });

})();
