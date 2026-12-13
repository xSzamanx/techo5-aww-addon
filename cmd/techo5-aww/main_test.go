package main

import (
	"strings"
	"testing"
)

// The bridge counts samples of what it was sent; at turns them back into mic.sock frames, across the
// gaps a dropped frame leaves in the seq numbers.
func TestAt(t *testing.T) {
	a := &addon{}
	for i, seq := range []uint64{10, 11, 13, 14} { // 12 was dropped before it reached us
		a.seqs[i] = seq
		a.frames++
	}
	for _, c := range []struct {
		sample uint64
		seq    uint64
		off    int
		ok     bool
	}{
		{0, 10, 0, true}, // the first frame's first sample
		{1, 10, 1, true},
		{320, 10, 320, true},
		{321, 11, 1, true},
		{640 + 100, 13, 100, true},
		{4 * 320, 14, 320, true},
		{4*320 + 1, 0, 0, false}, // not sent yet
	} {
		seq, off, ok := a.at(c.sample)
		if ok != c.ok || (ok && (seq != c.seq || off != c.off)) {
			t.Errorf("at(%d) = %d, %d, %v; want %d, %d, %v", c.sample, seq, off, ok, c.seq, c.off, c.ok)
		}
	}
}

func TestList(t *testing.T) {
	for _, c := range []struct {
		name   string
		lines  []string
		order  string
		legacy bool
		bad    bool
	}{
		{"locales", []string{"WORDS en-US alexa echo", "WORDS es-ES alexa", "LISTED"}, "en-US es-ES", false, false},
		{"a bridge from before locales", []string{"WORDS alexa echo"}, "", true, false},
		{"no models", []string{"LISTED"}, "", false, false},
		{"something else", []string{"ERR boom"}, "", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ch := make(chan string, len(c.lines))
			for _, l := range c.lines {
				ch <- l
			}
			a := &addon{}
			err := a.list(ch)
			if (err != nil) != c.bad {
				t.Fatalf("err %v", err)
			}
			if c.bad {
				return
			}
			if got := strings.Join(a.order, " "); got != c.order || a.legacy != c.legacy {
				t.Errorf("order %q legacy %v", got, a.legacy)
			}
			if c.legacy && strings.Join(a.words[""], ",") != "alexa,echo" {
				t.Errorf("legacy words %v", a.words)
			}
		})
	}
}
