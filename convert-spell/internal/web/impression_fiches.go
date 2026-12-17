// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Printing records, as Classic's /h/printcontacts and /h/printtasks do: a contact or an address
// book, its records side by side; a task or a list, each task with its fields, then its notes. The
// page prints itself once ready, as the message's.

const (
	// maxPrintContacts and maxPrintTasks bound what a page prints at once: an address book is
	// read by pages of printPageContacts; each task of a list is read whole, one request each.
	maxPrintContacts  = 1000
	printPageContacts = 250
	maxPrintTasks     = 200
)

// PrintContactsView is the print page of records.
type PrintContactsView struct {
	Title   string
	Account string
	Auto    bool // print as soon as the page is ready
	Cards   []mail.Contact
	Max     int  // the bound, said when More
	More    bool // the address book holds more than was printed
}

// PrintTasksView is the print page of tasks.
type PrintTasksView struct {
	L       *i18n.Lang // the language of the page, for the dates
	Title   string
	Account string
	Auto    bool
	List    string // the list's name, under each task as Classic writes the folder
	Tasks   []mail.Task
	Max     int
	More    bool
	Loc     *time.Location
}

// When writes a date in full: on paper, « demain » means nothing.
func (v PrintTasksView) When(t time.Time) string { return dateLongue(v.L, t.In(v.Loc)) }

// InProgress tells whether a progress value is worth writing.
func (PrintTasksView) InProgress(t mail.Task) bool { return t.Progress > 0 && t.Progress < 100 }

// printContact prints a record, the directory's included.
func (s *Server) printContact(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.Contact(r.Context(), r.PathValue("carnet"), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "impression-contacts", PrintContactsView{Title: c.LabelIn(lang(r)), Account: s.account(r), Auto: r.URL.Query().Get("auto") != "0",
		Cards: []mail.Contact{*c}})
}

// printAddressBook prints an address book, in name order, as far as maxPrintContacts. The
// directory is not printed whole, nor the trash.
func (s *Server) printAddressBook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("carnet")
	book, err := s.addressBookOf(ctx, id) // neither the directory nor the trash
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PrintContactsView{Title: book.Name, Account: s.account(r), Auto: r.URL.Query().Get("auto") != "0", Max: maxPrintContacts}
	for offset := 0; offset <= maxPrintContacts; offset += printPageContacts {
		page, err := s.store.ListContacts(ctx, id, "", offset, printPageContacts)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		v.Cards = append(v.Cards, page...)
		if len(page) < printPageContacts {
			break
		}
	}
	// The list's selection (f, identifiers separated by commas): those records alone, in the book's order.
	if f := r.URL.Query().Get("f"); f != "" {
		chosen := strings.Split(f, ",")
		if len(chosen) > maxSelectedContacts {
			http.Error(w, lang(r).T("Selection too large."), http.StatusBadRequest)
			return
		}
		v.Cards = slices.DeleteFunc(v.Cards, func(c mail.Contact) bool { return !slices.Contains(chosen, c.ID) })
		word := "fiche"
		if len(v.Cards) > 1 {
			word = "fiches"
		}
		v.Title = fmt.Sprintf("%s · %d %s", book.Name, len(v.Cards), word)
	}
	if len(v.Cards) > maxPrintContacts {
		v.Cards, v.More = v.Cards[:maxPrintContacts], true
	}
	s.render(w, r, "impression-contacts", v)
}

// printTask prints a task.
func (s *Server) printTask(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, err := s.store.Task(ctx, r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PrintTasksView{L: lang(r), Title: t.Title, Account: s.account(r), Auto: r.URL.Query().Get("auto") != "0", Tasks: []mail.Task{*t},
		Loc: s.store.Timezone(ctx)}
	if v.List, err = s.taskListName(r, t.ListID); err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "impression-taches", v)
}

// printTaskList prints what the list shows (f: to do, done, all), each task read whole, as far as
// maxPrintTasks.
func (s *Server) printTaskList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("liste")
	name, err := s.taskListName(r, id)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	// The list's selection (t, identifiers separated by commas): those tasks alone, done or not, in
	// the list's order.
	filter, chosen := mail.ReadFilterTasks(r.URL.Query().Get("f")), []string(nil)
	if t := r.URL.Query().Get("t"); t != "" {
		if chosen, filter = strings.Split(t, ","), mail.TasksAll; len(chosen) > maxSelectedTasks {
			http.Error(w, lang(r).T("Selection too large."), http.StatusBadRequest)
			return
		}
	}
	l, err := s.store.ListTasks(ctx, id, filter)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PrintTasksView{L: lang(r), Title: name, Account: s.account(r), Auto: r.URL.Query().Get("auto") != "0", List: name, Max: maxPrintTasks,
		Loc: s.store.Timezone(ctx)}
	if chosen != nil {
		l = slices.DeleteFunc(l, func(t mail.Task) bool { return !slices.Contains(chosen, t.ID) })
		v.Title = lang(r).Tf("%s · %s", name, lang(r).Nf(len(l), "%d task", "%d tasks"))
	}
	if len(l) > maxPrintTasks {
		l, v.More = l[:maxPrintTasks], true
	}
	for _, summary := range l {
		t, err := s.store.Task(ctx, summary.ID)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		v.Tasks = append(v.Tasks, *t)
	}
	s.render(w, r, "impression-taches", v)
}

// taskListName names a list of the account, or of a share it added.
func (s *Server) taskListName(r *http.Request, id string) (string, error) {
	lists, err := s.store.ListsTasks(r.Context())
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(lists, func(f mail.Folder) bool { return f.ID == id })
	if i < 0 {
		return "", mail.ErrNotFound
	}
	return lists[i].Name, nil
}
