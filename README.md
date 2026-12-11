# techo5-aww-addon

A [TECHO5](https://github.com/HuskerMinion/techo5) add-on that gives an Echo running TECHO5 Linux
Amazon's own wake words — **Alexa**, **Echo**, **Computer** and **Amazon** — heard by the Echo's own
engine (Pryon, from the device's Fire OS firmware), through TECHO5's add-on wake words
(`wake1`, [docs/addon-wake-plan.md](https://github.com/HuskerMinion/techo5/blob/main/docs/addon-wake-plan.md)).

It follows technolexa's add-on approach, proposed in
[HuskerMinion/techo5#866](https://github.com/HuskerMinion/techo5/issues/866): Amazon's engine lives
entirely outside TECHO5, TECHO5 gets only a general interface for wake words from add-ons, with nothing
Amazon-specific in it, and a helper that needs root hands its wakes to the part of the add-on that runs
as the add-on's user. The engine side is technolexa's
([abort-retry-ignore/techo5](https://github.com/abort-retry-ignore/techo5) `amazon-wake-words`:
`tools/pryon/pryon_stream` and its alignment).

> **Status: experimental, not installable from a catalog yet.** `wake1` is upstream TECHO5's plan
> ([docs/addon-wake-plan.md](https://github.com/HuskerMinion/techo5/blob/main/docs/addon-wake-plan.md)),
> not yet in its releases. Until it is, [`patches/0001-addons-wake-words-from-add-ons-wake1.patch`](patches/)
> is an implementation of that plan to test with: it applies on top of upstream `main` with technolexa's
> `amazon-wake-words` commits (it uses their `speechFrom`), and a TECHO5 build with it is needed.

## How it works

```
 TECHO5 (echod)                 techo5-aww (add-on, own uid)          aww-bridge (root)
 ───────────────                ────────────────────────────          ─────────────────
 mic.sock (mic1)  ── frames ──▶  passes audio on              ──▶     pryon_stream in the
                                                                      firmware chroot,
 wake selects  ◀── wake.register                                      one per chosen word
 turn opens    ◀── wake.report (seq, offset) ◀── WAKE <where> ◀──     (Amazon's engine)
```

- **techo5-aww** is the add-on TECHO5 installs and runs as its own unprivileged user. It registers
  the words the bridge has models for (they appear in Home Assistant's *Wake word* selects as
  *Alexa (Amazon wake words)* and so on). Only while one of them is chosen does it take room audio
  (`mic1`) and pass it to the bridge; each word heard is reported back by the `mic.sock` frame where
  the request after it starts, and TECHO5 opens the turn from its own audio buffer.
- **aww-bridge** runs as root outside TECHO5's add-on API, because Amazon's engine is a bionic
  library that only runs in a chroot of the firmware's `/system`, and TECHO5 never gives an add-on
  root. For each word it runs technolexa's helper (`tools/pryon/pryon_stream`) in `/data/amzn-test`,
  only lets add-on users (uid 30000–30999) connect, and writes nothing but a small log.

No audio leaves the device, and none is kept.

## Install

Needs an Echo on a TECHO5 build with `wake1` (see *Status*), and the firmware chroot technolexa's
TECHO5 Linux work uses for Amazon's engine: `/data/amzn-test` with `/pryon_stream`, the firmware's
`/system`, and `/proc`, `/sys`, `/dev` bound in.

1. **The bridge** (once, over SSH, as root). Use `aww-bridge-arm` from the
   [latest release](https://github.com/xSzamanx/techo5-aww-addon/releases/latest) for every current
   Echo (TECHO5 runs 32-bit ARM userland):

   ```sh
   mkdir -p /data/techo5-aww-bridge && cd /data/techo5-aww-bridge
   # copy aww-bridge-arm here as aww-bridge, and aww-bridge.sh beside it
   chmod 755 aww-bridge aww-bridge.sh
   ```

   Then in `/data/techo5-linux/rc.local`, right after the lines that bind `/proc`, `/sys` and `/dev`
   into `/data/amzn-test`, add:

   ```sh
   /data/techo5-aww-bridge/aww-bridge.sh &
   ```

   and reboot (or start it once by hand). `touch /data/techo5-aww-bridge/disabled` turns it off.

2. **The add-on**: from a catalog that lists it (its release publishes `catalog-entry.json`, the
   entry with every file pinned), on the device's setup page: *Add-ons* → *Amazon wake words* →
   *Install*. The consent screen lists *Hears the room…* (`mic.listen`) and *Adds wake words…* (`wake.detect`).

3. In Home Assistant, choose *Alexa (Amazon wake words)* as the device's *Wake word 1* (or 2).
   The built-in *Stop* word keeps working.

## Limits

- Only the word's own keyword wakes; "Alexa, stop" over music is left to TECHO5's own *Stop* word.
- Home Assistant's sensitivity sliders do not apply to add-on words.
- Without an aligner model in the chroot (`/wakealign/<word>-en-US.wa`), the request starts 100 ms
  before the end Amazon's engine reports, as in technolexa's builds.

## Build

```sh
go test ./...
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -o techo5-aww ./cmd/techo5-aww
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -o aww-bridge ./cmd/aww-bridge
```

A `v*` tag builds a release (`.github/workflows/release.yml`) with both programs for arm and arm64,
`addon.json`, and `catalog-entry.json`, the add-on's catalog entry with every file pinned.

## Credits

The add-on approach, Amazon's engine integration, `pryon_stream` and the request alignment are
technolexa's. The `wake1` interface follows HuskerMinion's plan for add-on wake words.

---

**PL:** Dodatek TECHO5, który daje Echo słowa wybudzające Amazona (Alexa, Echo, Computer, Amazon)
rozpoznawane przez oryginalny silnik Echo, przez ogólny interfejs `wake1` (podejście addonowe technolexy z #866, plan autora TECHO5; do czasu wydania go przez autora: łatka w `patches/`). Instalacja:
most (`aww-bridge`) przez SSH i `rc.local`, dodatek ze strony konfiguracji urządzenia, potem wybór
słowa w Home Assistant.
