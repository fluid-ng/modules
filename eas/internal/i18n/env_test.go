// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import "testing"

func env(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func TestFromEnv(t *testing.T) {
	withTable(t, "fr", map[string]string{})
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"nothing":                 {nil, "en"},
		"French asked":            {map[string]string{EnvVar: "fr"}, "fr"},
		"French, written another": {map[string]string{EnvVar: "FR_ca"}, "fr"},
		"a language we lack":      {map[string]string{EnvVar: "de"}, "en"},
		"not a locale name":       {map[string]string{EnvVar: "../fr"}, "en"},
		"empty":                   {map[string]string{EnvVar: ""}, "en"},
		"English asked":           {map[string]string{EnvVar: "en_US"}, "en"},
		"LANG alone is not read":  {map[string]string{"LANG": "fr_FR.UTF-8", "LC_ALL": "fr_FR.UTF-8", "LANGUAGE": "fr"}, "en"},
		"LANG does not beat it":   {map[string]string{"LANG": "fr_FR.UTF-8", EnvVar: "en"}, "en"},
	} {
		if got := FromEnv(env(c.env)).Code(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestProcessIsAskedOnce(t *testing.T) {
	if Process() != Process() {
		t.Error("the process language is one value")
	}
}
