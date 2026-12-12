# Emulator performance evidence

This page records what was measured for both voice WebSocket modes, `realtime_ws` and `live_ws`, on the loopback emulator stack. Every number here comes from one host, one commit, and the emulators in `compose.test.yaml`. No paid provider was called.

These are not provider, network, telephony, or capacity figures. Read "Not measured" before quoting any number.

Raw evidence: [`perf/2026-12-12-f04b0d7/`](perf/2026-12-12-f04b0d7/). Every number below can be traced to a file there. The evidence comes from one run of three repetitions (`R=3`). No run with fewer repetitions is used.

## Method and rerun

Compose stack, run once per repetition:

```sh
PERF_REPS=3 bash scripts/perf-compose.sh
```

Options:

| Variable | Default | Meaning |
| --- | --- | --- |
| `PERF_REPS` | `3` | Repetitions. Must be a positive integer. |
| `PERF_OUT` | a `mktemp -d` directory | Output directory. The script writes every file below into it. |
| `PERF_RUN` | `^TestPerf$` | Test selection passed to `go test -run`. |
| `PERF_TEST_TIMEOUT` | `20m` | `-test.timeout` for `TestPerf` in the `sut` container. |
| `PERF_STARTUP_TIMEOUT` | `120` | Seconds to wait for a `server listening` log line after a start. |

Requirements on the host: Docker with Compose, `jq`, `lscpu`, a `go` on the host (the script runs `go version` and `go tool test2json`), cgroup v2 with the systemd driver, and `/sys/fs/cgroup/cgroup.controllers`. The script does a Compose build of the e2e images. The data-volume size is read with `du` in a throwaway container from `curlimages/curl@sha256:3fb7e13e5d179a845c97d78204f3f1064d1907037f26a3ebf91710571151fd93`. That digest was checked with `docker image inspect` and `docker buildx imagetools inspect` on the reference host. A first run on a host without that image needs network access to pull it.

The script is opt-in. It is not part of the required gate, and `scripts/verify-local.sh` only runs `bash -n` on it.

Per repetition, the script:

1. starts `callharbor`, `proxy`, `telnyx-sim`, `realtime-sim` and `live-sim` with the same services as `e2e-compose.sh` and no overrides, and reads the cold startup from the container log;
2. takes a top-CPU snapshot (`ps`, top 10 processes) and the 1-minute load before the run;
3. samples the `callharbor` cgroup every 250 ms (CPU, `memory.current`, anon and file memory, block I/O);
4. runs `TestPerf` in phase `perf` in the `sut` container, bracketed by `PERF_MARK` lines;
5. stops the sampler, reads the data-volume size, and restarts `callharbor` three times for warm startups;
6. tears the stack down with its volumes on every exit path, with a unique project name.

`TestPerf` windows, per repetition:

| Window | What runs |
| --- | --- |
| `idle` | 30 s, no call |
| `1_<mode>` | one call driven through the media path, with stage timings |
| `barge_<mode>` | one journey call, which measures barge-in (`E2E_BARGEIN_LATENCY`) |
| `3_<mode>` | three simultaneous calls, each from its own user |

Each drive call sends 1000 caller frames of 20 ms, about 20 s. The first 25 frames are loud and the rest are quiet. Each caller frame carries a sequence tag, and the simulator records the frames in order. `TestPerf` asserts correctness only: every call completes, every agent byte reaches its own Telnyx stream, the caller tags arrive in order, and at least 90% of the sent frames reach the provider in order (`assertCallerDuplex`). It never asserts a latency or throughput threshold. The journey's 2000 ms barge-in sanity bound is off on the perf path (`runJourneyBounded(…, 0)`), and stays at 2000 ms on the main journey.

Microbenchmarks, run once on the same commit, before the stack run:

```sh
mise exec -- go test -run '^$' -bench . -benchmem -count=10 ./internal/voicebridge/
```

The output is in `bench/voicebridge.txt`. The host's 1-minute load was not recorded for this command. Each row below is the median of 10 runs. The median is taken separately for ns/op (field `$3`), B/op (field `$7`) and allocs/op (field `$9`).

## Host and commit

From `env.txt`:

| Item | Value |
| --- | --- |
| Commit | `f04b0d7ef108ff8540566d4369aa8323bcb361eb` (branch `feat/76-security-perf-qualification`) |
| Working tree | 26 changed or untracked entries at the run, not committed |
| CPU | AMD Ryzen 5 8500G, 4 logical CPUs |
| Memory | 7.75 GiB (`mem_total_kib=8130988`) |
| Kernel | 6.12.121 (Debian 13) |
| Docker | 29.10.2, systemd cgroup driver, cgroup v2 |
| Go | go1.27.5 |
| 1-minute load at start | 0.06 |

**The host was not quiet, and this was not controlled.** The 1-minute load before each repetition was 6.49, 0.76 and 1.04. The top-CPU snapshot before repetition 1 showed `opencode` at 1.7% CPU. The snapshot is taken before each repetition's stack starts. The snapshot before repetition 3 showed a `node` process at 54.1% CPU and `npm exec vitest` at 1.8%, so those processes were already running then. Their owner was not identified. `ps` reports lifetime-average CPU per process, so a snapshot shows which processes had been busy, not the instantaneous load.

## Measured on emulators

### Startup

Cold startup is the time from the container's `StartedAt` to the newest `server listening` log line (`tail -n1`). Warm startup is a `docker stop` and `docker start` of the same container, with the newest line from that restart. Both values come from Docker log timestamps, which record when Docker received each line, so both are upper bounds on the process's own startup.

| Repetition | Cold (ms) | Warm (ms), three restarts |
| --- | --- | --- |
| 1 | 224 | 268, 146, 159 |
| 2 | 248 | 156, 172, 179 |
| 3 | 227 | 155, 136, 171 |

### Resources per window

CPU is the percentage of one core over the sampled span. The span is the interval between the samples that bracket the window's `PERF_MARK` lines, at 250 ms resolution, so the CPU figure is approximate for short windows. Memory and I/O come from the `callharbor` cgroup. Each cell lists repetitions 1, 2 and 3.

| Window (span, s) | CPU % | Anon median (MiB) | `memory.current` max (MiB) | Written (KiB) | Read (KiB) |
| --- | --- | --- | --- | --- | --- |
| idle (30.07, 30.07, 30.07) | 0.2, 0.2, 0.2 | 50.5, 64.8, 64.6 | 53.6, 69.6, 68.8 | 496, 496, 456 | 0, 0, 0 |
| `1_realtime_ws` (20.47, 20.47, 20.47) | 1.3, 1.4, 1.4 | 15.7, 14.2, 13.9 | 21.3, 22.7, 21.0 | 2072, 2072, 2128 | 448, 0, 0 |
| `barge_realtime_ws` (3.79, 3.79, 3.28) | 4.1, 4.0, 2.0 | 16.7, 16.4, 14.3 | 64.9, 60.1, 24.3 | 4320, 4208, 1520 | 0, 16, 0 |
| `3_realtime_ws` (20.46, 20.47, 20.72) | 2.4, 2.7, 2.8 | 17.4, 15.7, 15.3 | 28.1, 27.6, 36.2 | 1280, 2504, 7576 | 0, 0, 0 |
| `1_live_ws` (20.47, 20.47, 20.21) | 1.3, 1.3, 1.0 | 57.1, 14.7, 14.2 | 72.8, 28.7, 28.3 | 2152, 2344, 712 | 0, 0, 0 |
| `barge_live_ws` (8.34, 8.34, 8.09) | 3.0, 3.2, 2.8 | 58.2, 14.9, 14.4 | 77.7, 65.4, 29.6 | 5168, 5240, 3464 | 16, 0, 0 |
| `3_live_ws` (20.72, 20.50, 20.46) | 2.4, 2.5, 2.2 | 17.6, 16.1, 15.7 | 36.2, 31.2, 39.1 | 6488, 2064, 5056 | 16, 0, 0 |

`memory.peak` is the cgroup's lifetime peak since container start, including startup. It is not a per-window value. The three repetitions gave 81.37, 73.50 and 73.25 MiB (85,323,776, 77,074,432 and 76,812,288 bytes).

The anon median and the `memory.current` maxima are not explained. They are higher in some windows of repetition 1 than in the same windows of repetitions 2 and 3 (for example `1_live_ws` anon 57.1 MiB against 14.7 and 14.2). They do not scale with the number of calls. The cause was not investigated.

**Barge-window span.** The `barge_realtime_ws` span was 3.79, 3.79 and 3.28 s. The `barge_live_ws` span was 8.34, 8.34 and 8.09 s. The span differs by about half a second between repetitions, and the barge CPU figures move with it. The cause was not investigated. The spans are reported as measured.

### Disk

The data volume (`/data`) was 902,072 B before the perf phase in each repetition, and 10,301,982, 10,303,538 and 10,275,662 B after it. Growth was 9,399,910, 9,401,466 and 9,373,590 B over 10 calls (8 drive calls and 2 barge calls), about 0.94 MB per call.

Per-call recording sizes are in the next section. In repetition 1 the ten recording files total 5,459,476 B (the sum of the ten `recording.txt` values), against 9,399,910 B of volume growth. The remaining 3,940,434 B is not attributed. It includes SQLite pages and other writes, which are not separated. Repetitions 2 and 3 leave 3,940,434 B and 3,944,458 B unattributed in the same way.

### Recording bytes per call

Each call records. The logged value `wav_bytes` is the REST `byte_count` of the finalized recording. The service computes it as `recording.WAVHeaderSize + rec.ByteCount` (`internal/service/recording.go:335-336`), so it is the whole WAV file: a 44-byte header, 2 channels, 16-bit samples at 8 kHz.

| Window | File bytes per call (min to max, all repetitions) |
| --- | --- |
| `1_realtime_ws` (1 call per repetition) | 649,824 to 650,056 |
| `3_realtime_ws` (3 calls per repetition, 9 values) | 654,352 to 658,792 |
| `barge_realtime_ws` (1 call per repetition) | 104,156 to 104,488 |
| `1_live_ws` (1 call per repetition) | 649,852 to 650,548 |
| `3_live_ws` (3 calls per repetition, 9 values) | 651,448 to 659,924 |
| `barge_live_ws` (1 call per repetition) | 103,728 to 104,116 |

### Call stages

All values are emulator loopback delays, not network or provider timings. Stage a and stage b compare a timestamp from the sut test process with one from another process on the same host (the simulator or the callharbor media path). Stage c and first audio use timestamps from the sut test process only. The clocks are the host's wall clock, read by different processes, so these figures carry that cross-process error, which was not measured separately.

**Stage a: media start to the simulator accepting the connection (ms, integer).** One sample per call. The values are listed per call.

| Window | Values (ms) |
| --- | --- |
| `1_realtime_ws` (3 calls) | 1, 1, 2 |
| `1_live_ws` (3 calls) | 1, 2, 2 |
| `3_realtime_ws` (9 calls) | 2, 2, 1, 2, 2, 2, 2, 2, 2 |
| `3_live_ws` (9 calls) | 2, 2, 2, 2, 2, 2, 2, 2, 1 |

**Stage b: caller frame sent to the simulator receiving it.** 1000 samples per call, matched by the sequence tag. Ranges over the calls in the window, in ms.

| Window | p50 range | p99 range | max range |
| --- | --- | --- | --- |
| `1_realtime_ws` (3 calls) | 0.31 to 0.32 | 0.60 to 0.64 | 6.55 to 7.49 |
| `1_live_ws` (3 calls) | 0.31 to 0.33 | 0.59 to 0.63 | 6.18 to 10.51 |
| `3_realtime_ws` (9 calls) | 0.22 to 0.30 | 0.44 to 1.99 | 5.91 to 17.23 |
| `3_live_ws` (9 calls) | 0.22 to 0.30 | 0.42 to 2.05 | 5.59 to 15.18 |

The largest single-sample value in this run is 17.23 ms, in `3_realtime_ws`. Its cause was not investigated.

**Stage c: agent chunk pushed by the app to its media frame arriving on the Telnyx stream.** 12 chunks per call, matched by each chunk's unique tagged payload. With 12 samples per call, the p99 is the largest value. In all 24 call rows the p99 equals the max, so the two are reported as one.

| Window | p50 range | p99 = max range |
| --- | --- | --- |
| `1_realtime_ws` (3 calls) | 1.40 to 1.67 | 4.05 to 5.86 |
| `1_live_ws` (3 calls) | 1.54 to 1.56 | 3.28 to 5.99 |
| `3_realtime_ws` (9 calls) | 1.47 to 2.29 | 2.23 to 8.84 |
| `3_live_ws` (9 calls) | 1.43 to 2.32 | 2.95 to 11.35 |

Stage c starts at the sut's push of an agent chunk into the simulator, which stands in for a provider delta. It ends when the matching frame arrives on the Telnyx stream. It covers the app's handling of that delta and the loopback hop. It excludes provider latency, carrier delay, and playout at the handset.

**Jitter.** The spread of stage b and c per call (p99 minus p50, and max) is loopback delay variation on this host. It is not network jitter.

### First audio

First audio is measured from the first agent push of a call to the first outbound media frame that arrives on the Telnyx stream after it. Both timestamps are on the sut test process's clock. Outbound frames on this path are media and mark frames. The media frame for each chunk is always sent before its mark, so the first frame after the first push is media.

| Window | First audio (ms), per call |
| --- | --- |
| `1_realtime_ws` (1 call per repetition) | 1.87, 1.96, 2.14 |
| `3_realtime_ws` (9 calls) | range 1.72 to 3.15, median 2.22 |
| `1_live_ws` (1 call per repetition) | 1.66, 3.00, 2.28 |
| `3_live_ws` (9 calls) | range 1.90 to 2.47, median 1.94 |

The 1-call values are listed in repetition order (repetitions 1, 2 and 3).

The barge journey call logs its own first audio on the same definition (`E2E_FIRST_AUDIO`, integer ms, first agent push to first media frame): `realtime_ws` 2, 2, 1 ms; `live_ws` 2, 1, 2 ms in repetitions 1, 2 and 3.

For drive calls, the first agent push also has a delivery-end value: the time from the first push to the last media frame for that call's 12 chunks. This is the delivery of all of that call's agent audio to the leg. It is not an interruption measure.

| Window | First push to last agent frame (ms), range over calls |
| --- | --- |
| `1_realtime_ws` | 17.87 to 22.10 |
| `3_realtime_ws` | 16.91 to 26.03 |
| `1_live_ws` | 17.51 to 22.28 |
| `3_live_ws` | 17.84 to 28.47 |

**First-audio bias.** First audio and the other agent-side stamps are taken after the push call returns. A media frame that arrives before that stamp is skipped, so first-audio values can only be biased high by that race. The race was not measured.

### Barge-in and interruption

The barge-in measure is the emulated interruption-to-silence. It is the time from the barge onset to the `clear` frame arriving on the Telnyx stream (`E2E_BARGEIN_LATENCY`).

- **Onset differs by mode.** `realtime_ws` uses the provider's `input_audio_buffer.speech_started` push. `live_ws` uses the first loud caller frame. The two are separate measures and are not compared as the same thing.
- **The latency value does not depend on the playout emulator.** `clearAt` is the arrival stamp the journey reader takes for the `clear` frame (`e2e/journey_media.go`, `feedPlayout`). The onset-to-`clear` value is therefore a reader-side measure.
- **The emulator stops at `clear`.** The Telnyx playout emulator (`internal/telephony/telnyx/telnyxfake/playout.go`) drops queued media at `clear` and echoes queued marks. The journey feeds it each outbound frame at its arrival time. Its behaviour follows the documented Telnyx model, not measured Telnyx timing. Playout at the handset is not modelled in these numbers.
- **Leak check.** After `clear`, the journey reads the media stream for 500 ms and counts every outbound media frame in that window, agent or otherwise. The count is 0 in all three repetitions for both modes (six call-windows in total). Any value above 0 would mean media reached the leg after clear.

| Repetition | `realtime_ws` (onset `provider_speech_started`) | `live_ws` (onset `caller_frame`) | Media frames after `clear` (500 ms), realtime / live |
| --- | --- | --- | --- |
| 1 | 7 ms | 41 ms | 0 / 0 |
| 2 | 6 ms | 41 ms | 0 / 0 |
| 3 | 6 ms | 41 ms | 0 / 0 |

Real silence at the caller's handset is later than the `clear` arrival. It also includes Telnyx's processing of `clear`, and handset and network buffering. None of those is measured here.

**Interruption is not measured as a leg-side silence.** The last agent media frame before `clear`, relative to onset, is negative by construction in this scenario. The journey pushes all 30 agent chunks before the barge, and CallHarbor forwards them to the leg ahead of playout, so the agent audio has already been delivered before onset. That offset says nothing about interruption, so it is not reported.

The FEASIBILITY §7 barge-in figures come from a different harness (`internal/voicecall` tests under `-race`). They are not compared with the Compose values here.

### Conversion costs

The conversion benchmarks run `CallerAudio` (one 20 ms inbound telephony frame to provider format) and `AgentAudio` (one 20 ms provider frame to telephony format) through the production bridge, `internal/voicebridge`. Production uses PCMU 8 kHz for both modes (`mediaFormat` in `internal/app/app.go`). The L16 rows are supported by the code and are not configured in production.

| Case | Configured in production | ns/op median (min to max) | B/op median | allocs/op median | Median ns as fraction of 20 ms |
| --- | --- | --- | --- | --- | --- |
| `CallerAudio/PCMU8k` | yes | 999.15 (939.1 to 1025) | 1520 | 13 | 0.005% |
| `AgentAudio/PCMU8k` | yes | 1316.5 (1302 to 1479) | 1678 | 15 | 0.007% |
| `CallerAudio/L16_24k` | no | 3030.5 (2850 to 3194) | 6376 | 24 | 0.015% (0.016% at max) |
| `AgentAudio/L16_24k` | no | 2213 (2180 to 2237) | 3723 | 23 | 0.011% |
| `CallerAudio/L16_16k` | no | 2203.5 (2078 to 2368) | 4968 | 23 | 0.011% |
| `AgentAudio/L16_16k` | no | 2121 (2063 to 2179) | 3721.5 (3717 to 3724) | 23 | 0.011% |

The fraction is the median ns/op divided by 20,000,000 ns, one frame's budget. It is a fraction of one frame on this host. It is not a capacity figure.

Caveats:

- `CallerAudio/L16_24k` ranges from 2850 to 3194 ns across the ten runs. In this run it shows no clear two-cluster split. Its spread was not investigated further.
- The benchmark's host load was not recorded.

### Buffering bounds

These are static limits in the code. They are not measured occupancy.

| Buffer | Bound | Where |
| --- | --- | --- |
| Caller audio queue into the voice engine | 64 frames (64 × 20 ms = 1.28 s) | `internal/voicecall/bridge.go` (`callerQueue`) |
| Speech event queue | 8 | `internal/voicecall/bridge.go`, `internal/voicebridge/bridge.go` |
| Telnyx playout marks awaiting echo | 4096 marks | `internal/telephony/telnyx/mediaserver.go` (`MaxPendingMarks`). The seconds depend on marks per chunk, which was not checked. |
| Held agent audio while the gate is closed | 256 KiB | `internal/telephony/telnyx/mediaserver.go` (`MaxHeldAgentBytes`). About 5.5 s of 24 kHz 16-bit mono. |
| Expired playout entries | 256 | `internal/audio/playout.go` (`MaxExpiredPending`) |
| Recorder write queue | 256 entries | `internal/recording/recorder.go` (`writerQueue`) |
| Ledger tolerance and grace (production) | 5 ms and 2 s | `internal/callstream/endpoint.go:266`, `voicebridge.New(leg, provider, 5ms, 2s)` |

Production does not use an adaptive jitter buffer. No non-test code constructs `telnyx.MediaHandler` or `StreamConfig`, which carry the `JitterFrames` setting. The production media path is `telnyx.NewMediaEndpoint` (`internal/callstream/endpoint.go`), so no jitter-buffer depth is part of the measured path.

## Not measured

- Real provider latency, including first audio from OpenAI Realtime, GPT-Live, or any other provider. The providers here are simulators.
- Telephony: live Telnyx call control, media, webhook delivery, carrier timing, and Telnyx's processing of `clear`.
- Handset-side silence. The real silence at the caller's handset includes Telnyx's `clear` processing and handset and network buffering. Only the `clear` arrival at the leg is measured.
- Real network conditions: NAT, packet loss, network jitter, and real codec quality.
- RAM sizing, disk sizing, or any capacity figure. The largest concurrency measured is 3 calls per mode, on one 4-CPU host with 7.75 GiB.
- Adaptive jitter buffering. None exists in the production media path.
- Behaviour under saturation or load beyond the defined windows. No such load was generated.

## Limitations

- Three repetitions only, on one host, which was not quiet. Each window has three values, one per repetition, so no distribution or confidence interval is claimed.
- CPU is sampled every 250 ms. Barge windows last 3.3 to 8.3 s, so their CPU figures are approximate. The CPU is a delta over the sampled span, not an exact window value.
- The barge-window span varies between repetitions (3.79, 3.79 and 3.28 s for realtime; 8.34, 8.34 and 8.09 s for live). Its cause was not investigated.
- The anon memory and `memory.current` steps in repetition 1 are not explained.
- Startup times come from log timestamps and are upper bounds.
- First audio and the other agent-side stamps can only be biased high, as described above. The race was not measured.
- Stage a and stage b compare timestamps across processes on the same host. The cross-process error was not measured.

## Evidence files

Under `docs/development/perf/2026-12-12-f04b0d7/`:

- `env.txt`: host, commit, Docker and Go versions, load at start, and the image ID used for the e2e build (`callharbor-e2e:local`, `sha256:98b944bd3f3c01e26c699ead7d66562d8e9d9364f0516f8471483a39a7936a83`).
- `summary.tsv`: one row per window per repetition, with a header row and a leading `rep` column, then `window`, `span_s`, `cpu_s`, `cpu_pct`, `bytes_written`, `bytes_read`, `anon_median_bytes`, `anon_max_bytes`, `samples`, and `mem_current_max_bytes`. The resource tables above are derived from it (bytes converted to MiB or KiB).
- `rep-1/` to `rep-3/`, each with:
  - `perf.txt` and `perf.json`: the full `TestPerf` output and its `test2json` stream;
  - `testperf-result.txt`: the `TestPerf` result from the JSON stream;
  - `marks.txt` and `marks-us.txt`: window bounds (`PERF_MARK`) in UTC and in epoch microseconds;
  - `stages.txt`: all `PERF_STAGE` lines;
  - `first-audio.txt`, `agent-end.txt`, `bargein.txt`, `post-clear-media-frames.txt`, `recording.txt`: the extracted per-call lines (`PERF_FIRST_AUDIO` and `E2E_FIRST_AUDIO`, `PERF_AGENT_END`, `E2E_BARGEIN_LATENCY`, `E2E_POST_CLEAR_MEDIA_FRAMES`, `PERF_RECORDING` with `wav_bytes`);
  - `samples.csv.gz`: the cgroup sampler output, compressed;
  - `callharbor-started-at.txt`, `startup-cold-ms.txt`, `startup-warm-ms.txt`: startup;
  - `callharbor-memory-peak-bytes.txt`, `data-volume-*.txt`, `calls-in-phase.txt`: memory and disk;
  - `loadavg.txt` and `top-cpu-before.txt`: host state before the repetition;
  - `summary.tsv`: this repetition's window summary, one row per window, no header row. The columns are the same as the top-level file after its `rep` column.
- `bench/voicebridge.txt`: raw `go test -bench` output from the command above. This is the only file in the directory that is not produced by `perf-compose.sh`.

## Links

- Compose suite and phases: [compose-e2e.md](compose-e2e.md).
- Barge-in and VAD emulator measurements, and the limits of emulators: [FEASIBILITY.md](../protocol/FEASIBILITY.md) §7.
