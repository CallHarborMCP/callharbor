# VAD test fixtures

These fixtures drive the caller-speech detector (`internal/audio/vad.go`) and the
echo path in `internal/voicebridge`. They are used only by tests. Nothing here is
a call recording, and no telephony or AI provider is involved.

Total size: 398,560 bytes (about 390 KiB). All files are 8 kHz, mono, G.711 μ-law (`.ulaw`).

## Speech: LibriSpeech (CC BY 4.0)

Speech comes from the LibriSpeech `clean` **validation** split.

- Corpus: LibriSpeech ASR corpus, Vassil Panayotov, Guoguo Chen, Daniel Povey,
  Sanjeev Khudanpur. "LibriSpeech: an ASR corpus based on public domain audio
  books", ICASSP 2015, pp. 5206–5210. Homepage: <http://www.openslr.org/12>.
- Licence: **Creative Commons Attribution 4.0 International (CC BY 4.0)**,
  <https://creativecommons.org/licenses/by/4.0/>. Attribution is the citation above
  and this licence link. Changes made: decoded from FLAC, resampled to 8 kHz,
  and μ-law encoded. Clips are not otherwise edited.
- Obtained from the Hugging Face dataset `openslr/librispeech_asr` (config `clean`,
  split `validation`) through the datasets-server row API. The row index is the
  `offset` below.

### Caller clips (`caller-*.ulaw`)

| File | Utterance ID | Row | Speaker ID | Transcript | Duration |
|---|---|---|---|---|---|
| `caller-8297-275156-0001.ulaw` | 8297-275156-0001 | 570 | 8297 | YOU HAVE BEEN TO THE HOTEL HE BURST OUT YOU HAVE SEEN CATHERINE | 4.64 s |
| `caller-2086-149220-0007.ulaw` | 2086-149220-0007 | 184 | 2086 | IT NOW CONTAINED ONLY CHANTICLEER HIS TWO WIVES AND A SOLITARY CHICKEN | 5.24 s |
| `caller-2035-147960-0001.ulaw` | 2035-147960-0001 | 96 | 2035 | THIS CHANGE CAME ABOUT FROM AN ADVENTURE WE HAD TOGETHER | 3.92 s |
| `caller-84-121123-0018.ulaw` | 84-121123-0018 | 480 | 84 | MORREL SUFFERED AN EXCLAMATION OF HORROR AND SURPRISE TO ESCAPE HIM | 3.55 s |
| `caller-1988-147956-0002.ulaw` | 1988-147956-0002 | 307 | 1988 | IT'S NO BETTER THAN A BADGER HOLE NO PROPER DUGOUT AT ALL | 4.39 s |

Five distinct speakers.

### Agent clip (`agent-2277-149896-0014.ulaw`)

| File | Utterance ID | Row | Speaker ID | Transcript | Duration |
|---|---|---|---|---|---|
| `agent-2277-149896-0014.ulaw` | 2277-149896-0014 | 14 | 2277 | AFTER A TIME HE GAVE UP WAITING AND DREARILY HEADED FOR THE MADISON CARRIAGE… | 4.07 s |

Speaker 2277 is not one of the caller speakers. The agent clip is used only as
far-end audio on the echo path.

### Speaker gender: not verified

The LibriSpeech `SPEAKERS.TXT` metadata (which lists sex) could not be fetched
when these fixtures were made. Speakers are therefore described only by an
**estimated median voiced F0**, from a crude autocorrelation pitch estimate:
8297 ≈ 121 Hz, 2086 ≈ 143 Hz, 2035 ≈ 250 Hz, 84 ≈ 182 Hz, 1988 ≈ 205 Hz, 2277 ≈ 195 Hz.
These are not validated gender labels, and the set is not claimed to be balanced
by sex. The estimates only show that the pitch range is varied.

## Noise and hum (generated, deterministic)

Generated with ffmpeg (`anoisesrc`, `aevalsrc`). Each is 8 s, 8 kHz, μ-law. The
generators are deterministic: the seeds are fixed, so the bytes reproduce.

| File | Generator |
|---|---|
| `noise-white-seed110.ulaw` | `anoisesrc=color=white:seed=110:amplitude=0.25` |
| `noise-pink-seed111.ulaw` | `anoisesrc=color=pink:seed=111:amplitude=0.25` |
| `hum-60hz.ulaw` | `aevalsrc=0.5*sin(2*PI*60*t)+0.125*sin(2*PI*120*t)+0.0625*sin(2*PI*180*t)` |

## Levels used by the harness

The harness scales each clip itself. The fixtures are stored as decoded at
the levels above, and the test code sets the level:

- **Speech:** scaled so its 90th-percentile 20 ms frame RMS is a target dBFS (re
  int16 full scale): −24, −30 or −36 dBFS.
- **Noise and hum:** scaled to a whole-signal RMS. For speech-over-noise, the noise
  level is the speech level minus the SNR (20, 10 or 0 dB). For noise-only, it is
  −30, −40 or −50 dBFS.
- **Echo:** the agent clip at −24 dBFS (and at −30, −18 or −12 dBFS in the echo-only
  level rows), attenuated by the return loss (6 to 30 dB, depending on the scenario),
  starting 300 ms into the signal (agent start 200 ms, plus 100 ms echo path), then
  μ-law round-tripped.
- **Clicks:** ±20000 alternating samples, 5 ms or 10 ms bursts, every 300 ms.

## Regeneration

Run from the repository root. `$SCRATCH` is a scratch directory for the FLAC
sources. Define it once before the steps below. The FLAC sources come from the
datasets-server URLs for each row. Obtain them with the row API, then convert:

```sh
SCRATCH=$(mktemp -d)

# 1. Look up a row. Replace OFFSET with the row index from the table.
mise exec -- curl -s "https://datasets-server.huggingface.co/rows?dataset=openslr/librispeech_asr&config=clean&split=validation&offset=OFFSET&length=1"
# The response has the FLAC URL in rows[0].row.audio[0].src, and the utterance in rows[0].row.id.
# Download that URL to $SCRATCH/ID.flac (the URLs are signed and expire).

# 2. Convert each caller and agent clip: 8 kHz mono μ-law, no other processing.
mise exec -- ffmpeg -v error -y -i "$SCRATCH/8297_8297-275156-0001.flac" -ac 1 -ar 8000 -f mulaw \
  internal/audio/testdata/vad/caller-8297-275156-0001.ulaw
# Same pattern for the other five: input <speaker>_<utterance>.flac, output named per the table.

# 3. Generate the noise and hum fixtures.
cd internal/audio/testdata/vad
mise exec -- ffmpeg -v error -y -f lavfi -i "anoisesrc=color=white:seed=110:duration=8:sample_rate=8000:amplitude=0.25" -ac 1 -f mulaw noise-white-seed110.ulaw
mise exec -- ffmpeg -v error -y -f lavfi -i "anoisesrc=color=pink:seed=111:duration=8:sample_rate=8000:amplitude=0.25" -ac 1 -f mulaw noise-pink-seed111.ulaw
mise exec -- ffmpeg -v error -y -f lavfi -i "aevalsrc=0.5*sin(2*PI*60*t)+0.125*sin(2*PI*120*t)+0.0625*sin(2*PI*180*t):s=8000:d=8" -ac 1 -f mulaw hum-60hz.ulaw
```

The caller, agent and noise conversions above were re-run from the FLAC sources in
`$SCRATCH`. Each output matched the committed bytes exactly (`cmp`).

## Measurement

The harness is in `internal/voicebridge` because the echo scenarios need the bridge:

```sh
mise exec -- go test -count=1 -run TestVAD -v ./internal/voicebridge/
```

Each scenario logs one `VAD_EVIDENCE` line. Speech labels come from each clean
clip's own energy envelope, never from the detector under test. The measured
tables are in `docs/protocol/FEASIBILITY.md` §7.

The one-constant probes (`VADThreshold`, `VADHangover`, `NoiseMargin`) are run with
`scripts/vad-sweep.sh <output-dir>`. The script copies the tracked files into a
`mktemp -d` directory under `TMPDIR`, so the repository is not modified.

An end latency of `-` means no end edge was recorded after that utterance. A
`0` is a real 0 ms value.

## SHA-256 (first 16 hex digits)

| File | SHA-256 prefix |
|---|---|
| `agent-2277-149896-0014.ulaw` | `9f56fdfa98b5fef9` |
| `caller-1988-147956-0002.ulaw` | `7405258e93978514` |
| `caller-2035-147960-0001.ulaw` | `a8799225b5fe7163` |
| `caller-2086-149220-0007.ulaw` | `3dd163cab499950a` |
| `caller-8297-275156-0001.ulaw` | `f991495266fb2e10` |
| `caller-84-121123-0018.ulaw` | `172cf9c7b5a7a162` |
| `hum-60hz.ulaw` | `ff9e92c9b00d8c38` |
| `noise-pink-seed111.ulaw` | `98832e2ae8aca135` |
| `noise-white-seed110.ulaw` | `774fadc24eb5652b` |
