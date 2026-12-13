// Command techo5-aww is a TECHO5 add-on that gives the device Amazon's own wake words ("Alexa",
// "Echo", "Computer", "Amazon"), heard by the Echo's own engine, through TECHO5's add-on wake words
// (wake1, docs/addon-wake-plan.md).
//
// It runs as its own unprivileged user, as every add-on does. It registers the words whose models the
// bridge has, and while the owner has one of them chosen as a wake word it takes the room audio
// (mic1) and passes it to the root bridge (cmd/aww-bridge), which runs the engine in the firmware
// chroot. Each word the bridge hears is reported back to TECHO5 by the mic.sock frame where its
// request starts; TECHO5 opens the turn from its own audio. A "stop" heard right after a word ("Alexa,
// stop") is reported as that wake's stop, which TECHO5 takes as its own stop word while something
// sounds. No audio leaves the device, none is kept.
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xSzamanx/techo5-aww-addon/internal/api"
	"github.com/xSzamanx/techo5-aww-addon/internal/bridge"
)

// seqRing is how many frames' seq numbers are remembered, to turn the bridge's sample counts back into
// mic.sock frames: ~20 s, past anything TECHO5 still takes (4 s).
const seqRing = 1024

// maxWordSamples is the longest a reported word may be from its start to its end (2 s at 16 kHz), as
// TECHO5 takes it.
const maxWordSamples = 2 * 16000

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	path := os.Getenv("TECHO5_ADDON_API")
	if path == "" {
		slog.Error("TECHO5_ADDON_API is not set: run me as a TECHO5 add-on")
		os.Exit(2)
	}
	sock := bridge.Socket
	if s := os.Getenv("AWW_BRIDGE"); s != "" {
		sock = s
	}
	for {
		err := run(path, sock)
		slog.Warn("techo5-aww: starting again in 5 s", "err", err)
		time.Sleep(5 * time.Second)
	}
}

type addon struct {
	c       *api.Client
	micPath string
	br      net.Conn
	out     chan []byte // to the bridge, in order

	// The firmware's locales as the bridge listed them, its first first, and the words of each; a
	// bridge from before locales ('C') lists only its own, as "".
	order      []string
	words      map[string][]string
	legacy     bool
	locale     string // the one in use
	registered bool   // its words are registered on this connection

	mu      sync.Mutex
	active  []string
	mic     *api.MicReader
	frames  uint64 // frames sent to the bridge since the last 'W'
	seqs    [seqRing]uint64
	props   byte
	dropped uint64
}

func run(path, sock string) error {
	br, err := dialBridge(sock)
	if err != nil {
		return err
	}
	defer br.Close()
	c, err := api.Dial(path)
	if err != nil {
		return err
	}
	defer c.Close()
	a := &addon{c: c, micPath: filepath.Join(filepath.Dir(path), "mic.sock"), br: br, out: make(chan []byte, 200)}
	defer a.stopMic()

	go a.write()
	lines := make(chan string, 16)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(br)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	a.out <- []byte{bridge.MsgList}
	if err := a.list(lines); err != nil {
		return err
	}
	if len(a.order) == 0 {
		return errors.New("the bridge has no Amazon models (is the firmware chroot in /data/aww-engine?)")
	}
	chosen := settingLocale(c.Hello.Settings[settingKey])
	if err := a.useLocale(chosen); err != nil {
		return err
	}

	for {
		select {
		case ev, ok := <-c.Events():
			if !ok {
				return errors.New("TECHO5 closed the connection")
			}
			if ev.Event == "settings" {
				var s api.SettingsEvent
				if err := json.Unmarshal(ev.Data, &s); err == nil {
					if l := settingLocale(s.Values[settingKey]); l != chosen {
						chosen = l
						if err := a.useLocale(chosen); err != nil {
							return err
						}
					}
				}
			}
			if ev.Event == "wake.active" {
				var w api.WakeActive
				if err := json.Unmarshal(ev.Data, &w); err == nil {
					var ids []string
					for _, x := range w.Words {
						ids = append(ids, x.ID)
					}
					a.apply(ids)
				}
			}
		case l, ok := <-lines:
			if !ok {
				return errors.New("the bridge closed the connection")
			}
			a.bridgeSaid(l)
		}
	}
}

func dialBridge(sock string) (net.Conn, error) {
	var last error
	for range 30 {
		c, err := net.Dial("unix", sock)
		if err == nil {
			return c, nil
		}
		last = err
		time.Sleep(2 * time.Second)
	}
	return nil, fmt.Errorf("the bridge (%s) is not there: %w", sock, last)
}

func (a *addon) write() {
	for b := range a.out {
		_ = a.br.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := a.br.Write(b); err != nil {
			a.br.Close()
			for range a.out {
			}
			return
		}
	}
}

// list reads the bridge's answer to 'L': a WORDS line for each locale and LISTED, or, from a bridge
// from before locales, one WORDS line of words alone.
func (a *addon) list(lines <-chan string) error {
	a.order, a.words, a.legacy = nil, map[string][]string{}, false
	timeout := time.After(10 * time.Second)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				return errors.New("the bridge closed the connection")
			}
			f := strings.Fields(l)
			switch {
			case len(f) >= 1 && f[0] == "LISTED":
				return nil
			case len(f) >= 2 && f[0] == "WORDS" && localeTag.MatchString(f[1]):
				a.order = append(a.order, f[1])
				a.words[f[1]] = f[2:]
			case len(f) >= 1 && f[0] == "WORDS" && len(a.order) == 0:
				slog.Warn("techo5-aww: the bridge is from before languages (update aww-bridge): its own only")
				a.legacy = true
				if len(f) > 1 {
					a.order = []string{""}
					a.words[""] = f[1:]
				}
				return nil
			default:
				return fmt.Errorf("the bridge answered %q", l)
			}
		case <-timeout:
			return errors.New("the bridge did not answer")
		}
	}
}

// useLocale uses the model sets of the locale chosen in the settings ("" for the automatic choice) or
// the one TECHO5's screen language picks: it registers that locale's words with its language, takes
// back the words it has no model for, and listens again for the chosen ones.
func (a *addon) useLocale(chosen string) error {
	loc, why := a.order[0], "the bridge's own"
	if !a.legacy {
		loc, why = pickLocale(chosen, a.c.Hello.Device.Language, a.order[0], a.order)
	}
	words := a.words[loc]
	lang := language(loc)
	if lang == "" {
		lang = "en"
	}
	slog.Info("techo5-aww: model sets", "locale", loc, "why", why, "words", words)
	a.mu.Lock()
	same := a.registered && loc == a.locale
	a.mu.Unlock()
	if same {
		return nil // registered for it already: wake.register's allowance is small
	}
	var st api.WakeStatus
	if err := a.c.Call("wake.status", struct{}{}, &st); err != nil {
		return fmt.Errorf("wake.status: %w", err)
	}
	for _, w := range st.Words {
		if !slices.Contains(words, w.ID) {
			if err := a.c.Call("wake.unregister", api.WakeID{ID: w.ID}, nil); err != nil && api.CodeOf(err) != "not_found" {
				return fmt.Errorf("unregistering %s: %w", w.ID, err)
			}
			slog.Info("techo5-aww: wake word taken back: no model for it", "id", w.ID, "locale", loc)
		}
	}
	for _, w := range bridge.Words {
		if !slices.Contains(words, w.ID) {
			continue
		}
		var got api.WakeWord
		if err := a.c.Call("wake.register", api.WakeRegister{ID: w.ID, Phrase: w.Phrase, Languages: []string{lang}}, &got); err != nil {
			return fmt.Errorf("registering %s: %w", w.ID, err)
		}
		slog.Info("techo5-aww: wake word registered", "id", got.WakeWordID, "phrase", got.Phrase, "language", lang, "slot", got.Slot)
	}
	a.mu.Lock()
	changed := loc != a.locale
	a.locale, a.registered = loc, true
	active := slices.Clone(a.active)
	a.mu.Unlock()
	if changed && !a.legacy {
		a.out <- append([]byte{bridge.MsgLocale, byte(len(loc))}, loc...)
	}
	a.listen(active, changed)
	return nil
}

// apply listens for the words chosen now: room audio flows only while one is.
func (a *addon) apply(ids []string) { a.listen(ids, false) }

// listen tells the bridge the words to listen for, those of the chosen ones it has a model for in the
// locale in use, when they changed or again is set (a new locale).
func (a *addon) listen(chosen []string, again bool) {
	a.mu.Lock()
	have := a.words[a.locale]
	a.mu.Unlock()
	var ids []string
	for _, id := range chosen {
		if slices.Contains(have, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	a.mu.Lock()
	same := slices.Equal(ids, a.active)
	a.active = ids
	a.mu.Unlock()
	if same && !again {
		return
	}
	slog.Info("techo5-aww: words chosen", "words", ids)
	list := strings.Join(ids, ",")
	a.mu.Lock()
	a.frames = 0
	a.out <- append([]byte{bridge.MsgWords, byte(len(list))}, list...)
	a.mu.Unlock()
	if len(ids) == 0 {
		a.stopMic()
		return
	}
	a.startMic()
}

func (a *addon) startMic() {
	a.mu.Lock()
	running := a.mic != nil
	a.mu.Unlock()
	if running {
		return
	}
	var st api.MicState
	if err := a.c.Call("mic.start", nil, &st); err != nil {
		slog.Error("techo5-aww: mic.start", "err", err)
		return
	}
	m, err := api.DialMic(a.micPath)
	if err != nil {
		slog.Error("techo5-aww: mic.sock", "err", err)
		return
	}
	a.mu.Lock()
	a.mic = m
	a.mu.Unlock()
	slog.Info("techo5-aww: listening", "flowing", st.Flowing, "reason", st.Reason)
	go a.readMic(m)
}

func (a *addon) stopMic() {
	a.mu.Lock()
	m := a.mic
	a.mic = nil
	a.mu.Unlock()
	if m == nil {
		return
	}
	m.Close()
	_ = a.c.Call("mic.stop", nil, nil)
	slog.Info("techo5-aww: not listening")
}

func (a *addon) readMic(m *api.MicReader) {
	var f api.Frame
	for {
		if err := m.Read(&f); err != nil {
			return
		}
		pkt := make([]byte, 1, 1+bridge.FrameBytes)
		pkt[0] = bridge.MsgAudio
		for _, s := range f.Samples {
			pkt = binary.LittleEndian.AppendUint16(pkt, uint16(s))
		}
		var props byte
		if f.Flags&api.FlagSpeaker != 0 {
			props |= bridge.PropSpeaker
		}
		a.mu.Lock()
		if a.mic != m {
			a.mu.Unlock()
			return
		}
		if props != a.props {
			select {
			case a.out <- []byte{bridge.MsgProps, props}:
				a.props = props
			default:
			}
		}
		// A frame is counted only once it is on its way: the bridge's count and ours stay the same.
		select {
		case a.out <- pkt:
			a.seqs[a.frames%seqRing] = f.Seq
			a.frames++
		default:
			a.dropped++
			if a.dropped == 1 || a.dropped%500 == 0 {
				slog.Warn("techo5-aww: the bridge is behind: audio dropped", "frames", a.dropped)
			}
		}
		a.mu.Unlock()
	}
}

// at turns a sample of the bridge's stream into a mic.sock frame and the sample within it.
func (a *addon) at(sample uint64) (uint64, int, bool) {
	frame, off := sample/api.FrameSamples, int(sample%api.FrameSamples)
	if off == 0 && frame > 0 {
		frame, off = frame-1, api.FrameSamples
	}
	if frame >= a.frames || a.frames-frame > seqRing {
		return 0, 0, false
	}
	return a.seqs[frame%seqRing], off, true
}

func (a *addon) bridgeSaid(l string) {
	f := strings.Fields(l)
	switch {
	case len(f) == 5 && f[0] == "WAKE":
		begin, _ := strconv.ParseUint(f[2], 10, 64)
		req, _ := strconv.ParseUint(f[4], 10, 64)
		a.mu.Lock()
		seq, off, ok := a.at(req)
		sseq, soff, sok := a.at(begin)
		a.mu.Unlock()
		if !ok {
			slog.Warn("techo5-aww: a wake no longer in the frames remembered", "id", f[1])
			return
		}
		r := api.WakeReport{ID: f[1], Seq: seq, Offset: &off, Score: 1}
		// TECHO5 takes a start only strictly before the end and at most 2 s before it (seq numbers
		// counted as TECHO5 counts them); any other start is left out rather than the wake refused.
		if span := int64(seq-sseq)*api.FrameSamples + int64(off-soff); sok && sseq <= seq && span > 0 && span <= maxWordSamples {
			r.StartSeq, r.StartOffset = sseq, &soff
		}
		var got api.WakeAccepted
		if err := a.c.Call("wake.report", r, &got); err != nil {
			slog.Warn("techo5-aww: the wake was not taken", "id", f[1], "err", err)
			return
		}
		slog.Info("techo5-aww: wake", "id", f[1], "slot", got.Slot)
	case len(f) == 3 && f[0] == "STOP":
		end, _ := strconv.ParseUint(f[2], 10, 64)
		a.mu.Lock()
		seq, off, ok := a.at(end)
		a.mu.Unlock()
		if !ok {
			slog.Warn("techo5-aww: a stop no longer in the frames remembered", "id", f[1])
			return
		}
		// TECHO5 takes it only after a wake of this word it took, while something sounds; otherwise
		// it is refused and "stop ..." stays part of the request.
		if err := a.c.Call("wake.report", api.WakeReport{ID: f[1], Seq: seq, Offset: &off, Score: 1, Stop: true}, nil); err != nil {
			slog.Info("techo5-aww: the stop was not taken", "id", f[1], "err", err)
			return
		}
		slog.Info("techo5-aww: stop", "id", f[1])
	case len(f) >= 1 && f[0] == "READY":
		slog.Info("techo5-aww: Amazon's engine is listening", "id", strings.Join(f[1:], " "))
	case len(f) >= 1 && f[0] == "ERR":
		slog.Error("techo5-aww: the bridge", "said", strings.Join(f[1:], " "))
	}
}
