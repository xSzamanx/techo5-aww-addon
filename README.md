# techo5-aww-addon

A [TECHO5](https://github.com/HuskerMinion/techo5) add-on that gives an Echo running TECHO5 Linux
Amazon's own wake words — **Alexa**, **Echo**, **Computer** and **Amazon** — heard by the Echo's own
engine (Pryon, from the device's Fire OS firmware), through TECHO5's add-on wake words
(`wake1`, [docs/addon-wake-plan.md](https://github.com/HuskerMinion/techo5/blob/main/docs/addon-wake-plan.md)).

It is technolexa's Amazon wake word work
([abort-retry-ignore/techo5](https://github.com/abort-retry-ignore/techo5), `amazon-wake-words`) moved
out of the daemon and into an add-on: TECHO5 contains nothing Amazon-specific, and the words come and
go with the add-on.

> **Status: experimental.** `wake1` is a plan in upstream TECHO5, not yet merged. It is implemented in
> the [xSzamanx/techo5](https://github.com/xSzamanx/techo5) fork's builds
> (`.github/fork/patches/0002-addons-wake-words-from-add-ons-wake1.patch`), and this add-on is listed
> only in that fork's add-on catalog. On upstream builds it cannot be installed.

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

Needs an Echo on an xSzamanx/techo5 fork build with `wake1` (the fork's releases from 10 December
2026 on), and the firmware chroot those builds already use for Amazon's engine:
`/data/amzn-test` with `/pryon_stream`, the firmware's `/system` and `/proc`, `/sys`, `/dev` bound in
(see the fork's notes).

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

2. **The add-on**: on the device's setup page, *Add-ons* → *Amazon wake words* → *Install*. The
   consent screen lists *Hears the room…* (`mic.listen`) and *Adds wake words…* (`wake.detect`).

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
`addon.json`, and `catalog-entry.json`, which the fork's `fork-catalog` workflow lists in its catalog.

## Credits

Amazon's engine integration, `pryon_stream` and the request alignment are technolexa's. The `wake1`
interface follows HuskerMinion's plan for add-on wake words.

---

**PL:** Dodatek TECHO5, który daje Echo słowa wybudzające Amazona (Alexa, Echo, Computer, Amazon)
rozpoznawane przez oryginalny silnik Echo, przez interfejs `wake1` z forka xSzamanx/techo5. Instalacja:
most (`aww-bridge`) przez SSH i `rc.local`, dodatek ze strony konfiguracji urządzenia, potem wybór
słowa w Home Assistant.
