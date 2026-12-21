// SPDX-License-Identifier: AGPL-3.0-or-later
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

  // Opened from a mail (« Créer un rendez-vous »): fil and conv name it, and the form comes filled
  // from it once the dialog listens (see openItCreation).
  var others = new URLSearchParams(location.search);
  var fromMail = others.get('conv') ? new URLSearchParams({ fil: others.get('fil') || '', conv: others.get('conv') }) : null;
  // A date of the mail, clicked in it (cliquables.go): the form starts then, at its hour if it
  // has one, and the agenda shows that day.
  if (fromMail && others.get('debut')) fromMail.set('debut', others.get('debut'));
  else if (fromMail && others.get('d')) fromMail.set('d', others.get('d'));
  others.delete('fil');
  others.delete('conv');
  others.delete('debut');
  // A proposal received, accepted from its mail: the event's form opens with the time proposed.
  var proposal = others.get('proposition');
  others.delete('proposition');

  // On a phone, a week or a month in columns is hard to read: we start with the list, unless the
  // account opens on a day or a list.
  var section = document.querySelector('.agenda[data-vue]');
  var columns = section && ['semaine', 'travail', 'mois'].indexOf(section.dataset.vue) >= 0;
  if (!others.toString() && columns && window.matchMedia('(max-width: 760px)').matches) {
    location.replace(location.pathname + '?vue=liste' + (fromMail ? '&' + fromMail : ''));
    return;
  }

  function set(ev) {
    var col = +ev.dataset.col || 0;
    var cols = +ev.dataset.cols || 1;
    ev.style.top = (+ev.dataset.minute / 60 * HOUR) + 'px';
    var height = Math.max(+ev.dataset.duree / 60 * HOUR - 2, 18);
    ev.style.height = height + 'px';
    // Too short for a second line: what it shows there (the guests' mark) gives way to the title.
    ev.classList.toggle('ev-court', height < 34);
    ev.style.left = (col / cols * 100) + '%';
    ev.style.width = 'calc(' + (100 / cols) + '% - 4px)';
  }
  function twoDigits(n) { return (n < 10 ? '0' : '') + n; }

  // Outside the working hours, the day is greyed, as in Classic (data-travail: « start-end » in
  // minutes, « 0-0 » for a day off).
  function greyOutside(day) {
    var w = (day.dataset.travail || '').split('-');
    if (w.length !== 2) return;
    [[0, +w[0]], [+w[1], 24 * 60]].forEach(function (span) {
      if (span[1] <= span[0]) return;
      var g = document.createElement('div');
      g.className = 'ag-hors';
      g.style.top = (span[0] / 60 * HOUR) + 'px';
      g.style.height = ((span[1] - span[0]) / 60 * HOUR) + 'px';
      day.appendChild(g);
    });
  }

  if (body) {
    body.querySelectorAll('.ev').forEach(set);
    body.querySelectorAll('.ag-jour').forEach(greyOutside);
    // Half an hour before the working hours start.
    body.scrollTop = Math.max(0, (+body.dataset.debut || 480) - 30) / 60 * HOUR;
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
      body.querySelectorAll('.ag-jour').forEach(function (j) { if (!j.querySelector('.ag-hors')) greyOutside(j); });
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
  // Moving the start moves the end by as much: the duration is kept, and the end never stays
  // before the start. Wall-clock arithmetic (UTC fields), so that a change of summer time does
  // not shift the hour. Changing only the end moves nothing.
  function wallClock(date, time) {
    var d = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date || '');
    if (!d) return NaN;
    var t = /^(\d{2}):(\d{2})/.exec(time || '') || [null, '00', '00'];
    // Not Date.UTC: it reads years 0 to 99 as 1900 to 1999, and Safari goes through 0002 while
    // the year is being typed.
    var w = new Date(0);
    w.setUTCFullYear(+d[1], +d[2] - 1, +d[3]);
    w.setUTCHours(+t[1], +t[2], 0, 0);
    return w.getTime();
  }
  function setWallClock(dateInput, timeInput, ms) {
    var d = new Date(ms);
    var y = String(d.getUTCFullYear());
    dateInput.value = '0000'.slice(y.length) + y + '-' + twoDigits(d.getUTCMonth() + 1) + '-' + twoDigits(d.getUTCDate());
    if (timeInput) timeInput.value = twoDigits(d.getUTCHours()) + ':' + twoDigits(d.getUTCMinutes());
  }
  function followStart(f) {
    var ds = f.querySelector('#e-datedebut'), hs = f.querySelector('#e-heuredebut');
    var de = f.querySelector('#e-datefin'), he = f.querySelector('#e-heurefin');
    if (!ds || !de) return;
    var whole = f.querySelector('[data-jour-entier]');
    var timed = !(whole && whole.checked) && hs && he;
    var start = wallClock(ds.value, timed ? hs.value : '');
    if (isNaN(start)) return; // a date being typed in is empty until complete
    // The start before this change: the last one seen, or the one the form was drawn with. Kept
    // as date and time, read again in the current mode: « Toute la journée » may have changed since.
    var seen = f.dataset.debutPrec !== undefined;
    var before = wallClock(seen ? f.dataset.debutPrec : ds.defaultValue,
      timed ? (seen ? f.dataset.heurePrec : hs.defaultValue) : '');
    f.dataset.debutPrec = ds.value;
    f.dataset.heurePrec = hs ? hs.value : '';
    var end = wallClock(de.value, timed ? he.value : '');
    if (isNaN(end)) return;
    if (!isNaN(before)) end += start - before;
    if (end < start) end = timed ? start + 60 * 60000 : start;
    setWallClock(de, timed ? he : null, end);
  }
  document.addEventListener('change', function (e) {
    if (!e.target.matches) return;
    if (e.target.matches('[data-jour-entier]')) dayWhole();
    if (e.target.matches('#e-frequence, #e-fintype')) repeat(e.target.id === 'e-frequence');
    if (e.target.matches('#e-datedebut, #e-heuredebut')) followStart(e.target.form);
  });

  // The planner: a half-hour of « Tous », or a free slot it suggests, puts the event there, its
  // length kept; the planner is drawn again over the new slot. A whole day keeps its days only.
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-placer-debut]');
    if (!b) return;
    var f = b.closest('form');
    var ds = f.querySelector('#e-datedebut'), hs = f.querySelector('#e-heuredebut');
    var de = f.querySelector('#e-datefin'), he = f.querySelector('#e-heurefin');
    var start = b.dataset.placerDebut.split('T'), end = b.dataset.placerFin.split('T');
    var whole = f.querySelector('[data-jour-entier]');
    ds.value = start[0];
    de.value = end[0];
    if (!(whole && whole.checked)) {
      hs.value = start[1];
      he.value = end[1];
    }
    f.dataset.debutPrec = ds.value;
    f.dataset.heurePrec = hs ? hs.value : '';
    var again = f.querySelector('.ev-dispos-btn');
    if (again) htmx.trigger(again, 'click');
  });

  // Participants, required and optional: one address per line, the current line is completed from
  // the contacts, in the list the field names (aria-controls).
  var timerSug = null;
  function isParticipants(t) { return t && t.matches && t.matches('textarea[data-participants]'); }
  function listSug(t) { return t ? document.getElementById(t.getAttribute('aria-controls')) : null; }
  function closeItSug() {
    clearTimeout(timerSug);
    document.querySelectorAll('.ev-participants .sugs').forEach(function (l) { l.hidden = true; l.textContent = ''; });
  }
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
          var l = listSug(t);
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
    if (isParticipants(e.target)) autocompleteParticipant(e.target);
  });
  document.addEventListener('focusout', function (e) {
    if (isParticipants(e.target)) closeItSug();
  });
  document.addEventListener('keydown', function (e) {
    if (!isParticipants(e.target)) return;
    var l = listSug(e.target);
    if (!l || l.hidden) return;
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
    if (e.target.closest && e.target.closest('.ev-participants .sugs')) e.preventDefault();
  });
  document.addEventListener('click', function (e) {
    var s = e.target.closest && e.target.closest('.ev-participants .sug');
    if (s) chooseParticipant(s.closest('.ev-participants').querySelector('textarea'), s);
  });

  // Writing about an event: the composer opens over the agenda, and the record closes.
  document.addEventListener('click', function (e) {
    if (e.target.closest && e.target.closest('#evenement [data-ecrire]') && dialog.open) dialog.close();
  });

  // Importing a .ics file into a calendar (its actions): the form takes its address, then choosing
  // the file sends it.
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-action="agenda-importer"]');
    if (!b) return;
    var form = document.getElementById('import-ics');
    var palette = document.getElementById('palette');
    if (palette && palette.open) palette.close();
    form.action = prefix + '/agenda/a/' + encodeURIComponent(b.dataset.id) + '/import';
    form.querySelector('input[type="file"]').click();
  });
  document.addEventListener('change', function (e) {
    if (e.target.matches && e.target.matches('#import-ics input[type="file"]') && e.target.files.length) e.target.form.submit();
  });

  // An event made from a mail: its sender and recipients join the participants, but for those
  // already there.
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-inviter]');
    if (!b) return;
    var field = document.getElementById('e-participants');
    var lines = field.value.split('\n').map(function (l) { return l.trim(); }).filter(Boolean);
    var seen = lines.map(addressOf);
    b.dataset.inviter.split('\n').forEach(function (l) {
      if (seen.indexOf(addressOf(l)) >= 0) return;
      lines.push(l);
      seen.push(addressOf(l));
    });
    field.value = lines.join('\n');
    b.closest('.ev-offerts').remove();
    field.focus();
  });
  // Rooms and equipment: « Ajouter » puts a chip in its group, with what goes back with the form;
  // the cross takes it away. Enter in a search field searches, rather than saving the event.
  document.addEventListener('click', function (e) {
    var add = e.target.closest && e.target.closest('[data-ajouter-ressource]');
    if (add) {
      var group = add.closest('form').querySelector('[data-ressources="' + add.dataset.ajouterRessource + '"]');
      var list = group.querySelector('.ev-choisies');
      var address = addressOf(add.dataset.valeur);
      var there = Array.prototype.some.call(list.querySelectorAll('input'), function (i) { return addressOf(i.value) === address; });
      if (!there) {
        var chip = group.querySelector('template[data-puce-ressource]').content.firstElementChild.cloneNode(true);
        chip.querySelector('span').textContent = add.dataset.nom;
        chip.querySelector('input').value = add.dataset.valeur;
        chip.querySelector('button').setAttribute('aria-label', Tf('Remove %s', add.dataset.nom));
        list.appendChild(chip);
      }
      add.disabled = true;
      add.textContent = add.dataset.fait;
      return;
    }
    var remove = e.target.closest && e.target.closest('[data-retirer-ressource]');
    if (!remove) return;
    var chip = remove.closest('li'), form = remove.closest('form');
    var gone = addressOf(chip.querySelector('input').value);
    chip.remove();
    // Its line in the search, if open, offers it again.
    Array.prototype.forEach.call(form.querySelectorAll('[data-ajouter-ressource]'), function (b) {
      if (addressOf(b.dataset.valeur) === gone) { b.disabled = false; b.textContent = T('Add'); }
    });
  });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter' || !e.target.closest || !e.target.closest('.ev-recherche')) return;
    e.preventDefault();
    e.target.closest('.ev-recherche').querySelector('[data-chercher-ressources]').click();
  });
  function addressOf(line) {
    var m = /<([^<>]*)>\s*$/.exec(line);
    return (m ? m[1] : line).trim().toLowerCase();
  }

  function openItCreation(query) {
    if (window.htmx) window.htmx.ajax('GET', prefix + '/agenda/nouveau?' + query, { target: '#evenement-contenu', source: document.body });
  }

  // From a mail, in every view, the grid's or not. The address then forgets the mail: saving
  // reloads the page, which must not open it again.
  if (fromMail) {
    openItCreation(fromMail.toString());
    history.replaceState(history.state, '', location.pathname + (others.toString() ? '?' + others : '') + location.hash);
  }
  if (proposal) {
    if (window.htmx) window.htmx.ajax('GET', prefix + '/agenda/proposition/' + encodeURIComponent(proposal), { target: '#evenement-contenu', source: document.body });
    history.replaceState(history.state, '', location.pathname + (others.toString() ? '?' + others : '') + location.hash);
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
    var unsent = b.dataset.sansPrevenir ? ' ' + T('Its attendees will not be told: invitations are not sent from here yet.') : '';
    window.frontConfirmer((b.dataset.o ? Tf('"%s" will be removed on this date.', b.dataset.nom) : b.dataset.prevenir ? Tf('"%s" will be deleted, and its attendees told.', b.dataset.nom) : Tf('"%s" will be deleted.', b.dataset.nom)) + unsent, T('Delete'), b.dataset.url, b.dataset.o);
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
      return r.text().then(function (t) { window.frontAnnoncer(r.status === 422 || r.status === 403 ? t : T('The server could not answer. Try again in a moment.')); location.reload(); });
    }).catch(function () { window.frontAnnoncer(T('Cannot connect. Check the network, then try again.')); });
  });
  body.addEventListener('pointercancel', function () { if (gesture && gesture.ombre) gesture.ombre.remove(); gesture = null; });
})();
