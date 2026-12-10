package main

import "testing"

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
