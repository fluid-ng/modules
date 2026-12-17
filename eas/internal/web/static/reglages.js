// zcs-ng (front project) — the signature editor. Without this file, the text field remains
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
  tools.addEventListener('click', function (e) {
    var tool = e.target.closest('[data-commande]');
    if (!tool) return;
    var command = tool.dataset.commande;
    if (command !== 'lien') { document.execCommand(command); return; }
    var address = window.getSelection().toString().trim();
    if (/^https?:\/\//.test(address)) document.execCommand('createLink', false, address);
  });
  form.addEventListener('submit', function () { source.value = editor.innerHTML; });
})();
