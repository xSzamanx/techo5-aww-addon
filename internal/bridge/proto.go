// Package bridge is the local protocol between the unprivileged add-on (cmd/techo5-aww) and the
// root bridge (cmd/aww-bridge) that runs Amazon's engine in the firmware chroot.
//
// The add-on sends messages, each a type byte and its payload:
//
//	'L'                      list the words whose models are in the chroot
//	'W' n words              listen for these words from now on (n bytes of comma-separated ids; n < 256);
//	                         the stream's sample count starts again at 0
//	'A' 640 bytes            one 20 ms frame of 16 kHz mono S16_LE audio
//	'P' flags                what the device plays (bit 0: its speaker)
//
// The bridge answers with lines:
//
//	WORDS <id> ...                        the words it has models for
//	READY <id>                            a word's engine is listening
//	WAKE <id> <begin> <end> <request>     a word heard: where it began and ended, and where the request
//	                                      after it starts, in samples of the stream since the last 'W'
//	STOP <id> <end>                       "stop" heard right after that word's last WAKE ("Alexa, stop"),
//	                                      ending at end; at most one per WAKE, always after it
//	ERR <text>
package bridge

// Message types.
const (
	MsgList  = 'L'
	MsgWords = 'W'
	MsgAudio = 'A'
	MsgProps = 'P'
)

// FrameBytes is one frame of audio.
const FrameBytes = 640

// PropSpeaker is set while the device's speaker plays.
const PropSpeaker = 1

// Socket is where the bridge listens.
const Socket = "/run/techo5-aww/bridge.sock"

// Words are the firmware wake words: the add-on's id for each, the folder of its model set, and its phrase.
var Words = []struct{ ID, Dir, Phrase string }{
	{"alexa", "ALEXA", "Alexa"},
	{"echo", "ECHO", "Echo"},
	{"computer", "COMPUTER", "Computer"},
	{"amazon", "AMAZON", "Amazon"},
}
