# Compose end-to-end suite

This is a test-only Docker Compose stack that runs the production CallHarbor image against simulated Telnyx, OpenAI Realtime and GPT-Live endpoints. It exercises the real HTTP, MCP, webhook, media and restart paths. It is not a production deployment guide: see [docker.md](../operations/docker.md) for the single container.

## Purpose

The suite checks the behaviour that unit tests cannot reach: TLS and proxy ingress, signed Telnyx webhooks and media streams, the voice WebSocket protocols, call state across a SIGKILL and restart, and the refusal edges. Nothing in it calls a real provider, and nothing in it incurs a charge.

## Topology

All services run on the internal Compose network `net` (`172.30.0.0/24`, `internal: true`). The stack publishes no host ports.

| Service | Address | Role |
| --- | --- | --- |
| `init` | none | One-shot. Writes the test CA, leaf certificate and keys into the `secrets` volume, then exits. |
| `callharbor` | `172.30.0.40` | The production image, built from the root `Dockerfile`. Data in the named `data` volume at `/data`. |
| `proxy` | `172.30.0.20`, alias `callharbor.test` | Caddy, pinned by digest. Terminates TLS with the test leaf certificate and reverse-proxies to `callharbor:8080`. |
| `telnyx-sim` | `172.30.0.50`, alias `api.telnyx.com` | Simulated Telnyx REST on `:443` and a separate control listener on `:9090`. |
| `realtime-sim` | `172.30.0.31` | Simulated OpenAI Realtime endpoint over TLS. |
| `live-sim` | `172.30.0.32` | Simulated GPT-Live endpoint over TLS. |
| `sut` | `172.30.0.60` | The Go e2e test binary. It drives every scenario. |

Other details:

- **Secrets.** `init` writes the secrets into the `secrets` volume: keys are 0600 and public material (`ca.pem`, `leaf.pem`, `telnyx-webhook.pub`) is 0644. Every service mounts the whole volume and runs as uid 65532. File mode does not separate the services from each other; they share that uid on an isolated test network. The modes only keep other host users out.
- **Trust.** `callharbor` trusts the per-run test CA through `SSL_CERT_FILE`. The production binary is unchanged; no production Telnyx override exists.
- **Hardening.** Every service is `read_only`, drops all capabilities, sets `no-new-privileges`, and has `/tmp` as tmpfs.
- **Sut state.** The `sut-state` volume holds only identifiers handed from one phase to the next, not secrets.

## The sut as carrier edge

The `sut` plays the role of the carrier edge. It holds the Ed25519 webhook private key, so it signs every Telnyx webhook with `telnyx.Sign`, and it opens the signed media stream. After a REST hangup from CallHarbor, the `sut` also sends the carrier's signed `call.hangup`, because in production Telnyx sends that teardown event. This stand-in is noted in the test code and is a limit of this suite: the carrier's own teardown timing is not reproduced.

## Running

Run the full suite from the repository root:

```sh
bash scripts/e2e-compose.sh
```

Support is limited to one run per Docker host at a time. The Compose project name is unique per run, but the subnet `172.30.0.0/24`, the static IPs and the image tags are fixed, so the subnet must be free before a run starts. Reports go to a temporary directory that is removed on exit. On failure it prints the gate summary and the compose logs, then tears the stack down with its volumes.

`scripts/verify-local.sh` runs this script in its default `--full` mode, in the `compose-e2e` stage (`--stage compose-e2e`), which is also what required CI runs as the `verify (compose-e2e)` job. The `--quick` mode skips it. Both modes also run these checks on the e2e-tagged code in the `lint` stage: `bash -n scripts/e2e-compose.sh`, `go vet -tags e2e ./e2e/...`, `golangci-lint run --build-tags e2e ./e2e/...` and `gosec -tags e2e ./e2e/...` (without `-quiet`, so a load or type error fails the stage).

For local debugging, `E2E_MAIN_RUN` replaces the regular expression used for the main phase:

```sh
E2E_MAIN_RUN='^TestErrors$' bash scripts/e2e-compose.sh
```

A subset run fails the gate by design. The gate requires every line in `required-scenarios.txt`, so any scenario the subset omits is reported as missing, and the later phases depend on the main phase's handoff. Use a subset run to iterate on one scenario, then run the full suite before relying on the result.

Opt-in performance measurement runs on the same stack with `scripts/perf-compose.sh`. It is not part of the gate. See [performance.md](performance.md). For how this stage fits the wider qualification ladder, see [product-qualification.md](product-qualification.md).

## Phases

The script runs these steps in order:

1. **main**: `TestBoundaries`, `TestConcurrencyIsolation`, `TestErrors`, `TestJourney`, `TestJourneyNoRecord`, `TestJourneyOutcomeRefused` and `TestCleanup`, in one process. `TestCleanup` runs last. It reads the run-user list from `sut-state` and counts calls from the server, so it does not depend on process memory.
2. **prepare (detached)**: `TestRecoveryPrepare` runs as a detached `sut` container, `compose run -d --no-deps --name <project>-prepare`. It places one realtime call, drives it to active with media open, and writes the held call's ids to the handoff. It prints a ready line, then keeps reading the held call's signed media stream until the server drops it. It records `stream_dropped_at` in the handoff and exits 0. If the stream is still open at its deadline, it exits nonzero.
3. **kill**: once the ready line appears (bounded wait), the script writes the kill instant (UTC RFC3339Nano) to `sut-state` as `kill-at.txt`, then sends SIGKILL to `callharbor` while the prepare sut still holds the stream. Both instants come from the host clock, which the containers share on a Linux Docker engine; the check assumes Linux and GNU `date`. It then waits, bounded, for the prepare container to exit and collects its `test2json` output. A nonzero exit fails the run. The prepare container is removed on every exit path.
4. **restart**: the script restarts the `callharbor` container with `docker start`. It does not use `compose start`, because that re-runs `init`, which refuses a populated secrets volume.
5. **recovery**: `TestRecoveryAfterKill`. It waits for `/readyz` through the proxy, asserts the handoff shows `stream_dropped_at`, asserts the kill instant is not after the drop, and asserts the drop was a websocket close or EOF (`stream_dropped_kind`). Then it checks the held call's state after restart. It also runs `voice_connections_closed` and `dials_resolved`, so the voice connection for the held call must be closed after the kill.

The wait bounds are `E2E_PREPARE_READY_TIMEOUT` (default 90 s) and `E2E_PREPARE_EXIT_TIMEOUT` (default 120 s). Phase patterns can be overridden with `E2E_MAIN_RUN`, `E2E_PREPARE_RUN` and `E2E_RECOVERY_RUN`. Every sut invocation runs with `-test.timeout`, which defaults to `E2E_SUT_TEST_TIMEOUT=10m`. The observed phase runtime is about 40 s warm, so the 10-minute floor is far above it.

## Required scenarios and the gate

`e2e/required-scenarios.txt` lists one line per required test or subtest, in the form `<phase> <TestName[/subtest]>`. Blank lines and `#` comments are ignored.

After all phases run, the gate reads each phase's `test2json` report. A line passes only if its test has a `pass` action in that phase's report. The gate fails if any listed test has a `fail` action, a `skip` action (a skip counts as a failure), or no action at all. The gate checks only pass or fail. The reason strings are asserted inside each test.

Adding a test means adding its line to `required-scenarios.txt` and including it in the phase's pattern in `scripts/e2e-compose.sh`. A test outside the list is run but not required.

## Scenarios

- **Journey** (`TestJourney`): profile setup, OAuth grant, `make_call`, signed call flow, transcript and recording, for the realtime and live protocols. The task outcome is checked per protocol: realtime must record `success`; live records `unknown` with the `assessment_unsupported` reason, because the live protocol has no outcome assessment.
- **Errors** (`TestErrors`): dial rejection, no answer, media drop on each protocol, and incompatible protocol combinations.
- **Boundaries** (`TestBoundaries`): unsigned and bad-signature webhooks, a replayed webhook, MCP without a token, a revoked token, unauthenticated REST, and a media stream with a bad signature.
- **Concurrency and isolation** (`TestConcurrencyIsolation`): two users, three concurrent calls across both protocols. Each call gets its own transcript and recording, its agent audio appears only on its own stream, and the other user gets `not_found`.
- **Cleanup** (`TestCleanup`): all calls are terminal, all voice connections are closed, the Telnyx simulator recorded no unexpected request, and every dial has a matching hangup or terminal call.
- **No recording** (`TestJourneyNoRecord`): a call placed with `record:false` by a user who has opted in to recording. The recording metadata and audio endpoints return 404, and `get_call` reports `recording_available` false. Per the API contract, `record` is a request, and it never enables recording without the owner's opt-in.
- **Structured outcome failure** (`TestJourneyOutcomeRefused`): the callee refuses, and the model reports a failed outcome with an unmet criterion. The call must record `task_outcome` `failed` with the `callee_refused` reason in its task assessment. Realtime only.
- **Caller audio** (inside `TestJourney`): each caller frame carries a sequence tag in its low mu-law bits, so every frame is distinct. The provider's decoded appends must contain at least 90% of the sent frames, in send order. The tag keeps loud frames loud and quiet frames quiet. The app's PCMU decode and re-encode is exact for every tagged frame.
- **Transcript order** (inside `TestJourney`): sequence numbers strictly increase. Start times are checked per speaker only. Cross-speaker order is not a product guarantee, because fragments are placed on the provider timeline.
- **Recovery** (`TestRecoveryPrepare`, `TestRecoveryAfterKill`): the detached prepare sut holds the media stream across the SIGKILL, and the server must drop it. After restart, the handoff must show `stream_dropped_at`, the held call must end with the restart reason, and its voice connection and every dial must be resolved (`voice_connections_closed`, `dials_resolved`).

## Product behaviour the suite pins

These are the current observed behaviours. The suite asserts them so that a change is noticed, not because they are endorsed as final design.

- A replayed signed webhook returns 200 and changes nothing. The receipt deduplicates on `(provider, provider_event_id)`, so the second delivery is accepted and silently dropped. Unsigned and bad-signature webhooks return 401 and change nothing.
- `make_call` checks telephony readiness but not AI profile connectivity. An unverified AI profile can still place a call. The call goes `ending`, then `ended`, with reason `ai_dial_failed`. It does not fall back to the other protocol. This is current behaviour pinned for change detection; it is not a product decision.
- A provider-side media drop ends the call with reason `media_failed`.
- A Telnyx stream loss (a dropped stream or a `streaming.stopped`/`streaming.failed` event) ends a still-live call with `media_failed` only after the `StreamLossGrace` (3 s), when no `call.hangup` has arrived. The grace is asserted by the `internal/app` tests, not by the compose suite. The compose journeys send `call.hangup` well inside the grace, so they do not exercise it.
- After a restart with a live call, the call stays `ending` until the carrier's `call.hangup` arrives. Recovery moves the call to `ending` with `restart_reconciled` and sends the REST hangup at once. The reconcile sweep that would complete the call without a carrier event is not part of this run.

## Not verified

The suite does not verify:

- live Telnyx, including its real webhook delivery, call control, and media behaviour;
- the real OpenAI Realtime or GPT-Live services, including their protocol changes;
- real reverse proxies or gateways beyond the pinned Caddy configuration in this stack;
- real network conditions: NAT, packet loss, jitter, or real codec quality;
- paid behaviour, rate limits, or billing of any provider.

Results from this suite show that CallHarbor behaves correctly against the simulators. They are not evidence about the live services.
