// Package api is a small client for TECHO5's add-on API (docs/addon-api.md): the framed JSON
// requests on api.sock, the events it sends, and the room audio frames on mic.sock (mic1). Only what
// this add-on uses is here: hello, settings, mic.start / mic.stop and wake1 (docs/addon-wake-plan.md).
package api

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

// MaxMessage is the largest message either side sends.
const MaxMessage = 64 << 10

// Room audio framing on mic.sock.
const (
	FrameSamples  = 320 // 20 ms at 16 kHz
	headerSize    = 12  // seq uint64, flags uint16, samples uint16, big-endian
	packetSize    = headerSize + 2*FrameSamples
	FlagSpeaker   = 1 << 0 // the device's speaker plays
	FlagVoiceTurn = 1 << 1 // a voice turn is on
)

// Error is a refusal from the daemon.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// CodeOf is a refusal's code, "" for any other error.
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Event is a message the daemon sends unasked.
type Event struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

type message struct {
	ID     uint64          `json:"id,omitempty"`
	Op     string          `json:"op,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	OK     bool            `json:"ok,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
	Event  string          `json:"event,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// Client is one connection to api.sock.
type Client struct {
	conn    net.Conn
	wmu     sync.Mutex
	mu      sync.Mutex
	next    uint64
	pending map[uint64]chan message
	events  chan Event
	err     error
	done    chan struct{}

	// Hello is hello's answer.
	Hello Hello
}

// Hello is hello's answer: what this add-on needs of it.
type Hello struct {
	Device struct {
		// Language is the screen's, as a BCP 47 tag ("en", "es").
		Language string `json:"language"`
		Version  string `json:"version,omitempty"`
	} `json:"device"`
	// Settings are the add-on's saved settings.
	Settings map[string]any `json:"settings,omitempty"`
}

// SettingsEvent is what a settings event carries: the settings the owner saved.
type SettingsEvent struct {
	Values map[string]any `json:"values"`
}

// Dial connects to the API socket and says hello.
func Dial(path string) (*Client, error) {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	c := &Client{conn: conn, pending: map[uint64]chan message{}, events: make(chan Event, 64), done: make(chan struct{})}
	go c.read()
	if err := c.Call("hello", map[string]int{"api": 1}, &c.Hello); err != nil {
		conn.Close()
		return nil, fmt.Errorf("hello: %w", err)
	}
	return c, nil
}

// Events are the daemon's events; the channel closes with the connection.
func (c *Client) Events() <-chan Event { return c.events }

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close ends the connection.
func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) read() {
	defer close(c.done)
	defer close(c.events)
	var hdr [4]byte
	for {
		if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
			c.fail(err)
			return
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n == 0 || n > MaxMessage {
			c.fail(fmt.Errorf("api: a message of %d bytes", n))
			return
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(c.conn, buf); err != nil {
			c.fail(err)
			return
		}
		var m message
		if err := json.Unmarshal(buf, &m); err != nil {
			continue
		}
		if m.Event != "" {
			select {
			case c.events <- Event{Event: m.Event, Data: m.Data}:
			default: // a reader that fell behind loses events, never the connection
			}
			continue
		}
		c.mu.Lock()
		ch := c.pending[m.ID]
		delete(c.pending, m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	c.err = err
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
	c.conn.Close()
}

// Call sends a request and decodes its result into result (nil to drop it).
func (c *Client) Call(op string, args, result any) error {
	var raw json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}
		raw = b
	}
	ch := make(chan message, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.next++
	id := c.next
	c.pending[id] = ch
	c.mu.Unlock()

	b, err := json.Marshal(message{ID: id, Op: op, Args: raw})
	if err != nil {
		return err
	}
	frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(b)), uint32(len(b)))
	frame = append(frame, b...)
	c.wmu.Lock()
	_, err = c.conn.Write(frame)
	c.wmu.Unlock()
	if err != nil {
		return err
	}
	m, ok := <-ch
	if !ok {
		return fmt.Errorf("api: the connection closed during %s", op)
	}
	if m.Error != nil {
		return m.Error
	}
	if result != nil && len(m.Result) > 0 {
		return json.Unmarshal(m.Result, result)
	}
	return nil
}

// MicState is mic.start's, mic.stop's and mic.state's.
type MicState struct {
	Flowing bool   `json:"flowing"`
	Reason  string `json:"reason"`
}

// Frame is one 20 ms frame of room audio.
type Frame struct {
	Seq     uint64
	Flags   uint16
	Samples []int16
}

// MicReader reads frames from mic.sock.
type MicReader struct {
	conn net.Conn
	buf  [packetSize]byte
}

// DialMic connects to mic.sock.
func DialMic(path string) (*MicReader, error) {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	return &MicReader{conn: conn}, nil
}

// Read reads the next frame into f, reusing its samples.
func (m *MicReader) Read(f *Frame) error {
	if _, err := io.ReadFull(m.conn, m.buf[:]); err != nil {
		return err
	}
	f.Seq = binary.BigEndian.Uint64(m.buf[0:])
	f.Flags = binary.BigEndian.Uint16(m.buf[8:])
	if n := binary.BigEndian.Uint16(m.buf[10:]); n != FrameSamples {
		return fmt.Errorf("mic: a frame of %d samples", n)
	}
	if cap(f.Samples) < FrameSamples {
		f.Samples = make([]int16, FrameSamples)
	}
	f.Samples = f.Samples[:FrameSamples]
	for i := range FrameSamples {
		f.Samples[i] = int16(binary.LittleEndian.Uint16(m.buf[headerSize+2*i:]))
	}
	return nil
}

// Close closes mic.sock.
func (m *MicReader) Close() error { return m.conn.Close() }

// WakeRegister is wake.register's arguments.
type WakeRegister struct {
	ID        string   `json:"id"`
	Phrase    string   `json:"phrase"`
	Languages []string `json:"languages,omitempty"`
	Tail      bool     `json:"tail,omitempty"`
}

// WakeID is wake.unregister's arguments.
type WakeID struct {
	ID string `json:"id"`
}

// WakeStatus is wake.status's answer: the words this add-on registered.
type WakeStatus struct {
	Words []WakeWord `json:"words"`
}

// WakeWord is wake.register's answer.
type WakeWord struct {
	ID         string `json:"id"`
	WakeWordID string `json:"wake_word_id"`
	Phrase     string `json:"phrase"`
	Active     bool   `json:"active"`
	Slot       int    `json:"slot,omitempty"`
}

// WakeReport is wake.report's arguments.
type WakeReport struct {
	ID          string  `json:"id"`
	Seq         uint64  `json:"seq"`
	Offset      *int    `json:"offset,omitempty"`
	StartSeq    uint64  `json:"start_seq,omitempty"`
	StartOffset *int    `json:"start_offset,omitempty"`
	Score       float64 `json:"score"`
	Cutoff      float64 `json:"cutoff,omitempty"`
	Stop        bool    `json:"stop,omitempty"` // "stop" heard right after a wake of this word (TECHO5 v1.6.74)
}

// WakeAccepted is wake.report's answer.
type WakeAccepted struct {
	Accepted bool `json:"accepted"`
	Slot     int  `json:"slot"`
}

// WakeActive is what a wake.active event carries.
type WakeActive struct {
	Words []struct {
		ID   string `json:"id"`
		Slot int    `json:"slot"`
	} `json:"words"`
}
