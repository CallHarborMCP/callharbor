# Emulator performance evidence

This page records what was measured for both voice WebSocket modes, `realtime_ws` and `live_ws`, on the loopback emulator stack. Every number here comes from one host and the emulators in `compose.test.yaml`. The Compose numbers come from one run on `cebda26` plus a measured-source overlay (see Host and commit). The benchmark numbers come from an earlier commit, `f04b0d7`. No paid provider was called.

These are not provider, network, telephony, or capacity figures. Read "Not measured" before quoting any number.

Provenance: the measured branch commit `cebda26` (PR #76 branch) landed on `main` as the squash commit `bec6a92` (PR #169), which `main` contains. The evidence directory keeps the branch commit name.

Raw evidence: [`perf/2026-12-12-cebda26/`](perf/2026-12-12-cebda26/). Every number below can be traced to a file there. The evidence comes from one run of three repetitions (`R=3`). No run with fewer repetitions is used. Earlier runs are superseded and are not compared with this one.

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

`TestPerf` order, per repetition. Setup is kept out of the measured windows. The `idle` window runs first, before any admin setup. Then every admin login, user and telephony profile is created and logged in, for every window of both modes, before the first drive window. A 10 s quiet settle sits before `idle` and again before the drive windows. The second settle was meant to let hash memory drain, but in the measured run it did not (see Memory and password hashing).

| Window | What runs |
| --- | --- |
| `idle` | 30 s, no call, no test activity |
| `1_<mode>` | one call driven through the media path, with stage timings |
| `barge_<mode>` | one journey call, which measures barge-in (`E2E_BARGEIN_LATENCY`) |
| `3_<mode>` | three simultaneous calls, each from its own user |

For `1_<mode>` and `3_<mode>`, each call's AI profile setup, default selection, OAuth client registration, grant and call creation run before the window's begin mark, so the marks bracket only the drive. The exception is `barge_<mode>`. Its begin mark comes before the whole `runJourneyBounded` call (`perfBargeCall` in `e2e/perf_test.go`), and the end mark comes after it returns. The barge window therefore includes the entire journey: AI profile setup and default selection, OAuth client registration and grant, the MCP session, call creation, the dial and media run with the barge, hangup, waiting for the call to end, the outcome and turn checks, and recording finalization and download. Only the logging of the recording byte count is after the end mark. The barge spans (about 3.5 to 8 s) are the barge-in measure plus this control-plane and teardown work, so they are not a media-path duration. `runJourneyBounded` does not log in; the users are created and logged in before the first drive window. None of the helpers it calls in that span (`e2e/oauth.go`, `e2e/journey_setup.go`, `e2e/journey_call.go`) logs in or hashes a password, so Argon2id is not expected to fall inside the barge window. That was checked by reading the helpers, not by measurement.

Each drive call sends 1000 caller frames of 20 ms, about 20 s. The first 25 frames are loud and the rest are quiet. Each caller frame carries a sequence tag, and the simulator records the frames in order. `TestPerf` asserts correctness only: every call completes, every agent byte reaches its own Telnyx stream, the caller tags arrive in order, and at least 90% of the sent frames reach the provider in order (`assertCallerDuplex`). It never asserts a latency or throughput threshold. The journey's 2000 ms barge-in sanity bound is off on the perf path (`runJourneyBounded(…, 0)`), and stays at 2000 ms on the main journey.

Microbenchmarks, run once at the earlier commit `f04b0d7` (not the Compose commit), with this command:

```sh
mise exec -- go test -run '^$' -bench . -benchmem -count=10 ./internal/voicebridge/
```

The output is in `bench/voicebridge.txt`. It was run at `f04b0d7`, the commit before this run, and was not rerun for `cebda26`. Between the two commits the only change under `internal/voicebridge` is the added `bench_test.go` itself, so the code being benchmarked is unchanged. The host's 1-minute load was not recorded for this command. Each row below is the median of 10 runs. The median is taken separately for ns/op (field `$3`), B/op (field `$7`) and allocs/op (field `$9`).

## Host and commit

From `env.txt`:

| Item | Value |
| --- | --- |
| Commit | `cebda26942ada0fcbb4bdf9d2f31673be25194c0` (`cebda26`, branch `feat/76-security-perf-qualification`) |
| Measured source | Commit `cebda26` with the working-tree changes recorded in `env.txt`: the `git status --porcelain` list (`e2e/perf_test.go`, `e2e/state.go`, `scripts/perf-compose.sh`) and `git diff HEAD \| sha256sum` (`32daeb7461a8f44ee5121f008518adc8e5e20dad240b8d37bd44d41aadbf181e`). `env.txt` does not record how the tree was prepared. After the run, only two comment blocks in `e2e/perf_test.go` changed: the note on `perfSettleWindow` and the "Memory order" block in the `TestPerf` doc comment. No code changed. The committed file therefore differs from the measured file by those comments alone. |
| CPU | AMD Ryzen 5 8500G, 4 logical CPUs |
| Memory | 7.75 GiB (`mem_total_kib=8130988`) |
| Kernel | 6.12.121 (Debian 13) |
| Docker | 29.10.2, systemd cgroup driver, cgroup v2 |
| Go | go1.27.5 |
| 1-minute load at start | 0.94 |

**The host was not quiet, and this was not controlled.** The 1-minute load before each repetition was 5.75, 0.90 and 0.34. The top-CPU snapshot before repetition 1 showed a `node-MainThread` process at 37.5% CPU, the largest on the host, with its owner not identified. The snapshot before repetition 3 showed `opencode` at 1.8% and no `node` process above 1%. `ps` reports lifetime-average CPU per process, so a snapshot shows which processes had been busy, not the instantaneous load.

## Measured on emulators

### Startup

Cold startup is the time from the container's `StartedAt` to the newest `server listening` log line (`tail -n1`). Warm startup is a `docker stop` and `docker start` of the same container, with the newest line from that restart. Both values come from Docker log timestamps, which record when Docker received each line, so both are upper bounds on the process's own startup.

| Repetition | Cold (ms) | Warm (ms), three restarts |
| --- | --- | --- |
| 1 | 529 | 185, 158, 161 |
| 2 | 253 | 160, 154, 151 |
| 3 | 277 | 187, 178, 173 |

Repetition 1's cold startup (529 ms) is about 2.1 times repetition 2 (253 ms) and about 1.9 times repetition 3 (277 ms). The 1-minute load before repetition 1 was 5.75, against 0.90 and 0.34 before the others. The load is one possible cause. It was not tested.

### Resources per window

CPU is the percentage of one core over the sampled span. The span is the interval between the samples that bracket the window's `PERF_MARK` lines, at 250 ms resolution, so the CPU figure is approximate for short windows. Memory and I/O come from the `callharbor` cgroup. Each cell lists repetitions 1, 2 and 3.

| Window (span, s) | CPU % | Anon median (MiB) | `memory.current` max (MiB) | Written (KiB) | Read (KiB) |
| --- | --- | --- | --- | --- | --- |
| idle (30.07, 30.07, 30.08) | 0.0, 0.0, 0.0 | 31.4, 30.7, 31.4 | 33.0, 32.5, 33.0 | 0, 0, 0 | 0, 0, 0 |
| `1_realtime_ws` (20.23, 20.47, 20.47) | 1.1, 1.1, 1.2 | 13.6, 15.2, 14.5 | 24.2, 29.1, 42.0 | 888, 3632, 2392 | 0, 0, 0 |
| `barge_realtime_ws` (7.33, 7.58, 8.09) | 2.3, 2.2, 2.6 | 13.7, 15.6, 14.2 | 26.8, 25.6, 24.6 | 3552, 2264, 3520 | 0, 0, 0 |
| `3_realtime_ws` (20.46, 20.47, 20.47) | 2.5, 2.5, 2.6 | 15.6, 17.0, 16.1 | 27.1, 34.6, 25.9 | 2328, 4104, 2824 | 0, 0, 0 |
| `1_live_ws` (20.21, 20.47, 20.46) | 1.0, 1.2, 1.1 | 14.0, 15.5, 15.3 | 27.8, 27.4, 30.4 | 2032, 4368, 2456 | 0, 0, 0 |
| `barge_live_ws` (3.54, 3.79, 3.54) | 1.9, 2.4, 2.3 | 13.8, 15.4, 15.0 | 30.0, 28.0, 27.4 | 2064, 3656, 3272 | 0, 0, 0 |
| `3_live_ws` (20.46, 20.46, 20.75) | 2.2, 2.2, 2.8 | 15.6, 17.0, 16.1 | 30.0, 29.4, 39.4 | 1904, 1732, 4448 | 0, 0, 0 |

**Note on `1_realtime_ws`, rep 3.** Its `memory.current` max (42.0 MiB) and its anon max (33.4 MiB) are both at +0.09 s, the first sample after the plateau falls (see Memory and password hashing). They are plateau tail, not the drive-window level. Rep 1's anon max (13.9 MiB) is at +14.6 s and rep 2's (19.9 MiB) is at +20.4 s, close to the window's end, so neither is plateau tail. Rep 1's `memory.current` max (24.2 MiB) is at +16.7 s and rep 2's (29.1 MiB) is at +20.4 s, so neither is plateau tail.

The barge spans in this run are 7.33, 7.58 and 8.09 s for `realtime_ws` and 3.54, 3.79 and 3.54 s for `live_ws`. They are not the same as the previous run's spans. Their CPU figures are approximate for the reason in Limitations.

`memory.peak` is the cgroup's lifetime peak since container start, including startup. It is not a per-window value. The three repetitions gave 82,866,176, 82,530,304 and 82,321,408 bytes (79.0, 78.7 and 78.5 MiB).

**Memory and password hashing.** The server hashes passwords with Argon2id at setup, user creation and login (`internal/identity/password.go`). The perf test calls those paths for every user it creates. The test now creates and logs in every user before the first measured window, and runs the idle window before any admin setup, so no hashing falls inside a measured window. Earlier runs did not have this ordering and are superseded, so their numbers are not compared here.

Observed timeline, from the samples and the `PERF_MARK` lines:

- **Idle window:** anon is flat for the whole 30 s, with medians of 31.4, 30.7 and 31.4 MiB. It is 30.5–31.4 MiB over the 10 s before the idle mark (rep 2 is 30.5–30.6, reps 1 and 3 are 31.4).
- **Drive and barge windows:** medians are 13.6–17.0 MiB.
- **A plateau before the first drive window:** the anon level rises at the end of the idle window. In each rep the first sample above 40 MiB is 0.14 to 0.25 s after the idle end mark, and the idle window ends 10.9 to 11.1 s before the `1_realtime_ws` begin mark. From the first plateau samples (−10.64, −10.70 and −10.53 s in reps 1, 2 and 3), anon is between 66.5 and 69.7 MiB until the mark. Rep 1 is at 68.2 to 68.3 MiB there, rep 2 peaks at 69.7 MiB at −10.70 s, and rep 3 is at 66.6 to 69.0 MiB. Rep 1 is at 47.3 MiB in its last sample before the mark. The plateau covers the last 10.5 s before the mark, which includes the 10 s settle that precedes the drive windows, so the settle did not drain it.
- **The plateau overlaps the start of `1_realtime_ws`.** It falls within about 0.2 s of the mark in every rep. The last sample before the fall is 47.3 MiB in rep 1 (at −0.03 s), rep 2 is still on the plateau at −0.09 s, and rep 3 is at 69.0 MiB at −0.16 s. The first sample after the mark is 12.3, 15.2 and 33.4 MiB for reps 1, 2 and 3, at +0.23, +0.16 and +0.09 s. Rep 3 is at 13.3 MiB at +0.34 s and 13.4 MiB at +1.10 s. The anon then settles at 12–15 MiB. Only rep 3's in-window maximum is plateau tail. Its anon maximum (33.4 MiB) and its `memory.current` maximum (42.0 MiB) are both at +0.09 s, the first sample after the fall. Rep 1's anon maximum (13.9 MiB) is at +14.6 s and rep 2's (19.9 MiB) is at +20.4 s, close to the window's end at 20.5 s. Neither is part of the plateau. The `1_realtime_ws` maxima are reported as measured. Rep 3's is not the drive-window level.
- The plateau's cause is not established. It begins between the end of the idle window and the start of the settle that precedes the drive windows, and it ends at the first drive window's begin mark. Neither end was investigated further.

The idle level is still about 2× the drive level. One unverified possibility is the Argon2id dummy hash the server computes once at startup (`internal/identity/service.go:141`). It is not part of the perf test and it runs before the measured windows. The run did not test that, and it would need a run that removes the dummy hash or measures memory around startup.

**Barge-window span.** The span varies between repetitions by about half a second (realtime 7.33 to 8.09 s, live 3.54 to 3.79 s). The cause was not investigated. The spans are reported as measured.

### Disk

The data volume (`/data`) was 902,072 B before the perf phase in each repetition, and 10,228,898, 10,238,166 and 10,251,214 B after it. Growth was 9,326,826, 9,336,094 and 9,349,142 B over 10 calls (8 drive calls and 2 barge calls), about 0.93 MB per call.

Per-call recording sizes are in the next section. The ten recording files total 5,435,712, 5,444,932 and 5,457,932 B in repetitions 1, 2 and 3 (the sums of the `wav_bytes` values). That leaves 3,891,114, 3,891,162 and 3,891,210 B of the volume growth unattributed. It includes SQLite pages and other writes, which are not separated.

### Recording bytes per call

Each call records. The logged value `wav_bytes` is the REST `byte_count` of the finalized recording. The service computes it as `recording.WAVHeaderSize + rec.ByteCount` (`internal/service/recording.go:335-336`), so it is the whole WAV file: a 44-byte header, 2 channels, 16-bit samples at 8 kHz.

| Window | File bytes per call (min to max, all repetitions) |
| --- | --- |
| `1_realtime_ws` (1 call per repetition, 3 values) | 649,968 to 651,268 |
| `3_realtime_ws` (3 calls per repetition, 9 values) | 653,268 to 657,508 |
| `barge_realtime_ws` (1 call per repetition, 3 values) | 103,876 to 104,188 |
| `1_live_ws` (1 call per repetition, 3 values) | 650,324 to 651,192 |
| `3_live_ws` (3 calls per repetition, 9 values) | 653,904 to 659,372 |
| `barge_live_ws` (1 call per repetition, 3 values) | 103,556 to 104,484 |

### Call stages

All values are emulator loopback delays, not network or provider timings. Stage a and stage b compare a timestamp from the sut test process with one from another process on the same host (the simulator or the callharbor media path). Stage c and first audio use timestamps from the sut test process only. The clocks are the host's wall clock, read by different processes, so these figures carry that cross-process error, which was not measured separately.

**Stage a: media start to the simulator accepting the connection (ms, integer).** One sample per call. The values are listed per call.

| Window | Values (ms) |
| --- | --- |
| `1_realtime_ws` (3 calls) | 1, 2, 2 |
| `1_live_ws` (3 calls) | 2, 1, 1 |
| `3_realtime_ws` (9 calls) | 2, 2, 1, 5, 2, 1, 2, 2, 2 |
| `3_live_ws` (9 calls) | 2, 2, 2, 1, 2, 2, 3, 5, 1 |

**Stage b: caller frame sent to the simulator receiving it.** 1000 samples per call, matched by the sequence tag. Ranges over the calls in the window, in ms. The send stamp is taken before `stream.Send` (`e2e/concurrency_drive.go`), so each value includes the send call and the write to the stream, as well as the transit to the simulator. These are upper bounds on the transit time, for the same reason as stage c.

| Window | p50 range | p99 range | max range |
| --- | --- | --- | --- |
| `1_realtime_ws` (3 calls) | 0.30 to 0.37 | 0.58 to 0.85 | 8.49 to 11.41 |
| `1_live_ws` (3 calls) | 0.32 to 0.36 | 0.59 to 1.35 | 6.70 to 12.47 |
| `3_realtime_ws` (9 calls) | 0.23 to 0.29 | 0.45 to 0.83 | 6.70 to 22.19 |
| `3_live_ws` (9 calls) | 0.23 to 0.36 | 0.42 to 2.37 | 5.93 to 11.71 |

The largest single-sample value in this run is 22.19 ms, in `3_realtime_ws`. Its cause was not investigated.

**Stage c: agent chunk pushed by the app to its media frame arriving on the Telnyx stream.** 12 chunks per call, matched by each chunk's unique tagged payload. With 12 samples per call, the p99 is the largest value. In all 24 call rows the p99 equals the max, so the two are reported as one.

| Window | p50 range | p99 = max range |
| --- | --- | --- |
| `1_realtime_ws` (3 calls) | 1.50 to 1.80 | 4.09 to 5.89 |
| `1_live_ws` (3 calls) | 1.39 to 1.97 | 4.81 to 5.49 |
| `3_realtime_ws` (9 calls) | 1.49 to 2.51 | 2.66 to 9.99 |
| `3_live_ws` (9 calls) | 1.45 to 4.95 | 2.41 to 15.50 |

Stage c starts at the sut's push of an agent chunk into the simulator, which stands in for a provider delta. The start stamp is taken before the push's control request, so the value includes that request and the simulator's write (see First audio, timing bias). It ends when the matching frame arrives on the Telnyx stream. It covers the app's handling of that delta and the loopback hop. It excludes provider latency, carrier delay, and playout at the handset.

**Jitter.** The spread of stage b and c per call (p99 minus p50, and max) is loopback delay variation on this host. It is not network jitter.

### First audio

First audio is measured from the first agent push of a call to the first outbound media frame that arrives on the Telnyx stream after it. Both timestamps are on the sut test process's clock. Outbound frames on this path are media and mark frames. The media frame for each chunk is always sent before its mark, so the first frame after the first push is media.

| Window | First audio (ms), per call |
| --- | --- |
| `1_realtime_ws` (1 call per repetition) | 1.80, 1.49, 1.98 |
| `3_realtime_ws` (9 calls) | range 1.74 to 2.51, median 2.08 |
| `1_live_ws` (1 call per repetition) | 2.46, 1.60, 1.83 |
| `3_live_ws` (9 calls) | range 1.94 to 6.15, median 2.81 |

The 1-call values are listed in repetition order (repetitions 1, 2 and 3).

The barge journey call logs its own first audio on the same definition (`E2E_FIRST_AUDIO`, integer ms, from the first agent push to the first media frame): `realtime_ws` 1, 2, 1 ms; `live_ws` 2, 2, 4 ms in repetitions 1, 2 and 3.

For drive calls, the first agent push also has a delivery-end value: the time from the first push to the last media frame for that call's 12 chunks. This is the delivery of all of that call's agent audio to the leg. It is not an interruption measure.

| Window | First push to last agent frame (ms), range over calls |
| --- | --- |
| `1_realtime_ws` | 17.48 to 22.88 |
| `3_realtime_ws` | 18.80 to 28.21 |
| `1_live_ws` | 18.28 to 21.67 |
| `3_live_ws` | 17.98 to 58.66 |

The `3_live_ws` maximum (58.66 ms) is the largest delivery-end value in the run. It is one call in repetition 3. The other two calls in that repetition's window were 52.46 and 34.01 ms. The cause was not investigated.

**First-audio timing bias.** First audio, the delivery-end values and the other agent-side stamps (stage c's push time) are taken before the push call. The test takes `time.Now()` before the control HTTP request that carries the push, and the simulator writes the chunk after receiving it. So each value includes the test-to-simulator control request and the simulator's write, not only the time from the provider delta to the leg. These are upper bounds on the push-to-media latency. The size of the control request and write was not measured separately, so the values cannot be corrected for them.

### Barge-in and interruption

The barge-in measure is the emulated interruption-to-silence. It is the time from the barge onset to the `clear` frame arriving on the Telnyx stream (`E2E_BARGEIN_LATENCY`).

- **Onset differs by mode.** `realtime_ws` uses the provider's `input_audio_buffer.speech_started` push. `live_ws` uses the first loud caller frame. The two are separate measures and are not compared as the same thing.
- **The latency value does not depend on the playout emulator.** `clearAt` is the arrival stamp the journey reader takes for the `clear` frame (`e2e/journey_media.go`, `feedPlayout`). The onset-to-`clear` value is therefore a reader-side measure.
- **The emulator stops at `clear`.** The Telnyx playout emulator (`internal/telephony/telnyx/telnyxfake/playout.go`) drops queued media at `clear` and echoes queued marks. The journey feeds it each outbound frame at its arrival time. Its behaviour follows the documented Telnyx model, not measured Telnyx timing. Playout at the handset is not modelled in these numbers.
- **Leak check.** After `clear`, the journey reads the media stream for 500 ms and counts every outbound media frame in that window, agent or otherwise. The count is 0 in all three repetitions for both modes (six call-windows in total). Any value above 0 would mean media reached the leg after clear.

| Repetition | `realtime_ws` (onset `provider_speech_started`) | `live_ws` (onset `caller_frame`) | Media frames after `clear` (500 ms), realtime / live |
| --- | --- | --- | --- |
| 1 | 6 ms | 40 ms | 0 / 0 |
| 2 | 5 ms | 40 ms | 0 / 0 |
| 3 | 7 ms | 41 ms | 0 / 0 |

Real silence at the caller's handset is later than the `clear` arrival. It also includes Telnyx's processing of `clear`, and handset and network buffering. None of those is measured here.

**Interruption is not measured as a leg-side silence.** The last agent media frame before `clear`, relative to onset, is negative by construction in this scenario. The journey pushes all 30 agent chunks before the barge, and CallHarbor forwards them to the leg ahead of playout, so the agent audio has already been delivered before onset. That offset says nothing about interruption, so it is not reported.

The FEASIBILITY §7 barge-in figures come from a different harness (`internal/voicecall` tests under `-race`). They are not compared with the Compose values here.

### Conversion costs

The conversion benchmarks run `CallerAudio` (one 20 ms inbound telephony frame to provider format) and `ConvertAgent` plus `Send` (one 20 ms provider frame to telephony format, recorded in the playout ledger) through the production bridge, `internal/voicebridge`. The historical result rows below were recorded with the earlier single-call `AgentAudio`, which `ConvertAgent` and `Send` replace. Production uses PCMU 8 kHz for both modes (`mediaFormat` in `internal/app/app.go`). The L16 rows are supported by the code and are not configured in production.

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
| Held agent audio while the gate is closed | 256 KiB | `internal/telephony/telnyx/mediaserver.go` (`MaxHeldAgentBytes`). At production PCMU 8 kHz (one byte per sample, 8000 samples per second) this is about 33 s. Not configured in production: at 24 kHz 16-bit mono it would be about 5.5 s. |
| Expired playout entries | 256 | `internal/audio/playout.go` (`MaxExpiredPending`) |
| Recorder write queue | 256 entries | `internal/recording/recorder.go` (`writerQueue`) |
| Ledger tolerance and grace (production) | 5 ms and 2 s | `internal/callstream/endpoint.go:266`, `voicebridge.New(leg, provider, 5ms, 2s)` |

Production does not use an adaptive jitter buffer. No non-test code constructs `telnyx.MediaHandler` or `StreamConfig`, which carry the `JitterFrames` setting. The production media path is `telnyx.NewMediaEndpoint` (`internal/callstream/endpoint.go`). Its only inbound reordering is the bounded RTP-timestamp reorder in `internal/telephony/telnyx/mediaserver.go` (`MaxInboundReorder`, 3 frames, about 60 ms): a late frame within that bound is forwarded in order, and a duplicate is dropped. Outbound agent audio is framed into 20 ms to 30 s chunks by `BridgeSink`.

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
- CPU is sampled every 250 ms. Barge windows last about 3.5 to 8.1 s, so their CPU figures are approximate. The CPU is a delta over the sampled span, not an exact window value.
- The barge-window span varies between repetitions (7.33, 7.58 and 8.09 s for realtime; 3.54, 3.79 and 3.54 s for live). Its cause was not investigated.
- The idle anon level is about 2× the drive-window level. A 66.5–69.7 MiB plateau runs from about 10.5 s before the `1_realtime_ws` begin mark to its start. It inflates only rep 3's in-window maximum (33.4 MiB anon, 42.0 MiB `memory.current`, both at +0.09 s). Reps 1 and 2 maxima are not plateau tail. Both are described in Resources per window. Neither cause was established.
- Startup times come from log timestamps and are upper bounds.
- First audio, delivery end and the agent push stamp include the test-to-simulator control request and the simulator's write (see First audio). They are upper bounds, and the size of that overhead was not measured.
- Host load was not controlled. Repetition 1 started at a 1-minute load of 5.75, and its cold startup was 529 ms.
- Sample size: three repetitions, one call per drive window and three concurrent calls per drive window, and one barge call per mode. Any percentile is over at most 1000 caller samples per call, and over 12 agent chunks per call for stage c. Nothing here is a distribution.
- Stage a and stage b compare timestamps across processes on the same host. The cross-process error was not measured.

## Evidence files

Under `docs/development/perf/2026-12-12-cebda26/`:

- `env.txt`: host, commit, the working-tree record (`git status --porcelain` and `git diff HEAD | sha256sum`), Docker and Go versions, load at start, and the image ID used for the e2e build (`callharbor-e2e:local`, `sha256:df7744214b37cbcbf0944029f554c125699241faea850cc86e19c8750dd5601e`).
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
