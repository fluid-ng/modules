// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// oldStateFile is a state file as the first version wrote it, with the French Go names as keys.
const oldStateFile = `{"Cle":"3",` +
	`"Dossiers":{"2":{"ID":"2","Parent":"0","Nom":"Inbox","Type":2}},` +
	`"PrecCle":"2",` +
	`"PrecDossiers":{"3":{"ID":"3","Parent":"0","Nom":"Trash","Type":4}},` +
	`"Collections":{` +
	`"2":{"Cle":"5","Jeton":"6","Connus":{"104":"n"},"Attente":[{"ID":"103"},{"ID":"102","Retire":true}],` +
	`"Prec":{"Cle":"4","Jeton":"5","Connus":{},"Attente":null},` +
	`"Options":{"Corps":"2","Troncature":2000,"MIMESupport":"2","MIMETroncature":"3","Filtre":"5"}},` +
	`"257":{"Cle":"1","Jeton":"7","Connus":{},"Attente":null,` +
	`"Options":{"Corps":"1","Troncature":0,"MIMESupport":"","MIMETroncature":"","Filtre":""}}},` +
	`"PingDossiers":["2"],"PingBattement":60}`

// A running server holds files under these keys and this name: a rename of the Go fields must
// leave both alone, or every device starts its synchronisation over.
func TestStateFileCompatibility(t *testing.T) {
	dir := t.TempDir()
	// The name is the first 16 bytes of sha256("camille@example.org\x00TEL1"), in hex.
	path := filepath.Join(dir, "af2b367fd1c3f711eef0ffd7c355e10c.json")
	if err := os.WriteFile(path, []byte(oldStateFile), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, write, release, err := store.Open("camille@example.org", "TEL1")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	want := &Device{
		Key:         "3",
		Folders:     map[string]Folder{"2": {ID: "2", Parent: "0", Name: "Inbox", Type: 2}},
		PrevKey:     "2",
		PrevFolders: map[string]Folder{"3": {ID: "3", Parent: "0", Name: "Trash", Type: 4}},
		Collections: map[string]*Collection{
			"2": {
				Snapshot: Snapshot{Key: "5", Token: "6", Known: map[string]string{"104": "n"},
					Pending: []Change{{ID: "103"}, {ID: "102", Removed: true}}},
				Prev:    &Snapshot{Key: "4", Token: "5", Known: map[string]string{}},
				Options: Options{Body: "2", Truncation: 2000, MIMESupport: "2", MIMETruncation: "3", Filter: "5"},
			},
			"257": {
				Snapshot: Snapshot{Key: "1", Token: "7", Known: map[string]string{}},
				Options:  Options{Body: "1"},
			},
		},
		PingFolders:   []string{"2"},
		PingHeartbeat: 60,
	}
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		t.Fatalf("decoded state: %s", gotJSON)
	}

	if err := write(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var written, old any
	if err := json.Unmarshal(b, &written); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(oldStateFile), &old); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(written, old) {
		t.Fatalf("encoded state: %s", b)
	}
}
