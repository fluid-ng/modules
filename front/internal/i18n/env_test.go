// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"sync"
	"testing"
)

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
		"a language we lack":      {map[string]string{EnvVar: "ja"}, "en"},
		"not a locale name":       {map[string]string{EnvVar: "../fr"}, "en"},
		"empty":                   {map[string]string{EnvVar: ""}, "en"},
		"English asked":           {map[string]string{EnvVar: "en_US"}, "en"},
		"copied from LANG":        {map[string]string{EnvVar: "fr_FR.UTF-8"}, "fr"},
		"with a modifier":         {map[string]string{EnvVar: "fr_FR@euro"}, "fr"},
		"charset alone":           {map[string]string{EnvVar: ".UTF-8"}, "en"},
		"a list is not a name":    {map[string]string{EnvVar: "fr:en"}, "en"},
		"LANG alone is not read":  {map[string]string{"LANG": "fr_FR.UTF-8", "LC_ALL": "fr_FR.UTF-8", "LANGUAGE": "fr"}, "en"},
		"LANG does not beat it":   {map[string]string{"LANG": "fr_FR.UTF-8", EnvVar: "en"}, "en"},
	} {
		if got := FromEnv(env(c.env)).Code(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestProcessReadsTheEnvironmentOnce(t *testing.T) {
	oldGetenv := getenv
	t.Cleanup(func() { getenv, processOnce, process = oldGetenv, sync.Once{}, nil })
	readings := 0
	getenv = func(k string) string {
		readings++
		return map[string]string{EnvVar: "fr"}[k]
	}
	processOnce, process = sync.Once{}, nil
	withTable(t, "fr", map[string]string{})
	a, b := Process(), Process()
	if a != b || a.Code() != "fr" {
		t.Errorf("%v %v", a.Code(), b.Code())
	}
	if readings != 1 {
		t.Errorf("the environment was read %d times, want 1", readings)
	}
}
