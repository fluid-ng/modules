// SPDX-License-Identifier: AGPL-3.0-or-later
// Plugin points (the plugin API 1.0, § 5). The list of the points of a message is read when its « More » menu opens, once. A click on one calls it
// through the webmail's server, which answers in a stream of events (server-sent events, read here with fetch: a call is a POST): the start of the
// panel, each block drawn, a text that goes on, the end, or a problem in the front's words. The HTML is the server's, drawn from the blocks it judged;
// nothing here draws a block. One call at a time: a new click, the panel closed, or another message shown ends the one that runs, and an event of an
// ended call that was still on its way is let go. Without JavaScript, the menu has no plugin entry: nothing here is needed to read mail.
(function () {
  'use strict';
  var panel = document.getElementById('plugin-panneau');
  if (!panel || !window.htmx) return;
  var body = document.getElementById('plugin-corps');
  var corps = panel.closest('.corps');
  var opener = null;
  var generation = 0;   // one per call: what a call that was ended says after it is not heard
  var running = null;   // the AbortController of the call that runs

  function open(from) {
    if (from) opener = from;
    var viewer = document.getElementById('visionneuse');
    if (viewer && !viewer.hidden) viewer.querySelector('[data-vis="fermer"]').click(); // one panel at a time
    panel.hidden = false;
    if (corps) corps.classList.add('avec-visionneuse');
  }

  function stop() {
    generation++;
    if (running) { running.abort(); running = null; }
  }

  function close(giveBack) {
    stop();
    if (panel.hidden) return;
    panel.hidden = true;
    body.textContent = '';
    if (corps) corps.classList.remove('avec-visionneuse');
    if (giveBack && opener && document.contains(opener)) opener.focus();
    opener = null;
  }

  // The place the blocks of the call that runs go: found in the panel only, by a data attribute the page wrote.
  function place() { return body.querySelector('[data-plugin-blocs]'); }

  function notice(text) {
    var p = document.createElement('p');
    p.className = 'discret plugin-notice';
    p.setAttribute('role', 'status');
    p.textContent = text;
    (place() || body).appendChild(p);
  }

  // What an event says. The id of a text is never an id of the page: the text is looked for by a data attribute, in the panel.
  function heard(name, data) {
    var at = place();
    switch (name) {
      case 'debut':
        body.innerHTML = data.html;
        window.htmx.process(body);
        panel.focus();
        break;
      case 'bloc':
        if (!at) return;
        at.insertAdjacentHTML('beforeend', data.html);
        window.htmx.process(at.lastElementChild || at);
        break;
      case 'texte':
        var el = at && at.querySelector('[data-bloc-id="' + CSS.escape(data.id) + '"]');
        if (el) el.innerHTML = data.html;
        break;
      case 'probleme':
        (at || body).insertAdjacentHTML('beforeend', data.html);
        break;
      case 'fin':
        break;
    }
  }

  // readEvents reads a stream of server-sent events: lines end by CR, LF or CRLF (WHATWG HTML § 9.2.6), a text or a line cut between two chunks is
  // put back together, and a comment is nothing.
  function readEvents(res, each) {
    var reader = res.body.getReader();
    var decoder = new TextDecoder('utf-8');
    var buffer = '', name = '', data = [];
    function line(l) {
      if (l === '') {
        if (name || data.length) each(name || 'message', data.join('\n'));
        name = ''; data = [];
        return;
      }
      if (l.charAt(0) === ':') return;
      var i = l.indexOf(':');
      var field = i < 0 ? l : l.slice(0, i);
      var value = i < 0 ? '' : l.slice(i + 1);
      if (value.charAt(0) === ' ') value = value.slice(1);
      if (field === 'event') name = value; else if (field === 'data') data.push(value);
    }
    function drain(last) {
      var m, re = /\r\n|\r|\n/;
      while ((m = re.exec(buffer))) {
        if (m[0] === '\r' && m.index === buffer.length - 1 && !last) break; // a CR that ends the chunk may be the first half of a CRLF
        line(buffer.slice(0, m.index));
        buffer = buffer.slice(m.index + m[0].length);
      }
      if (last && buffer) { line(buffer); buffer = ''; }
    }
    function pump() {
      return reader.read().then(function (r) {
        if (r.done) { buffer += decoder.decode(); drain(true); return; }
        buffer += decoder.decode(r.value, { stream: true });
        drain(false);
        return pump();
      });
    }
    return pump();
  }

  // call asks a point: what the user clicked (the plugin, the point, the message it was about, its title) and what they did in the blocks (the
  // action, and the fields of a form).
  function call(ctx, action, fields, from) {
    stop();
    var mine = ++generation;
    var controller = new AbortController();
    running = controller;
    open(from);
    var form = new URLSearchParams();
    form.set('titre', ctx.titre || '');
    if (ctx.type) { form.set('type', ctx.type); form.set('id', ctx.id || ''); }
    if (action) form.set('action', action);
    (fields || []).forEach(function (f) { form.append(f[0], f[1]); });
    var headers = {
      'Accept': 'text/event-stream',
      'Content-Type': 'application/x-www-form-urlencoded',
      'X-CSRF-Token': document.body.dataset.csrf || '',
      'X-Front': '1',
      'X-Front-Compte': document.body.dataset.compte || ''
    };
    var base = document.body.dataset.prefixe || '';
    fetch(base + '/plugins/' + encodeURIComponent(ctx.plugin) + '/' + encodeURIComponent(ctx.hook),
      { method: 'POST', headers: headers, body: form, credentials: 'same-origin', signal: controller.signal })
      .then(function (res) {
        if (mine !== generation) return;
        // The end of a session is a redirection fetch follows: it leads to the sign-in page, never into the panel.
        if (res.redirected) { location.assign(res.url); return; }
        // The same end, for a request of the interface: the server answers 401 and says where sign-in is (HX-Redirect, a path under the prefix).
        if (res.status === 401) {
          var to = res.headers.get('HX-Redirect') || '';
          if (to.charAt(0) === '/' && to.charAt(1) !== '/') { location.assign(to); return; }
        }
        var type = res.headers.get('Content-Type') || '';
        if (!res.ok || type.indexOf('text/event-stream') !== 0) {
          return res.text().then(function (t) {
            if (mine !== generation) return;
            body.textContent = '';
            notice((res.status === 429 || res.status === 400 || res.status === 403) && t.length < 300 ? t.trim() : panel.dataset.erreur);
          });
        }
        return readEvents(res, function (name, data) {
          if (mine !== generation) return;
          var d;
          try { d = JSON.parse(data); } catch (e) { return; }
          heard(name, d);
        });
      })
      .catch(function (e) {
        if (e && e.name === 'AbortError') return;
        if (mine === generation) notice(panel.dataset.erreur);
      })
      .then(function () { if (running === controller) running = null; });
  }

  panel.readEvents = readEvents; // for the browser test, which cuts a stream where it likes

  function contextOf(el) {
    var d = el.dataset;
    return { plugin: d.plugin, hook: d.hook, type: d.type, id: d.id, titre: d.titre };
  }

  document.addEventListener('click', function (e) {
    var t = e.target.closest && e.target.closest('[data-plugin-call], [data-plugin-action]');
    if (t && t.hasAttribute('data-plugin-call')) {
      e.preventDefault();
      call(contextOf(t), '', [], t);
    } else if (t && !t.closest('form') && panel.contains(t)) {
      var at = t.closest('[data-plugin-blocs]');
      if (at) { e.preventDefault(); call(contextOf(at), t.dataset.pluginAction, [], opener); }
    }
    // The menu of a message lists the points when it opens.
    var b = e.target.closest && e.target.closest('[data-action="plus-msg"]');
    if (b && b.nextElementSibling) {
      var slot = b.nextElementSibling.querySelector('[data-plugin-menu]');
      if (slot) window.htmx.trigger(slot, 'plugins-menu');
    }
  });

  document.addEventListener('submit', function (e) {
    var f = e.target.closest && e.target.closest('form[data-plugin-form]');
    if (!f || !panel.contains(f)) return;
    var at = f.closest('[data-plugin-blocs]');
    if (!at) return;
    e.preventDefault();
    var fields = [];
    new FormData(f).forEach(function (v, k) { if (k.indexOf('f_') === 0 && typeof v === 'string') fields.push([k, v]); });
    call(contextOf(at), f.dataset.pluginAction, fields, opener);
  });

  // The rail's « Plugins » button lists the panels that need no message (htmx, a GET): the panel opens on the list.
  document.addEventListener('htmx:beforeRequest', function (e) {
    var t = e.detail.elt;
    if (t && t.hasAttribute && t.hasAttribute('data-plugin-ouvre')) { stop(); open(t); }
  });
  document.addEventListener('htmx:afterSwap', function (e) {
    if (e.detail.target === body) panel.focus();
  });
  // Another message is shown: the call ends and the panel closes. The plugin is called again by a click, never by a message being opened.
  document.addEventListener('htmx:afterSettle', function (e) {
    var t = e.detail.target;
    if (t && t.id === 'lecture' && !panel.hidden && !t.contains(opener)) close(false);
  });

  panel.addEventListener('click', function (e) {
    if (e.target.closest('[data-plugin-ferme]')) close(true);
  });
  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && !panel.hidden && panel.contains(document.activeElement)) { e.preventDefault(); close(true); }
  });
})();
