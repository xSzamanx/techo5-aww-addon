package main

import (
	"bufio"
	"net"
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

func TestChooseRoot(t *testing.T) {
	for _, c := range []struct {
		name  string
		root  string
		named bool
		there []string
		want  string
	}{
		{"the new folder", engineRoot, false, []string{engineRoot, oldRoot}, engineRoot},
		{"only the old folder", engineRoot, false, []string{oldRoot}, oldRoot},
		{"neither", engineRoot, false, nil, engineRoot},
		{"-root named", "/data/x", true, []string{oldRoot}, "/data/x"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := chooseRoot(c.root, c.named, func(p string) bool {
				for _, x := range c.there {
					if x == p {
						return true
					}
				}
				return false
			})
			if got != c.want {
				t.Errorf("chooseRoot = %s, want %s", got, c.want)
			}
		})
	}
}
