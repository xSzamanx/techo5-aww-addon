package main

import (
	"encoding/json"
	"os"
	"testing"
	"unicode/utf8"
)

func TestPickLocale(t *testing.T) {
	all := []string{"en-US", "de-DE", "en-GB", "es-ES", "es-MX", "fr-CA", "pt-BR"}
	for _, c := range []struct {
		name, chosen, screen string
		have                 []string
		want                 string
	}{
		{"chosen", "es-MX", "en", all, "es-MX"},
		{"chosen but not there: the screen's", "ja-JP", "de", all, "de-DE"},
		{"screen es: Spain first", "", "es", all, "es-ES"},
		{"screen with a region", "", "es-MX", all, "es-MX"},
		{"screen with a region not there", "", "en-AU", all, "en-US"},
		{"screen fr: the only French", "", "fr", all, "fr-CA"},
		{"screen pt", "", "pt", all, "pt-BR"},
		{"no models for the screen's language", "", "pl", all, "en-US"},
		{"the bridge's own not there either", "", "pl", []string{"de-DE", "es-ES"}, "de-DE"},
		{"a language with no preferred list", "", "sv", []string{"en-US", "sv-SE"}, "sv-SE"},
		{"case", "", "ES", all, "es-ES"},
	} {
		t.Run(c.name, func(t *testing.T) {
			def := c.have[0]
			if got, why := pickLocale(c.chosen, c.screen, def, c.have); got != c.want {
				t.Errorf("pickLocale = %s (%s), want %s", got, why, c.want)
			}
		})
	}
	if got, _ := pickLocale("", "en", "", nil); got != "" {
		t.Errorf("no locales: %q", got)
	}
}

func TestSettingLocale(t *testing.T) {
	for v, want := range map[any]string{
		"es-ES Spanish (Spain)":                "es-ES",
		"Automatic (TECHO5's screen language)": "",
		"":                                     "",
		nil:                                    "",
		42.0:                                   "",
		"es-ES":                                "es-ES",
	} {
		if got := settingLocale(v); got != want {
			t.Errorf("settingLocale(%v) = %q, want %q", v, got, want)
		}
	}
}

// Every option of addon.json's language setting names a locale (the first, the automatic choice,
// none), and fits TECHO5's limits.
func TestManifestLanguageOptions(t *testing.T) {
	b, err := os.ReadFile("../../addon.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Capabilities []string `json:"capabilities"`
		Settings     struct {
			Fields []struct {
				Key, Label, Type string
				Options          []string
			} `json:"fields"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Settings.Fields) != 1 || m.Settings.Fields[0].Key != settingKey || m.Settings.Fields[0].Type != "select" {
		t.Fatalf("settings: %+v", m.Settings)
	}
	opts := m.Settings.Fields[0].Options
	if len(opts) > 32 {
		t.Errorf("%d options, TECHO5 takes 32", len(opts))
	}
	seen := map[string]bool{}
	for i, o := range opts {
		if utf8.RuneCountInString(o) > 64 {
			t.Errorf("option %q is over 64 characters", o)
		}
		l := settingLocale(o)
		if (i == 0) != (l == "") {
			t.Errorf("option %d %q: locale %q", i, o, l)
		}
		if seen[l] {
			t.Errorf("locale %q twice", l)
		}
		seen[l] = true
	}
	for _, list := range preferred {
		for _, l := range list {
			if !seen[l] {
				t.Errorf("%s is preferred for a screen language but no option", l)
			}
		}
	}
}
