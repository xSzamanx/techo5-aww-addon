// Command aww-bridge runs Amazon's wake word engine for the techo5-aww add-on.
//
// The engine is the Echo's own firmware library (bionic, for Fire OS), which only runs inside a
// chroot of the firmware's /system, and making a chroot takes root. TECHO5 never gives an add-on
// root, so this bridge runs as root outside TECHO5's add-on API (started from rc.local), and the
// add-on, running as its own unprivileged user, talks to it over a local socket (internal/bridge).
// For each word the add-on asks for it runs technolexa's helper, tools/pryon/pryon_stream, in the
// chroot, feeds it the room audio the add-on sends, and answers where each word ended and where the
// request after it starts (the helper's aligner, -a, where its model is in the chroot). A "stop" the
// word's set spots right after it ("Alexa, stop") is passed on too, after that word's wake.
//
// The chroot is /data/aww-engine, or /data/amzn-test where only that one is there (technolexa's builds).
// Only add-on users (uid 30000-30999) may connect. Nothing is written to disk.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xSzamanx/techo5-aww-addon/internal/bridge"
)

const (
	rate        = 16000
	fallback    = rate / 10         // with no alignment, the request starts 100 ms before Amazon's end
	alignAfter  = rate / 2          // the aligner's window ends half a second past Amazon's end
	late        = alignAfter + rate // its answer is waited for until 1 s past that
	helperQueue = 100               // frames waiting for a helper (2 s); more are dropped and counted
	accept      = 2
	again       = 10 * time.Second   // a helper that ended is started again at most this often
	engineRoot  = "/data/aww-engine" // the firmware chroot, unless -root names another
	oldRoot     = "/data/amzn-test"  // where technolexa's builds keep it, taken while engineRoot is not there
	stopWord    = "STOP"             // the keyword a set spots right after its word ("Alexa, stop")
	stopAfter   = 2 * rate           // a stop is passed on only if it ends within 2 s of its word's end
)

var (
	root      = flag.String("root", engineRoot, "the firmware chroot (without -root, "+oldRoot+" while "+engineRoot+" is not there)")
	socket    = flag.String("socket", bridge.Socket, "where to listen")
	locale    = flag.String("locale", "en-US", "the model sets' locale")
	helperBin = flag.String("helper", "/pryon_stream", "the helper, inside the chroot")
	alignDir  = flag.String("align", "/wakealign", "the aligner models, inside the chroot")
	firstUID  = flag.Uint("uid-from", 30000, "the lowest uid allowed to connect")
	lastUID   = flag.Uint("uid-to", 30999, "the highest uid allowed to connect")
)

func main() {
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	*root = chooseRoot(*root, flagSet("root"), dirExists)
	if err := os.MkdirAll(filepath.Dir(*socket), 0o755); err != nil {
		fail(err)
	}
	_ = os.Remove(*socket)
	ln, err := net.Listen("unix", *socket)
	if err != nil {
		fail(err)
	}
	// Anyone may connect; who did is checked on each connection (peerUID).
	if err := os.Chmod(*socket, 0o666); err != nil {
		fail(err)
	}
	slog.Info("aww-bridge listening", "socket", *socket, "root", *root, "words", strings.Join(available(), " "))
	for {
		c, err := ln.Accept()
		if err != nil {
			fail(err)
		}
		uid, err := peerUID(c)
		if err != nil || uid < uint32(*firstUID) || uid > uint32(*lastUID) {
			slog.Warn("aww-bridge: refused a connection", "uid", uid, "err", err)
			c.Close()
			continue
		}
		go (&session{conn: c, uid: uid, helpers: map[string]*helper{}}).run()
	}
}

// chooseRoot is the chroot to use: the one -root names, else engineRoot, else oldRoot where only that
// one is there (a device set up for technolexa's builds).
func chooseRoot(root string, named bool, exists func(string) bool) string {
	if named || exists(root) || !exists(oldRoot) {
		return root
	}
	slog.Info("aww-bridge: the firmware chroot is in its old folder", "root", oldRoot, "new", engineRoot)
	return oldRoot
}

func flagSet(name string) bool {
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func fail(err error) {
	slog.Error("aww-bridge", "err", err)
	os.Exit(1)
}

func manifest(dir string) string {
	return path.Join("/system/local/models/keyword", *locale, dir, "pryon.manifest")
}

// available are the words whose model sets are in the chroot.
func available() []string {
	var out []string
	for _, w := range bridge.Words {
		if fi, err := os.Stat(filepath.Join(*root, manifest(w.Dir))); err == nil && fi.Mode().IsRegular() {
			out = append(out, w.ID)
		}
	}
	return out
}

// session is one add-on connection.
type session struct {
	conn    net.Conn
	uid     uint32
	wmu     sync.Mutex
	helpers map[string]*helper // only the reading goroutine changes it
	count   atomic.Uint64      // samples of the stream since the last 'W'
	props   byte
}

func (s *session) send(format string, a ...any) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintf(s.conn, format+"\n", a...)
}

func (s *session) run() {
	slog.Info("aww-bridge: add-on connected", "uid", s.uid)
	defer func() {
		s.stopAll()
		s.conn.Close()
		slog.Info("aww-bridge: add-on gone", "uid", s.uid)
	}()
	r := bufio.NewReaderSize(s.conn, 4096)
	frame := make([]byte, bridge.FrameBytes)
	for {
		t, err := r.ReadByte()
		if err != nil {
			return
		}
		switch t {
		case bridge.MsgList:
			s.send("WORDS %s", strings.Join(available(), " "))
		case bridge.MsgWords:
			n, err := r.ReadByte()
			if err != nil {
				return
			}
			buf := make([]byte, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				return
			}
			s.listen(strings.Split(string(buf), ","))
		case bridge.MsgAudio:
			if _, err := io.ReadFull(r, frame); err != nil {
				return
			}
			count := s.count.Add(bridge.FrameBytes / 2)
			for _, h := range s.helpers {
				h.feed(frame, count)
			}
		case bridge.MsgProps:
			p, err := r.ReadByte()
			if err != nil {
				return
			}
			if p != s.props {
				s.props = p
				for _, h := range s.helpers {
					h.tell(p)
				}
			}
		default:
			s.send("ERR unknown message %q", t)
			return
		}
	}
}

// listen runs a helper for each word, and none for any other.
func (s *session) listen(ids []string) {
	s.stopAll()
	s.count.Store(0)
	have := available()
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		var dir string
		for _, w := range bridge.Words {
			if w.ID == id {
				dir = w.Dir
			}
		}
		if dir == "" || !contains(have, id) {
			s.send("ERR no model for %s", id)
			continue
		}
		h := &helper{s: s, id: id, keyword: dir, manifest: manifest(dir), align: alignArgs(id)}
		if err := h.start(0); err != nil {
			s.send("ERR %s: %v", id, err)
			continue
		}
		s.helpers[id] = h
	}
	slog.Info("aww-bridge: listening for", "words", ids)
}

func (s *session) stopAll() {
	for id, h := range s.helpers {
		h.stop()
		delete(s.helpers, id)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// alignArgs are the helper's aligner arguments for a word, none where its model is not in the chroot.
func alignArgs(id string) []string {
	wa := path.Join(*alignDir, id+"-"+*locale+".wa")
	if _, err := os.Stat(filepath.Join(*root, wa)); err != nil {
		return nil
	}
	return []string{"-a", wa, "-s", strings.TrimSuffix(wa, ".wa") + ".adapt"}
}

// helper is one word's pryon_stream.
type helper struct {
	s                     *session
	id, keyword, manifest string
	align                 []string

	cmd     *exec.Cmd
	ctl     *os.File
	frames  chan []byte
	base    uint64 // the stream's count when the helper started: its sample 0
	dropped atomic.Uint64
	ended   atomic.Bool
	started time.Time

	mu       sync.Mutex
	pending  *[2]uint64 // an accept's begin and end on the helper's count, waiting for its alignment
	lastEnd  uint64     // the last accept's end on the helper's count, while a stop may follow it
	stopOpen bool       // a stop may still follow the last accept (one per accept)
	stopWait *uint64    // a stop's end on the helper's count, waiting for its word's wake to be sent
}

func (h *helper) start(base uint64) error {
	args := []string{*root, *helperBin, "-m", h.manifest, "-c", "3"}
	cmd := exec.Command("/usr/sbin/chroot", append(args, h.align...)...)
	cmd.Env = []string{"LD_LIBRARY_PATH=/system/lib:/vendor/lib", "ANDROID_ROOT=/system", "ANDROID_DATA=/data", "PATH=/system/bin"}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.ExtraFiles = []*os.File{r}
	in, err := cmd.StdinPipe()
	if err != nil {
		r.Close()
		w.Close()
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		r.Close()
		w.Close()
		return err
	}
	errp, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return err
	}
	r.Close()
	h.cmd, h.ctl, h.frames, h.base, h.started = cmd, w, make(chan []byte, helperQueue), base, time.Now()
	h.dropped.Store(0)
	h.ended.Store(false)
	h.mu.Lock()
	h.pending, h.stopOpen, h.stopWait = nil, false, nil
	h.mu.Unlock()
	h.tell(h.s.props)
	go h.write(in, h.frames)
	go h.read(out)
	go func() {
		sc := bufio.NewScanner(errp)
		for sc.Scan() {
			if t := sc.Text(); !strings.Contains(t, "DT_FLAGS") && !strings.Contains(t, "tzdata") {
				slog.Warn("pryon_stream", "id", h.id, "said", t)
			}
		}
	}()
	go func() {
		err := cmd.Wait()
		h.ended.Store(true)
		slog.Warn("pryon_stream ended", "id", h.id, "err", fmt.Sprint(err))
	}()
	slog.Info("pryon_stream started", "id", h.id, "aligned", len(h.align) > 0)
	return nil
}

func (h *helper) stop() {
	if h.frames != nil {
		close(h.frames)
		h.frames = nil
	}
	if h.ctl != nil {
		h.ctl.Close()
		h.ctl = nil
	}
	if h.cmd != nil && h.cmd.Process != nil && !h.ended.Load() {
		_ = h.cmd.Process.Kill()
	}
}

// feed queues a frame; count is the stream's count after it. A helper that ended is started again,
// at most every again; a report waiting too long for its alignment goes without one.
func (h *helper) feed(frame []byte, count uint64) {
	if h.ended.Load() {
		if time.Since(h.started) >= again {
			h.stop()
			if err := h.start(count); err != nil {
				slog.Error("pryon_stream could not start again", "id", h.id, "err", err)
				h.started = time.Now()
			}
		}
		return
	}
	select {
	case h.frames <- append([]byte(nil), frame...):
	default:
		if h.dropped.Add(uint64(len(frame)/2)) == uint64(len(frame)/2) {
			slog.Warn("pryon_stream is behind: audio dropped", "id", h.id)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.pending; p != nil && count >= h.base+p[1]+h.dropped.Load()+late {
		h.pending = nil
		h.report(p[0], p[1], -1, "the aligner took over a second")
	}
}

func (h *helper) write(in io.WriteCloser, frames <-chan []byte) {
	defer in.Close()
	for f := range frames {
		if _, err := in.Write(f); err != nil {
			for range frames {
			}
			return
		}
	}
}

func (h *helper) read(out io.Reader) {
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		switch {
		case len(f) == 5 && f[0] == "KW":
			kind, _ := strconv.Atoi(f[2])
			begin, _ := strconv.ParseUint(f[3], 10, 64)
			end, _ := strconv.ParseUint(f[4], 10, 64)
			if kind != accept {
				continue
			}
			// A set reports other keywords too: en-US ALEXA spots STOP after its word, passed on as a
			// stop of that word's wake; any other is not a wake.
			if strings.EqualFold(f[1], stopWord) && !strings.EqualFold(h.keyword, stopWord) {
				h.stop1(end)
				continue
			}
			if !strings.EqualFold(f[1], h.keyword) {
				slog.Info("another keyword of the set, not a wake", "id", h.id, "keyword", f[1])
				continue
			}
			slog.Info("accept", "id", h.id, "word_ms", (end-begin)*1000/rate)
			h.mu.Lock()
			h.lastEnd, h.stopOpen, h.stopWait = end, true, nil
			if len(h.align) == 0 {
				h.report(begin, end, -1, "no aligner for this word")
			} else if h.pending == nil {
				h.pending = &[2]uint64{begin, end}
			}
			h.mu.Unlock()
		case len(f) == 5 && f[0] == "AL":
			end, _ := strconv.ParseUint(f[1], 10, 64)
			at, _ := strconv.ParseInt(f[2], 10, 64)
			h.mu.Lock()
			p := h.pending
			if p == nil || p[1] != end {
				h.mu.Unlock()
				continue
			}
			h.pending = nil
			h.report(p[0], p[1], at, "nothing aligned near Amazon's end")
			h.mu.Unlock()
		case len(f) > 0 && f[0] == "READY":
			slog.Info("pryon_stream ready", "id", h.id, "after_ms", time.Since(h.started).Milliseconds())
			h.s.send("READY %s", h.id)
		case len(f) > 0 && f[0] == "RESTART":
			slog.Warn("Amazon's engine ended its decoder; the helper made it again", "id", h.id, "said", strings.Join(f[1:], " "))
		}
	}
}

// stop1 passes on a "stop" the set spotted, ending at end (the helper's count): only once after an
// accept of the word, ending after it and within stopAfter, and never before that accept's wake is
// sent, so the add-on reports the wake to TECHO5 first.
func (h *helper) stop1(end uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.stopOpen || end <= h.lastEnd || end-h.lastEnd > stopAfter {
		slog.Info("a stop not right after a wake, not passed on", "id", h.id)
		return
	}
	h.stopOpen = false
	if h.pending != nil {
		h.stopWait = &end
		return
	}
	h.sendStop(end)
}

// sendStop says a stop heard after the word's wake, ending at end (the helper's count), on the
// stream's count. h.mu is held.
func (h *helper) sendStop(end uint64) {
	slog.Info("stop after the word", "id", h.id)
	h.s.send("STOP %s %d", h.id, h.base+h.dropped.Load()+end)
}

// report says a word heard, on the stream's count: where it began and ended, and where its request
// starts, at (the helper's count) or, without one (-1), fallback before Amazon's end. A stop that
// waited for this wake follows it. h.mu is held.
func (h *helper) report(begin, end uint64, at int64, why string) {
	off := h.base + h.dropped.Load()
	req := int64(off+end) - fallback
	if at >= 0 {
		req = int64(off) + at
	} else {
		slog.Info("the request starts just before Amazon's end", "id", h.id, "why", why)
	}
	h.s.send("WAKE %s %d %d %d", h.id, off+begin, off+end, max(req, 0))
	if w := h.stopWait; w != nil {
		h.stopWait = nil
		h.sendStop(*w)
	}
}

// tell gives the helper what plays, as the engine's client properties name it.
func (h *helper) tell(p byte) {
	if h.ctl == nil {
		return
	}
	music := 0
	if p&bridge.PropSpeaker != 0 {
		music = 1
	}
	fmt.Fprintf(h.ctl, "AudioPlayerState=%d\naudio_playback=%d\nAlarmState=0\n", music, music)
}
