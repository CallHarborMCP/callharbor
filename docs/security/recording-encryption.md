# Recording encryption

This document describes how CallHarbor stores call recordings on disk. It states what the code does. It is not a formal security proof.

## What is stored

A recording is a two-channel, 16-bit PCM file of one call. Channel 0 is the remote party and channel 1 is the agent audio that was played. Each recording is one `.chrec` file under the data directory, and one `recordings` row in SQLite. Recordings are written only for calls whose owner has opted in and whose call requested recording (see `docs/operations/calls-telnyx.md`).

The file is never plaintext on disk. A WAV file is produced only in memory, when an authorized request reads the audio.

## Keys

- The master key comes from the installation's secret configuration (`CALLHARBOR_MASTER_KEY_FILE` or `CALLHARBOR_MASTER_KEY`), and is versioned. `internal/secrets` holds the keyring.
- Each recording has its own 32-byte random salt, stored in the plaintext file header.
- The per-recording key is derived with HKDF-SHA256 from the master key at the recording's `key_version`, the salt, and the domain-separation label `callharbor recording file key v1`. The derived key is never stored. It is recomputed when the file is read.
- A recording records the `key_version` it was written with. Reads use that version, so a keyring that holds more than one version can read older files.

## File format

The file has a plaintext header, then encrypted segments.

- **Header** (`recording.HeaderSize` bytes): an 8-byte magic `CHRECv01`, the 4-byte big-endian `key_version`, the 32-byte salt, the 4-byte big-endian sample rate, one channel-count byte (always 2), and the 4-byte segment size (always 16 KiB).
- **Segments**: AES-256-GCM in STREAM form. Every non-final segment holds exactly 16 KiB of plaintext. The final segment may be shorter, including empty.
- **Nonce** (12 bytes): a big-endian segment counter, then one flag byte. The flag is `0` for a non-final segment, `1` for the final segment the writer seals, and `2` for an empty final segment that recovery or reseal seals after an authenticated prefix. Flags `1` and `2` are valid only on the last segment, and `2` is never valid elsewhere. A file truncated at a segment boundary therefore cannot pass as complete, and segments cannot be reordered. A flag-`2` reseal can repeat at the same counter, when recovery or a second reseal runs on an already resealed file. That reuses a nonce only with identical plaintext (empty), the same key and the same associated data, so the output bytes are identical and no keystream is reused with different data. Flag `1` and flag `2` differ in the nonce, so a writer final and a resealed final never share one.
- **Associated data**: the magic, the header, the recording id and the owner id, each separated by a zero byte. A file moved to another recording or owner fails authentication.

Because each segment is authenticated on its own, a read can decrypt any segment without reading the whole file. Range reads of the audio use this.

## Access and failure

- Files are created with mode `0600`. The recording directory for each owner is created with mode `0700` and is re-chmodded on creation.
- Every decryption check is an AES-GCM tag check. A corrupted, truncated, moved or re-keyed file fails the tag check. The reader returns an error and never returns the unauthenticated bytes.
- If a read fails after the HTTP response has started, the REST handler aborts the connection. The client sees a truncated download and no success status for the rest of the body. This is documented in `docs/operations/api.md`.
- If no master key is configured, the audio read returns `unavailable` (`internal/service/recording.go`) and nothing is decrypted. The metadata endpoint does not decrypt and still answers. Retention deletes expired recording files without decrypting them, so it still runs without a key.

## Crash recovery

A recording row is written as `recording` when the call starts. If the process stops before the recorder finishes, the row stays in `recording` and the file is left as written.

At startup, `callstream.RecoverInterrupted` settles those rows. It:

1. Opens each file and checks its header. It then walks the segments and authenticates each one in order.
2. Checks for a complete file first. If the last authenticated segment is a final one (the writer's flag, or a previous reseal's), the file is complete. Only bytes after it are trimmed, and the audio is not resealed.
3. Otherwise a torn tail (a short segment that is not a final) is truncated. A full-size segment after the first that fails authentication is damage. The file keeps the authenticated prefix before it and the rest is dropped, because a crash can only leave a shorter tail, so a full-size failure is real damage.
4. Seals the authenticated prefix with an empty resealed final segment (flag 2) at the next counter and fsyncs. The reader accepts it, and the audio stays readable.
5. Closes the row. A recovered row with audio is `partial`, including after damage. A row with no recoverable audio, or a file that is missing, is `failed`. Every recovered row gets the `recovered_after_restart` quality flag, and a damaged row also gets `recording_damaged`. A `failed` row is never served.

A file whose first segment does not authenticate under the configured key (a wrong or rotated master key, an unknown key version, a bad header, or damage to segment 0) is left as it is. Its row stays `recording` and is logged, so a later start with the right key can settle it. A row whose stored path does not match its id is skipped and not finalized.

Damage after segment 0 settles the row as `partial` with two flags: `recovered_after_restart`, and `recording_damaged`, which says the audio ends where the damage starts. Recovery also logs one warning with the recording id, the bytes kept and the bytes discarded. The log carries no content and no paths.

When more than one segment's worth of bytes follows the damage, the damage is not a torn tail. Those bytes may be authentic audio that cannot be read past the damaged segment. Recovery then copies the original file to `<id>.chrec.damaged` in the same directory, mode `0600`, and syncs the copy before it truncates the working file. The copy is never served. The retention sweep removes it together with its recording, once the recording expires (see [retention.md](../operations/retention.md)). A torn tail of one segment or less is truncated without a copy.

Cost of the recovery search: the walk authenticates each full segment once. The torn window, or the first damaged segment, is searched for a final by trying every length up to one segment with two flags, so that step is roughly `SegmentSize × 2` AEAD opens. It runs at most once per recovery, so the cost is bounded by one segment and does not grow with the file.

A recording whose writer failed during a live call is resealed the same way when the call finishes. Its byte count is the authenticated PCM, and it is `partial` with `write_failed`. If nothing authenticates, it is `failed`.

If no master key is configured, recovery cannot authenticate anything. It leaves the rows and files untouched, logs one warning with the number of unsettled rows, and returns 0. Nothing is finalized or deleted in that case.

## Rotation

`callharbor rotate-key --new-key-file <path>` moves every complete and partial recording to the next key version, offline. The procedure is in [secrets.md](../operations/secrets.md#rotation).

For each recording the rotation authenticates the file under the key its header names, then:

- if the file is still at the old version, streams its plaintext through the old reader into a new file under the new key: a fresh random salt, the same sample rate and channel layout, and the same segment structure. The new file is written and fsynced in the same directory, renamed over the original, and the directory is fsynced;
- sets the row's `key_version` to the new version. Byte count, duration and status do not change.

The file header is the source of truth, so a crash between the rename and the row update is resumed without a second rewrite. Recordings in `recording` block the rotation until the startup sweep settles them.

Failed recordings that still have a file, and `.chrec.damaged` copies, are left under the old key. The server does not serve them and restore does not verify them. The retention purge removes them. A deleted row has no file, so there is nothing to rotate or leave behind.

Replacing the master key file without running the rotation makes every existing recording unreadable. A recording that does not authenticate under the configured key is left in `recording` by the startup sweep, and its file is not modified, so the original key can restore access. The server refuses to start while a rotation marker exists, and refuses a configured key that does not match the rotated database.

## Retention and deletion

Each recording has an `expires_at`, set from the owner's effective recording retention when the recording is finalized. A change to the owner's retention recomputes `expires_at` for their finalized recordings. The retention sweep runs at startup and then every `CALLHARBOR_RETENTION_INTERVAL`. It removes a recording's `.chrec` file and its `.damaged` copy once `expires_at` has passed, or once the recording is older than the installation maximum. The row then becomes `deleted`. The row keeps its byte count, duration and digest while its call is retained. Once the call's transcript window has also passed, the whole call is purged, and the `deleted` row goes with it.

The sweep deletes files only. It does not decrypt them and does not need the master key. It never deletes a recording that is still in progress. Orphan recording files with no row are removed after 24 hours.

Expired recordings remain in backups taken before they expired, until those backups are pruned. A restore removes anything already expired at its first startup. See [retention.md](../operations/retention.md) and [backup-restore.md](../operations/backup-restore.md).

## Limits

- The encryption protects files at rest on the host. It does not protect against a process or operator that can read the master key and the data directory together.
- The writer queue holds 256 plaintext chunks (`writerQueue` in `internal/recording/recorder.go`), about 5 s of audio at the nominal rate of one 20 ms frame per chunk. This is an estimate, because chunk sizes can vary. A disk stall long enough to fill the queue stops the recorder for the rest of the call, sets `backpressure`, and the row finalizes `partial`. The call itself keeps running. Audio written before the stall stays in the file, and the file closes normally.
- Recording metadata (`recordings` table, quality flags, byte counts, timestamps) is stored in SQLite without application-level encryption.
- The key derivation and AEAD are standard primitives from the Go standard library. This document has not been independently audited.
