package main

import (
	"regexp"
	"strings"
)

// settingKey is the add-on's setting that chooses the model sets' locale (addon.json).
const settingKey = "language"

// localeTag is a locale at the start of a setting's option ("es-ES Spanish (Spain)").
var localeTag = regexp.MustCompile(`^([a-z]{2,3}-[A-Z]{2})(\s|$)`)

// settingLocale is the locale an option of the language setting names, "" for the automatic choice
// (or no setting saved).
func settingLocale(v any) string {
	s, _ := v.(string)
	if m := localeTag.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

// preferred are the locales tried first for a screen language, in order: Amazon's own for that
// language, where the firmware has them.
var preferred = map[string][]string{
	"ar": {"ar-SA"},
	"de": {"de-DE"},
	"en": {"en-US", "en-GB", "en-CA", "en-AU", "en-IN"},
	"es": {"es-ES", "es-MX", "es-US"},
	"fr": {"fr-FR", "fr-CA"},
	"hi": {"hi-IN"},
	"it": {"it-IT"},
	"ja": {"ja-JP"},
	"nl": {"nl-NL"},
	"pt": {"pt-BR"},
}

// pickLocale is the locale whose model sets are used: the one chosen in the add-on's settings where
// the firmware has it; otherwise the one closest to TECHO5's screen language (screen, a BCP 47 tag);
// otherwise def (the bridge's first), where the firmware has it; otherwise the first there is.
// have are the locales the firmware has, the bridge's order; why says how it was chosen.
func pickLocale(chosen, screen, def string, have []string) (loc, why string) {
	if len(have) == 0 {
		return "", "the firmware has no model sets"
	}
	has := func(l string) bool {
		for _, h := range have {
			if strings.EqualFold(h, l) {
				return true
			}
		}
		return false
	}
	exact := func(l string) string {
		for _, h := range have {
			if strings.EqualFold(h, l) {
				return h
			}
		}
		return ""
	}
	if chosen != "" {
		if has(chosen) {
			return exact(chosen), "chosen in the add-on's settings"
		}
		why = "the firmware has no " + chosen + "; "
	}
	if l := exact(screen); l != "" {
		return l, why + "the screen's language"
	}
	lang := strings.ToLower(screen)
	if i := strings.IndexAny(lang, "-_"); i >= 0 {
		lang = lang[:i]
	}
	for _, l := range preferred[lang] {
		if has(l) {
			return exact(l), why + "the screen's language"
		}
	}
	for _, h := range have {
		if strings.HasPrefix(strings.ToLower(h), lang+"-") {
			return h, why + "the screen's language"
		}
	}
	if has(def) {
		return exact(def), why + "none for the screen's language (" + screen + ")"
	}
	return have[0], why + "none for the screen's language (" + screen + ")"
}

// language is a locale's language, as wake.register's languages take it ("es-ES" -> "es").
func language(loc string) string {
	if i := strings.IndexByte(loc, '-'); i > 0 {
		return loc[:i]
	}
	return loc
}
