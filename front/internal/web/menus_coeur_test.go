// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// menuCore is a source that does not hold the files, the tasks and four sections of the settings yet, and whose settings are its own, as the core.
type menuCore struct{ *demo.Store }

func (menuCore) NoClassic() bool { return true }
func (menuCore) Unoffered(key string) bool {
	switch key {
	case "files", "tasks", "accounts", "forwarding", "blocked", "archive", "calendar-card", "calendar-rights", "invitation-settings", "shared-search":
		return true
	}
	return false
}

// The menus list only what the source holds: no « Files » nor « Tasks » that lead to « not offered », no section of the settings that has
// nothing to show. A source that says nothing offers them all, as the demo and Zimbra do.
func TestTheMenusLeaveOutWhatTheSourceDoesNotHold(t *testing.T) {
	_, core, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return menuCore{d} })
	_, plain, _ := tasksAtTime(t, nil)
	hrefs := map[string][]string{
		"/ng/": {`href="/ng/fichiers"`, `href="/ng/taches"`},
		"/ng/reglages/general": {`href="/ng/reglages/comptes"`, `href="/ng/reglages/transfert"`, `href="/ng/reglages/bloques"`,
			`href="/ng/reglages/archive"`},
	}
	for page, list := range hrefs {
		_, coreBody := get(t, core, page, nil)
		_, plainBody := get(t, plain, page, nil)
		for _, h := range list {
			if strings.Contains(coreBody, h) {
				t.Errorf("%s: the source that does not hold it still lists %s", page, h)
			}
			if !strings.Contains(plainBody, h) {
				t.Errorf("%s: a source that says nothing no longer lists %s", page, h)
			}
		}
	}
	// What it holds stays, and a section left out is still there by its address (a link kept, a bookmark).
	_, body := get(t, core, "/ng/reglages/general", nil)
	for _, h := range []string{`href="/ng/reglages/personas"`, `href="/ng/reglages/agenda"`, `href="/ng/reglages/securite"`} {
		if !strings.Contains(body, h) {
			t.Errorf("a section the source holds is no longer listed: %s", h)
		}
	}
	if resp, _ := get(t, core, "/ng/reglages/transfert", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("a section left out of the menu answers %d by its address", resp.StatusCode)
	}
}

// The calendar's card and the help of the search do not speak of the classic version on a source that has none.
func TestThePagesOfTheCoreSpeakOfNoOtherWebmail(t *testing.T) {
	_, core, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return menuCore{d} })
	_, plain, _ := tasksAtTime(t, nil)
	for _, c := range []struct{ page, word string }{{"/ng/reglages/agenda", "version classique"}, {"/ng/reglages/aide", "Zimbra"}} {
		for _, lang := range []string{"fr", "en"} {
			hdr := map[string]string{"Accept-Language": lang}
			_, coreBody := get(t, core, c.page, hdr)
			_, plainBody := get(t, plain, c.page, hdr)
			word := c.word
			if lang == "en" {
				word = map[string]string{"version classique": "classic version", "Zimbra": "Zimbra syntax"}[c.word]
			}
			if strings.Contains(coreBody, word) {
				t.Errorf("%s (%s): the core's page says %q", c.page, lang, word)
			}
			if !strings.Contains(plainBody, word) {
				t.Errorf("%s (%s): a source with a classic version no longer says %q", c.page, lang, word)
			}
		}
	}
}

// Nothing the source does not hold is reachable from what the pages draw: not the menu, nor the palette, the help, the composer or a
// message read; and a key a template misspells is refused, not offered.
func TestNoPathLeadsToWhatTheSourceDoesNotHold(t *testing.T) {
	_, core, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return menuCore{d} })
	_, plain, _ := tasksAtTime(t, nil)
	en := map[string]string{"Accept-Language": "en"}
	_, inbox := get(t, core, "/ng/d/2", en)
	m := regexp.MustCompile(`href="(/ng/d/2/m/[^"?#]+)"`).FindStringSubmatch(inbox)
	if m == nil {
		t.Fatal("no message in the list")
	}
	parts := strings.Split(m[1], "/")
	fil, conv := parts[3], parts[5]
	pages := []string{"/ng/", "/ng/nouveau", m[1], "/ng/palette", "/ng/palette?fil=" + fil + "&conv=" + conv, "/ng/reglages/aide"}
	leads := []string{`/ng/fichiers`, `/ng/taches`, `joindre-fichiers`, `data-touche="t"`}
	// What a source that says nothing keeps, page by page.
	kept := map[string][]string{"/ng/": {`/ng/fichiers`, `/ng/taches`}, "/ng/nouveau": {"Attach from Files", "joindre-fichiers"}, m[1]: {`data-touche="t"`},
		"/ng/palette": {"Open files", "Open tasks"}, "/ng/palette?fil=" + fil + "&conv=" + conv: {"Create a task", "Open files", "Open tasks"},
		"/ng/reglages/aide": {"Create a task", "files or tasks"}}
	for _, page := range pages {
		_, coreBody := get(t, core, page, en)
		_, plainBody := get(t, plain, page, en)
		for _, l := range leads {
			if strings.Contains(coreBody, l) {
				t.Errorf("%s: the core's page still leads to %q", page, l)
			}
		}
		for _, w := range []string{"Create a task", "Open files", "Open tasks", "Save in Files"} {
			if strings.Contains(coreBody, w) {
				t.Errorf("%s: the core's page still says %q", page, w)
			}
		}
		for _, w := range kept[page] {
			if !strings.Contains(plainBody, w) {
				t.Errorf("%s: a source that says nothing no longer offers %q", page, w)
			}
		}
		// The page says which modules have no shortcut, for the script: the bar of the lists and the header of the settings alike.
		if page == "/ng/" || page == "/ng/reglages/aide" {
			if !strings.Contains(coreBody, `data-sans-module="4 5"`) {
				t.Errorf("%s: the core's page does not say that the files and the tasks have no shortcut", page)
			}
			if !strings.Contains(plainBody, `data-sans-module=""`) {
				t.Errorf("%s: a source that says nothing must leave no module without a shortcut", page)
			}
		}
	}
	// « Save in Files » is on the attachments of a message: every message of the list is read, on both sources.
	saved := 0
	for _, h := range regexp.MustCompile(`href="(/ng/d/2/m/[^"?#]+)"`).FindAllStringSubmatch(inbox, -1) {
		_, c := get(t, core, h[1], en)
		_, p := get(t, plain, h[1], en)
		if strings.Contains(c, "Save in Files") {
			t.Errorf("%s: the core's page offers « Save in Files »", h[1])
		}
		if strings.Contains(p, "Save in Files") {
			saved++
		}
	}
	if saved == 0 {
		t.Error("no message of a source that says nothing offers « Save in Files »: the test no longer looks where it is drawn")
	}
	_, helpCore := get(t, core, "/ng/reglages/aide", en)
	_, helpPlain := get(t, plain, "/ng/reglages/aide", en)
	if !strings.Contains(helpCore, "contacts, in the order of the bar") || strings.Contains(helpCore, "files or tasks") {
		t.Error("the help of the core still says the shortcuts go to files and tasks")
	}
	if !strings.Contains(helpPlain, "files or tasks") {
		t.Error("the help of a source that holds them no longer says so")
	}
	s := &Server{}
	if _, err := s.offeredKey("fichiers"); err == nil {
		t.Error("a key misspelt in a template is offered")
	}
}

// A source that keeps no calendar setting does not show the card that would refuse every change, and the little calendar offers no task where
// there is none; a card of the archiving without a folder is the main button only.
type archiveButton struct{ menuCore }

func (a archiveButton) FrontPrefs(ctx context.Context) (mail.FrontPrefs, error) {
	p, err := a.menuCore.Store.FrontPrefs(ctx)
	p.NoArchiveFolder = true
	return p, err
}

func TestTheCardsAndTheMiniCalendarOfASourceWithoutThem(t *testing.T) {
	en := map[string]string{"Accept-Language": "en"}
	_, core, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return menuCore{d} })
	_, plain, _ := tasksAtTime(t, nil)
	_, coreBody := get(t, core, "/ng/reglages/agenda", en)
	_, plainBody := get(t, plain, "/ng/reglages/agenda", en)
	if strings.Contains(coreBody, `id="agenda-carte"`) || !strings.Contains(plainBody, `id="agenda-carte"`) {
		t.Errorf("the card of the calendar: the core shows it %v, a source that keeps it %v", strings.Contains(coreBody, `id="agenda-carte"`), strings.Contains(plainBody, `id="agenda-carte"`))
	}
	_, coreMini := get(t, core, "/ng/mini", en)
	_, plainMini := get(t, plain, "/ng/mini", en)
	if strings.Contains(coreMini, "with Shift, a task") || !strings.Contains(coreMini, `data-tache=""`) || !strings.Contains(coreMini, "make an appointment of it.") {
		t.Errorf("the little calendar of the core offers a task or none of the appointment: %.300q", coreMini)
	}
	if !strings.Contains(plainMini, "with Shift, a task") || strings.Contains(plainMini, `data-tache=""`) {
		t.Errorf("the little calendar of a source with tasks lost its task: %.300q", plainMini)
	}
	_, button, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return archiveButton{menuCore{d}} })
	_, withButton := get(t, button, "/ng/reglages/general", en)
	_, withFolder := get(t, plain, "/ng/reglages/general", en)
	card := func(body string) string {
		i := strings.Index(body, `id="archivage"`)
		if i < 0 {
			return ""
		}
		return body[i : i+strings.Index(body[i:], "</form>")]
	}
	if c := card(withButton); c == "" || !strings.Contains(c, `name="bouton"`) || strings.Contains(c, `name="dossier"`) {
		t.Errorf("the archiving card of a source without an archive folder: %.400q", c)
	}
	if c := card(withFolder); !strings.Contains(c, `name="dossier"`) || !strings.Contains(c, `name="bouton"`) {
		t.Errorf("the archiving card of a source with a folder lost a part: %.400q", c)
	}
}

// A source that does not keep the calendar's card says nothing of it; one that does, and cannot read it now, says so.
type unreadableCalendar struct{ *demo.Store }

func (unreadableCalendar) CalendarPrefs(context.Context) (mail.CalendarPrefs, error) {
	return mail.CalendarPrefs{}, errors.New("unreadable")
}

func TestTheCalendarCardIsAbsentOrUnreadableButNeverBoth(t *testing.T) {
	en := map[string]string{"Accept-Language": "en"}
	const phrase = "The calendar settings cannot be read for now."
	_, core, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return menuCore{d} })
	_, failing, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return unreadableCalendar{d} })
	_, plain, _ := tasksAtTime(t, nil)
	_, coreBody := get(t, core, "/ng/reglages/agenda", en)
	_, failBody := get(t, failing, "/ng/reglages/agenda", en)
	_, plainBody := get(t, plain, "/ng/reglages/agenda", en)
	if strings.Contains(coreBody, "cannot be read for now") || strings.Contains(coreBody, `id="agenda-carte"`) { // nor the permissions nor the invitations
		t.Error("the core says something of a card it does not keep")
	}
	if !strings.Contains(failBody, phrase) || strings.Contains(failBody, `id="agenda-carte"`) {
		t.Error("a source that keeps the card and cannot read it must say so, without the card")
	}
	if strings.Contains(plainBody, phrase) || !strings.Contains(plainBody, `id="agenda-carte"`) {
		t.Error("a source that reads the card shows it")
	}
	// The card of the little calendar promises a task only where there are tasks.
	if !strings.Contains(coreBody, `id="mini-calendrier"`) || strings.Contains(coreBody, "with Shift, a task") {
		t.Errorf("the little calendar's card on the core: shown %v, promises a task %v", strings.Contains(coreBody, `id="mini-calendrier"`), strings.Contains(coreBody, "with Shift, a task"))
	}
	if !strings.Contains(plainBody, "with Shift, a task for that day") {
		t.Error("a source with tasks lost the task of the little calendar's card")
	}
}

// The identifiers of conversations are numbers (Zimbra) or UUIDs (the core), alone or after the owner's account in a share; nothing that
// could end a selector or an attribute.
func TestTheConversationIdentifiersOfBothSourcesAreRead(t *testing.T) {
	const uuid = "82294651-7bb1-4501-831e-c0dfa80760ef"
	for id, want := range map[string]bool{
		"123": true, "-123": true, uuid: true, uuid + ":456": true, uuid + ":" + uuid: true, uuid + ":-7": true,
		"": false, "12345678901": false, "abc": false, uuid + "x": false, `1"]x`: false, "1;2": false, "1 2": false, uuid + ":": false,
	} {
		if got := convID.MatchString(id); got != want {
			t.Errorf("%q: %v, want %v", id, got, want)
		}
	}
}

// The folders of the core keep their UUID (the archive, the personal folders): a row of a search that is in one is acted on, and
// the folder can narrow the search.
func TestTheFolderIdentifiersOfASearchAreReadAsTheyAre(t *testing.T) {
	const uuid = "82294651-7bb1-4501-831e-c0dfa80760ef"
	for id, want := range map[string]bool{
		"2": true, uuid: true, uuid + ":2": true, uuid + ":" + uuid: true,
		"": false, "12345678901": false, uuid + "x": false, uuid + ":": false, "abc": false, `1"]x`: false, "1;2": false,
	} {
		if got := searchedFolder.MatchString(id); got != want {
			t.Errorf("acted on from a search, %q: %v, want %v", id, got, want)
		}
		if got := folderSearchID.MatchString(id); got != want && id != "12345678901" {
			t.Errorf("to narrow a search, %q: %v, want %v", id, got, want)
		}
	}
	groups, ok := groupsOf(searchList, []string{"a", "b", "c"}, "2,"+uuid+","+uuid)
	if !ok || len(groups) != 2 || len(groups[1].ids) != 2 || groups[1].folder != uuid {
		t.Errorf("groups: %v %v", groups, ok)
	}
}

// The core's folders that have no number (the archive, the personal ones) are the account's own as the numbered ones are: the undo
// is offered after a gesture from them, from the folder and from a search, « Empty this folder » and « Mark everything as read » too. A
// share's folder, after its owner's account, is not.
func TestTheCoreFoldersWithoutANumberAreTheAccountsOwn(t *testing.T) {
	const a, b = "82294651-7bb1-4501-831e-c0dfa80760ef", "0f3cb5c2-522d-4f9a-bc35-34e3a0458e52"
	if undo, spread := undoOf(a, []actionGroup{{folder: a, ids: []string{"c1"}}}, ""); undo != a || spread != "" {
		t.Errorf("from the folder: %q %q", undo, spread)
	}
	if undo, spread := undoOf(searchList, []actionGroup{{folder: a, ids: []string{"c1"}}}, a); undo != a || spread != "" {
		t.Errorf("from a search, one folder: %q %q", undo, spread)
	}
	if undo, spread := undoOf(searchList, []actionGroup{{folder: a, ids: []string{"c1"}}, {folder: "2", ids: []string{"c2"}}, {folder: b, ids: []string{"c3"}}}, a+",2,"+b); undo != searchList || spread != a+",2,"+b {
		t.Errorf("from a search, several: %q %q", undo, spread)
	}
	if undo, _ := undoOf(searchList, []actionGroup{{folder: a + ":" + b, ids: []string{"c1"}}}, ""); undo != "" {
		t.Errorf("a share's folder: %q", undo)
	}
	if undo, _ := undoOf("flag", nil, ""); undo != "" {
		t.Errorf("the followed: %q", undo)
	}
	if !emptiable(mail.Folder{ID: a, Icon: "folder", Count: 2}) || !emptiable(mail.Folder{ID: b, Icon: "archive", Count: 1}) {
		t.Error("a folder of the core that holds mail is emptied")
	}
	if emptiable(mail.Folder{ID: a + ":" + b, Icon: "folder", Count: 2}) || emptiable(mail.Folder{ID: a, Icon: "folder", Count: 0}) || emptiable(mail.Folder{ID: a, Icon: "inbox", Count: 2}) {
		t.Error("a share's folder, an empty one and the inbox are not emptied")
	}
	if colorable(mail.Folder{ID: a, Icon: "folder"}) || !colorable(mail.Folder{ID: "t-1", IsTag: true}) {
		t.Error("the core keeps a colour for a label, none for a folder")
	}
	for id, want := range map[string]bool{"2": true, a: true, a + ":" + b: false, "flag": false, "": false, a + "x": false} {
		if isFolderNumber(id) != want {
			t.Errorf("%q: %v", id, !want)
		}
	}
}
