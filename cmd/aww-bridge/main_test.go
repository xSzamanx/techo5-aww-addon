package main

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// helperOut feeds the helper's output lines to read, as pryon_stream prints them, and gives back the
// lines the bridge said to the add-on.
func helperOut(t *testing.T, aligned bool, out string) []string {
	t.Helper()
	ours, theirs := net.Pipe()
	defer ours.Close()
	h := &helper{s: &session{conn: ours}, id: "alexa", keyword: "ALEXA", base: 1000}
	if aligned {
		h.align = []string{"-a", "x"}
	}
	var said []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(theirs)
		for sc.Scan() {
			said = append(said, sc.Text())
		}
	}()
	h.read(strings.NewReader(out))
	ours.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the bridge's lines did not end")
	}
	return said
}

func TestStopAfterWake(t *testing.T) {
	for _, c := range []struct {
		name    string
		aligned bool
		out     string
		want    []string
	}{
		{"without an aligner", false,
			"KW ALEXA 2 100 8000\nKW STOP 2 9000 16000\n",
			[]string{"WAKE alexa 1100 9000 7400", "STOP alexa 17000"}},
		{"waits for its wake's alignment", true,
			"KW ALEXA 2 100 8000\nKW STOP 2 9000 16000\nAL 8000 8200 0 0\n",
			[]string{"WAKE alexa 1100 9000 9200", "STOP alexa 17000"}},
		{"once per wake", false,
			"KW ALEXA 2 100 8000\nKW STOP 2 9000 16000\nKW STOP 2 17000 20000\n",
			[]string{"WAKE alexa 1100 9000 7400", "STOP alexa 17000"}},
		{"too long after its word", false,
			"KW ALEXA 2 100 8000\nKW STOP 2 9000 40001\n",
			[]string{"WAKE alexa 1100 9000 7400"}},
		{"with no wake", false,
			"KW STOP 2 9000 16000\n",
			nil},
		{"not an accept", false,
			"KW ALEXA 2 100 8000\nKW STOP 1 9000 16000\n",
			[]string{"WAKE alexa 1100 9000 7400"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := helperOut(t, c.aligned, c.out)
			if strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Errorf("said %q, want %q", got, c.want)
			}
		})
	}
}

// chroot makes a firmware chroot with these model sets ("es-ES/ALEXA") and points -root at it.
func chroot(t *testing.T, sets ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, s := range sets {
		d := filepath.Join(dir, keywordDir, s)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "pryon.manifest"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := *root
	*root = dir
	t.Cleanup(func() { *root = old })
}

func TestLocales(t *testing.T) {
	chroot(t, "es-ES/ALEXA", "en-US/ALEXA", "en-US/ECHO", "de-DE/ALEXA", "xx/ALEXA", "fr-FR/NOTAWORD")
	var got []string
	for _, l := range locales() {
		got = append(got, l.locale+":"+strings.Join(l.words, ","))
	}
	// -locale (en-US) first, then in order; a folder that is no locale or has no word is left out.
	if want := "en-US:alexa,echo de-DE:alexa es-ES:alexa"; strings.Join(got, " ") != want {
		t.Errorf("locales = %q, want %q", got, want)
	}
}

// The add-on asks for the list, chooses a locale, and a locale the firmware lacks is refused.
func TestListAndLocale(t *testing.T) {
	chroot(t, "en-US/ALEXA", "es-ES/ALEXA", "es-ES/ECHO")
	ours, theirs := net.Pipe()
	s := &session{conn: ours, helpers: map[string]*helper{}}
	go s.run()
	defer theirs.Close()
	sc := bufio.NewScanner(theirs)
	next := func() string {
		_ = theirs.SetReadDeadline(time.Now().Add(2 * time.Second))
		if !sc.Scan() {
			t.Fatal("no line", sc.Err())
		}
		return sc.Text()
	}
	go func() { _, _ = theirs.Write([]byte{'L'}) }()
	for _, want := range []string{"WORDS en-US alexa", "WORDS es-ES alexa echo", "LISTED"} {
		if got := next(); got != want {
			t.Errorf("said %q, want %q", got, want)
		}
	}
	go func() { _, _ = theirs.Write(append([]byte{'C', 5}, "ja-JP"...)) }()
	if got := next(); got != "ERR no model sets for ja-JP" {
		t.Errorf("said %q", got)
	}
	go func() { _, _ = theirs.Write(append([]byte{'C', 5}, "es-ES"...)) }()
	time.Sleep(100 * time.Millisecond)
	// echo has a model in es-ES, not in en-US: with es-ES chosen, its helper is what fails to start here.
	go func() { _, _ = theirs.Write(append([]byte{'W', 4}, "echo"...)) }()
	if got := next(); strings.Contains(got, "no model") {
		t.Errorf("with es-ES chosen: %q", got)
	}
}
