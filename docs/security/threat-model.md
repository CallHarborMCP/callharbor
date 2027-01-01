# Threat model

This is a threat model of CallHarbor as of commit `14be243`. It describes the controls in the code, the tests that exercise them, and what remains open. It is a repository review, not a penetration test or an independent audit.

## Scope and method

- **Scope:** the single Go process (REST API, MCP endpoint, OAuth 2.1 authorization server, signed-in web UI, Telnyx webhook and media endpoints, outbound provider clients, call recorder, SQLite storage, backup and restore), the Docker image, and the operator-supplied reverse proxy, host, master key file and configuration.
- **Method:** a code review. Each risk is mapped to the file that implements the control and to the automated tests that exercise it. Test names below were checked to exist in the repository.
- **Fix verification:** each fixed finding is recorded with the regression coverage for its reported failure and boundary, judged against the expected behavior. A test added to confirm existing behaviour is marked as coverage, not as a fix.
- **Separate suites:** the end-to-end suites that need Docker or a browser (`TestBoundaries`, `TestConcurrencyIsolation` in `e2e/`) are run by the full verification command in `AGENTS.md`.

## Assets

- Telnyx and AI provider API keys, encrypted at rest with AES-256-GCM under the master key.
- The master key, OAuth access and refresh tokens, and browser session credentials.
- Call recordings (encrypted segments) and transcripts.
- Phone numbers, call briefs and account metadata (personal data).
- The audit trail, and the integrity of outbound calls (no duplicate dials).

## Actors

- **Anonymous internet client:** reaches the proxy, OAuth, webhook and media endpoints.
- **Signed-in user:** owns profiles, calls and recordings; may hold a grant to use another owner's profile.
- **Administrator:** manages users and installation settings, and may read another user's content only with a stated reason, which is audited.
- **Remote MCP or OAuth client:** an application acting for a user with a bearer token.
- **Telnyx and AI providers:** trusted only for their authenticated protocol messages. Their payloads are untrusted data.
- **Callee and speech content:** untrusted input to the model and to parsers.
- **Operator and host:** configure the proxy, host, key file, backups and private-network allowlist. A compromised host is out of scope.

## Trust boundaries

1. Internet to reverse proxy to the application listener. TLS terminates at the proxy. Forwarded client addresses are honoured only from configured trusted proxies (`internal/clientip`).
2. Browser to the session API. Session cookies plus a CSRF header on mutating routes.
3. MCP or OAuth client to the authorization server and resource. PKCE and audience-bound bearer tokens.
4. Telnyx to the webhook and media endpoints. Signed raw bodies and a timestamp window.
5. Application to outbound provider endpoints. The SSRF policy is applied when each connection is dialled.
6. Application to disk (recordings, backups, key file) and to SQLite.
7. Operator configuration and secrets (master key, `CALLHARBOR_AI_PRIVATE_NETWORKS`).

## Per-risk table

Test names are functions in this repository. Packages are given where a name is not unique.

| Risk | Control (file) | Tests | Residual risk / decision |
| --- | --- | --- | --- |
| **OAuth code flow and PKCE** | PKCE S256 required; plain and unknown methods refused (`internal/oauth/authorize.go`) | `TestAuthorizeRequiresPKCEChallenge`, `TestAuthorizeRejectsPlainPKCEMethod`, `TestAuthorizeRejectsUnknownPKCEMethodWithoutDefaulting`, `TestTokenWrongVerifierDoesNotBurnCode` | Standard protocol risks. |
| **Redirect URI, resource, issuer** | Registered redirect must match; resource indicator required (`authorize.go`, `token.go`) | `TestAuthorizeRejectsUnregisteredRedirectWithoutRedirect`, `TestAuthorizeRejectsFragmentRedirectWithoutRedirect`, `TestAuthorizeRejectsWrongResource`, `TestTokenRejectsRedirectURIMismatch`, `TestTokenRejectsWrongResource` | None known. |
| **Authorization code** | Single use; reuse revokes the tokens issued from it (`token.go`) | `TestCodeReuseFailsAndRevokesIssuedTokens`, `TestParallelCodeExchangeHasExactlyOneWinner`, `TestExpiredCodeRejected`, `TestDecisionIsSingleUse` | None known. |
| **Refresh token rotation and reuse** | Rotation on use; a spent token presented again revokes the whole grant family (`token.go`, `oauth.reuse_detected` audit action) | `TestFullFlowWithX2OAuthClient` (reuse refused with 400, family revoked; lines 167 and 175), `TestRevokedRefreshTokenRejectedWithoutReuseMarking`, `TestRefreshRejectsScopeEscalation`, `TestRefreshRejectsForeignClient`, `TestRefreshExpiresAfterThirtyDays`, `TestDeactivatedUserCannotRefresh` | Refresh tokens last 30 days. |
| **Consent** | Decision bound to the signed-in user, single use, requests expire after 10 minutes; decision needs a CSRF token (`consent.go`, `consent_api.go`) | Real route: `TestOAuthE2EConsentAPIRequiresSessionAndCSRF` (`internal/app/oauth_e2e_test.go`; a decision POST without CSRF gets 403). Unit coverage: `TestDecisionIsSingleUse` (`internal/oauth/flow_test.go`), `TestExpiredAuthRequestCannotBeDecided`, `TestDecisionForUnknownRequestIsNotFound`, `TestConsentRefusedForDeactivatedUser`, `TestConsentViewHasNoVerifiedDomainForDynamicClient` (`internal/oauth/consent_api_test.go`). `TestDecisionNeedsCSRF` (`consent_api_test.go`) exercises only the mux with a stub authenticator that always refuses; it does not test the production CSRF check. | Consent phishing remains possible. See *Consent analysis (F5)*. The consent screen (`web/src/oauth/ConsentScreen.tsx`, lines 171 to 207) shows a verified domain only when `metadata_document` is true, and labels other clients "(unverified)". |
| **Client identity (CIMD, dynamic registration)** | Metadata fetched through the SSRF policy; redirects not followed; body size bounded; cache and registrations capped (`cimd.go`, `register.go`) | `TestCIMDDialPolicyRefusesZonedAddress`, `TestCIMDDefaultPolicyBlocksLoopbackFetch`, `TestCIMDRedirectIsNotFollowed`, `TestCIMDOversizedDocumentIsRejected`, `TestCIMDNegativeCacheStaysBounded`, `TestRegisterGlobalCapRefusesNewClients`, `TestRegisterRateLimitThenRecovery`, `TestRegisterRejectsSecretAuthMethod` | A dynamic client is identified only by its self-declared name. The consent screen labels it unverified. |
| **Bearer tokens on MCP and REST** | Audience and scope checked; revoked and inactive users rejected (`resource.go`) | `TestBearerWrongAudienceIsInvalid`, `TestBearerInsufficientScopeIs403WithRequiredScope`, `TestInactiveUserBearerIsRejectedWithGrantLive`, `TestBearerQueryTokenIsIgnored` | A token in a query string is ignored. |
| **Telnyx webhook signature, replay, dedupe** | Ed25519 over `timestamp\|body`; five-minute tolerance (`DefaultTolerance`); in-memory replay cache of up to 100,000 entries; receipts keyed by provider event ID (`internal/telephony/telnyx/signature.go`, `ingress.go`, `internal/storage/webhook.go`) | `TestVerifyWebhookNegative` (missing, stale, future, millisecond and malformed cases), `TestVerifyWebhookReplay`, `TestIngressRejectsUnsignedTamperedAndStaleWithoutStateChange`, `TestIngressRejectsOversizedBody`, `TestIngressAcceptsSignedWebhookOnce`, `TestIngressRedeliveryAfterStoreReopenIsNoop`; `TestBoundaries` subtests `unsigned_webhook`, `bad_signature_webhook`, `replayed_webhook` | After a restart the in-memory replay cache is empty. A redelivered event is then stopped by its stored receipt (`TestIngressRedeliveryAfterStoreReopenIsNoop`). |
| **Media WebSocket authentication** | The Telnyx media handshake is verified by `VerifyMediaHandshake` over the exact stream URL, query included (`internal/telephony/telnyx/signature.go`, called from `mediaserver.go` and `stream.go`). The per-call stream token is an HMAC of the call ID (`NewTokens`, `Token`, `Valid` in `internal/callstream/tokens.go`). Unsigned and mismatched handshakes are refused | `TestMediaEndpointRejectsUnsignedHandshake`, `TestMediaEndpointHTTPRejectWithoutSignature` (`internal/telephony/telnyx/mediaserver_test.go`), `TestVerifyMediaHandshakeVector` (`signature_test.go`), `TestDialMediaRejectsChangedURL` (`internal/telephony/telnyx/telnyxfake/stream_test.go`), `TestIdleStreamTimesOut` (`internal/telephony/telnyx/stream_test.go`), `TestMediaRejectsWrongTokenAsNotFound` and `TestMediaRejectsForeignControlIDAndFailsCall` (`internal/app/call_reject_test.go`) | The stream token is part of the dial URL. `TestAccessLogNeverRecordsStreamToken` (`internal/server/server_test.go`) uses a stub route and proves only that the logging middleware records the route pattern, not the path. It does not test the production media handler. |
| **SSRF: AI endpoints** | Checked on the resolved address at dial time. Default refuses loopback, private, link-local, CGNAT, multicast, unspecified, discard, site-local and documentation ranges. Embedded-IPv4 ranges (NAT64, 6to4, Teredo, IPv4-compatible `::/96`, SIIT `::ffff:0:0:0/96`) are refused under every policy, including `AllowPrivate` and the allowlist. The operator allowlist (`CALLHARBOR_AI_PRIVATE_NETWORKS`) has minimum prefix lengths (IPv4 /8, IPv6 /16), refuses any entry that contains an embedded-IPv4 range (`internal/config/config.go`, which mirrors the realtime list), and so cannot make those addresses dialable. Redirects are refused (`internal/realtime/ssrf.go`, `internal/config/config.go`) | `TestEndpointPolicyClassifiesAddresses`, `TestEndpointPolicyRefusesTranslationDestinationsEvenWhenAllowlisted` (`internal/realtime/review138_ssrf_test.go`), `TestLoadAIPrivateNetworksRefusesTranslationPrefixes` (`internal/config/review138_config_test.go`), `TestEndpointPolicyAlwaysRefusesUnspecifiedAndMulticast`, `TestEndpointPolicyAllowPrefixesIsNarrow`, `TestEndpointPolicyRefusesZonedAddresses`, `TestEndpointPolicyDNSRebindingRefused`, `TestSSRFPolicyBlocksPrivateDialAtConnectTime`, `TestSSRFPolicyRefusesRedirects`, `TestSSRFErrorDoesNotLeakAddress` | An allowlisted private endpoint is reachable by design. |
| **SSRF: CIMD fetch** | Same `Allowed` logic through `policyControl` (`internal/oauth/cimd.go`). CIMD builds `realtime.EndpointPolicy{AllowPrivate: opts.allowPrivate}` with no prefix allowlist, so `CALLHARBOR_AI_PRIVATE_NETWORKS` does not reach CIMD fetches. The blocklist and translation refusals apply to both | `TestCIMDDialPolicyRefusesZonedAddress`, `TestCIMDDefaultPolicyBlocksLoopbackFetch` | Shares the blocklist with AI endpoints, so the SIIT, `::/96` and other IPv6 additions apply to both. |
| **Tenant isolation (REST, MCP, recordings, profiles, admin)** | Owner scope comes from the authenticated actor. Foreign and missing resources return the same not-found response. Admin reads of another user's content need a reason of 3 to 200 characters and are audited (`internal/service`, `internal/api`) | `TestV1RecordingForeignAndMissingAreIdenticalNotFound`, `TestIDORDeniesCrossUserAccess`, `TestTelephonyCrossUserIsNotFound`, `TestCrossTenantReferencesAreRejected`, `TestAdminRoutesRefuseNonAdminWithDeniedRow`, `TestAIGranteeCannotMutateOrReadOwnerRoutes`, `TestConcurrencyIsolation` (e2e) | Administrators can read any user's content. This is audited, not prevented. |
| **Path traversal: recording storage** | Owner and recording IDs limited to `[A-Za-z0-9_-]`, 1 to 64 characters; the stored path must match the ID layout (`internal/recording/open.go`, `internal/service/recording.go`) | `TestPathRejectsUnsafeIDs` (coverage, see F9), `TestOpenRecordingAudioRejectsPathOutsideIDLayout` | None known. |
| **Path traversal: backup and restore** | Manifest paths must be relative and clean, with no `..`, `\`, NUL, absolute or empty segment. Unlisted files are refused. Each file is checked against its manifest SHA-256 (`internal/backup/manifest.go`, `restore.go`) | `TestRestoreRefusesPathTraversalInManifest`, `TestValidManifestPathRejectsUnsafeForms` (coverage, see F8), `TestRestoreRefusesUnlistedFile`, `TestRestoreRefusesNonEmptyTarget` | None known. |
| **Recording Range requests** | Range parsing is left to `http.ServeContent`; the reader is bounded to the recording's plaintext length; a tampered segment fails closed (`internal/api/recording.go`, `internal/recording/stream.go`) | `TestV1RecordingAudioAdversarialRangeHeaders` (coverage, see F7: no 500, body within file size, one audit row per request), `TestV1RecordingAudioUnsatisfiableRangeIs416`, `TestV1RecordingAudioRangeSpansSegmentBoundary`, `TestStreamTamperFailsClosed`, `TestAdminOpenRecordingAudioRejectsTamperedFile`, `TestRecordingEndToEnd` (`internal/app`) | Every request in the adversarial Range test is audited. |
| **Disk use from recordings** | Bounded recorder writer queue (256 chunks, `writerQueue`); a write failure ends the recording as partial and keeps the authenticated prefix; files are created exclusively with mode 0600 (`internal/recording/recorder.go`, `stream.go`, `open.go`) | `TestRecorderBackpressureMakesPartialAndKeepsCall`, `TestRecorderWriteFailureMakesPartialAndKeepsCall`, `TestFailedWriterResealsAuthenticatedPrefix`, `TestWriterRefusesToOverwriteExistingFile`, `TestWriterFilePermissions` | **No per-user or global storage quota** (F2). Sample rates are 8 to 48 kHz, 16-bit stereo. One hour is about 110 MiB at 8 kHz and about 660 MiB at 48 kHz, before encryption overhead. Operators must size the volume and enable retention. |
| **Master key and secret encryption** | AES-256-GCM. Ciphertext bound to row ID, owner and purpose (`aad`). Key read from a file (`CALLHARBOR_MASTER_KEY_FILE`) or environment variable (`CALLHARBOR_MASTER_KEY`) (`internal/secrets/secrets.go`) | `TestSealUsesFreshNonce`, `TestOpenRejectsTamperAndBindingChanges`, `TestOpenRejectsWrongKeyVersionAndShortNonce`, `TestRotationDecryptsOldVersionAndWritesNew`, `TestLoadMasterKeyFailsClosed`, `TestKeyNeverAppearsInErrors`, `TestServiceDetectsRowMovedBetweenOwners`, `TestCreateWithoutMasterKeyFailsClosed` | **Key-file permissions are not checked** (F3). Key rotation is offline (`callharbor rotate-key`) and resumable; the key is never stored in the database (F10). |
| **Secret redaction** | Profile APIs are write-only for secrets; diagnostics show no secret or path (`internal/api`, `internal/aiprofile`) | `TestTelephonyCRUDRoundTripNeverReturnsSecret`, `TestGetProfilesReturnsOnlyNonSecretFieldsForOwner`, `TestDiagnosticsHasNoSecretOrPath`, `TestAPIErrorIsTypedAndRedacted`, `TestDialAPIErrorDoesNotLeakKey`, `TestAuditRecordsActionsWithoutSecrets` | Keeping secrets out of new log lines depends on code review. |
| **Session cookies, CSRF, response headers** | Session cookie `HttpOnly`, `Secure`, `SameSite=Strict`; OIDC binding cookie `callharbor_oidc_binding` `HttpOnly`, `Secure`, `SameSite=Lax`, scoped to the callback path; CSRF token on mutating session routes; `Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` (`internal/identity/http.go`, `oidc_http.go`, `internal/server/server.go`) | `TestHTTPSetupLoginAndSessionCookieFlags`, `TestSecurityHeadersOnEveryResponse`, `TestTelephonyWritesRequireCSRF`, `TestSecretAPIRequiresCSRFOnWrite`, `TestRESTPolicyWriteNeedsAdminAndCSRF` | **The application sets no `Strict-Transport-Security` header.** Operators set it at the proxy (F6). |
| **Trusted proxies and client address** | Forwarded addresses are used only from configured trusted proxies; the rightmost untrusted address is chosen (`internal/clientip`) | `TestClientIPTrustedProxyPicksRightmostUntrusted`, `TestClientIPWithoutTrustedProxyUsesPeer`, `TestClientIPTwoClientsBehindOneProxyGetSeparateKeys` | A wrong trusted-proxy setting moves rate-limit and lockout keys. This is an operator responsibility. |
| **Login brute force** | Per-username lock after 5 failures and per-IP lock after 50, in a 15-minute window, lasting 15 minutes (`internal/identity/service.go`). Responses are the same for wrong and unknown users | `TestLoginThrottlesPerUsernameAndLocksOut`, `TestLoginThrottlesPerIPAcrossUsernames`, `TestIPLockoutDeniesFailuresButNotCorrectCredentials`, `TestLoginFailuresAreIndistinguishable`, `TestHTTPLoginThrottleReturns429` | **Accepted** (F4). A locked username is denied even with the correct password for up to 15 minutes. |
| **Resource and DoS limits** | Body size limits; registration and authorization rate limits; bounded CIMD cache and mirror; bounded replay cache; bounded recorder queue; ring timeout and time limit within accepted range (`internal/oauth`, `internal/callworker`) | `TestAuthorizeRateLimitReturns429WithoutRedirect`, `TestRegisterRejectsOversizedBody`, `TestCIMDMirrorCapRefusesNewDocumentsButKeepsKnownOnes`, `TestDialSendsRingTimeoutFromInstallationPolicy`, `TestTelnyxTimeLimitClampsToAcceptedRange` | Limits are per process and per client address. They do not cap total disk use (F2). |
| **Duplicate provider calls** | Each dial carries a command ID that is reused on retry; a hangup during dial ends exactly the returned control ID; recovery never redials (`internal/callworker`) | `TestDialRetryReusesCommandIDForTelnyxIdempotency`, `TestHangupDuringDialSendsExactlyOneHangupToReturnedControlID`, `TestRecoverNeverRedialsButDialsQueuedOnce`, `TestSQLitePoisonCallDoesNotBlockAnotherCall` | None known. |

## Findings

| # | Finding | Severity | Disposition |
| --- | --- | --- | --- |
| F1 | The SSRF blocklist lacked the deprecated IPv4-compatible `::/96`, SIIT `::ffff:0:0:0/96` (RFC 2765, RFC 6145), discard-only `100::/64`, site-local `fec0::/10` and documentation `3fff::/20` ranges. `::7f00:1` (loopback), `::a9fe:a9fe` (link-local metadata address), `::ffff:0:a00:1` (10.0.0.1) and `::ffff:0:7f00:1` (127.0.0.1) were allowed. The SIIT addresses are not unmapped by `netip.Addr.Unmap`, so they were not caught by the IPv4 checks. | Severity is a judgement, not measured. For the SIIT case, a host or gateway that translates these addresses could reach an embedded private IPv4 address, so the defect is treated as medium. For the other ranges it is low defense in depth, since they are not expected to route on current stacks. | **Fixed.** `100::/64`, `fec0::/10` and `3fff::/20` are in `blockedPrefixes` in `internal/realtime/ssrf.go`. The embedded-IPv4 ranges `::/96` and SIIT `::ffff:0:0:0/96` are in `translationPrefixes`, which is refused under every policy, including `AllowPrivate` and the operator allowlist. `::1` lies inside `::/96`, and `Allowed` exempts it so that `AllowPrivate` keeps admitting loopback (pinned by `TestEndpointPolicyClassifiesAddresses`). Tests: `TestEndpointPolicyClassifiesAddresses` (blocked cases `100::1`, `fec0::1`, `3fff::1`), `TestEndpointPolicyRefusesTranslationDestinationsEvenWhenAllowlisted` (`internal/realtime/review138_ssrf_test.go`: `::7f00:1`, `::a9fe:a9fe`, `::ffff:0:a00:1`, `::ffff:0:7f00:1` refused under the default policy, `AllowPrivate`, and allowlists naming the prefix, including `::/96` and `::ffff:0:0:0/96`) and `TestLoadAIPrivateNetworksRefusesTranslationPrefixes` (`internal/config/review138_config_test.go`: `::/96` and `::ffff:0:0:0/96` entries fail at startup). Before the change, the translated cases under `AllowPrivate` and the allowlists, and both config entries, failed; the blocked-only cases failed before the prefix was added. After the change all pass. Public IPv6 (`2606:4700:4700::1111`) remains allowed. |
| F2 | Recordings have no per-user or global storage quota. | Low to medium. Operator-controlled disk; retention bounds growth. | **Accepted residual risk.** Documented above with per-hour sizes. |
| F3 | The master-key file's permissions are not checked. A key readable by other host users is accepted. | Medium (host level). | **Accepted, operator responsibility.** Mounted secrets often use modes other than 0400, so a check would reject some valid deployments. `docs/operations/secrets.md` tells operators to use `chmod 0400`. |
| F4 | A locked username is denied even with the correct password for up to 15 minutes. This allows targeted lockout. | Low. | **Accepted, deliberate.** It is the brute-force control. Behaviour is unchanged. Covered by `TestLoginThrottlesPerUsernameAndLocksOut`. |
| F5 | Consent requests are not bound to the browser that created them. | Low. See *Consent analysis*. | **Accepted, documented.** |
| F6 | The application sets no `Strict-Transport-Security` header. | Low, depends on the proxy. | **Accepted.** Operators set HSTS at the TLS proxy; guidance is in [docker.md](../operations/docker.md#http-strict-transport-security). The app still sets no header. |
| F7 | The recording Range path could return an amplified or unbounded body, or a 500. | Informational. | **No defect found.** Coverage test, not a fix: `TestV1RecordingAudioAdversarialRangeHeaders`. It checks that multi-range and suffix requests never return a 500 or a body larger than the bound set for each case, that malformed and overflowing values return 416, and that each request is audited. |
| F8 | The manifest path validator's rejection branches (backslash, NUL, absolute, `.`, empty segment) need direct tests beyond `..`. | Informational. | **No defect found.** Coverage test, not a fix: `TestValidManifestPathRejectsUnsafeForms`. |
| F9 | Recording path IDs need direct tests for traversal forms. | Informational. | **No defect found.** Coverage tests, not a fix: `TestPathRejectsUnsafeIDs` and `TestPathAcceptsIDAlphabetInsideDataDir`. |
| F10 | Replacing the master key without re-encrypting stored rows makes secrets and recordings unreadable. | Medium (operations). | **Mitigated.** `callharbor rotate-key --new-key-file` re-encrypts secrets and complete/partial recordings offline. It is resumable from a marker, refuses while the server runs or calls and recordings are in progress, and leaves failed/deleted rows and `.damaged` copies under the old key (documented in `docs/operations/secrets.md#rotation`). |

### Consent analysis (F5)

The consent request ID is an opaque token with a `cho_q_` prefix, 32 bytes (256 bits) of randomness (`newOpaque`, `tokenBytes = 32`). It expires after 10 minutes and can be decided once. The consent screen reads it through a session-authenticated API, and the decision needs a CSRF token, so another site cannot approve on the user's behalf.

The request is not bound to the browser that created it. An attacker who creates an authorization request for their own client can send the consent URL to a victim. If the victim signs in and approves, the authorization code is delivered to the redirect URI registered by the attacker's client. The attacker already holds the PKCE verifier for that request, so the code is usable. This is standard consent phishing. It is the same outcome as sending the victim any `/authorize` link, and the server cannot tell those apart.

Evidence for the CSRF control on the decision route is `TestOAuthE2EConsentAPIRequiresSessionAndCSRF` (`internal/app/oauth_e2e_test.go`), which exercises the real server. Mitigations in place: the consent screen names the client. The API returns `client_host` only from a verified metadata document, and `ConsentScreen.tsx` shows a domain as verified only when `metadata_document` is true. Other clients are labelled "(unverified)" (`TestConsentViewHasNoVerifiedDomainForDynamicClient` covers the API side). The decision is bound to the signed-in user, and a deactivated user cannot consent (`TestConsentRefusedForDeactivatedUser`).

Disposition: this is an accepted residual risk of the OAuth consent model, and it is documented here. It does not grant an attacker any capability the victim has not approved. No exploitable defect was found in this analysis.

## Architecture boundaries

**What is proven**

- The call-engine lifecycle runs against a non-Telnyx transport and a non-provider session. `internal/voice` tests drive `voice.RunWith` with `fakeBridge` (implements `voice.AudioBridge`) and `fakeSession` (implements `realtime.Session`). These are in-memory fakes with no WebSocket and no carrier. The tests cover provider close, disconnect, provider error, bridge failure and caller audio forwarding (`TestRunClosesCleanlyOnProviderClose`, `TestRunDisconnectIsNotCleanClose`, `TestRunProviderErrorEndsCall`, `TestRunPropagatesBridgeFailures`, `TestRunForwardsCallerAudioUntilCancelled`).
- The engine does not import telephony or provider packages. `TestEngineHasNoTelephonyOrProviderImports` checks this with `go list -deps`.
- Per-protocol contract tests run audio, barge-in and close against provider simulators: `TestRealtimeCallContract` and `TestLiveCallContract` (`internal/voice/contract_test.go`).
- `TestAlternateAdapterBoundary` (`internal/voice/contract_test.go`) checks that a live profile fails closed on a realtime endpoint and that an unregistered protocol returns `realtime.ErrNoAdapter`.
- Adding a voice protocol needs a capability entry in `realtime.For` and an entry in `Dialers`. It does not need a change to the engine.

**Telephony-side coupling**

- `callworker.Dialer` uses Telnyx-shaped types: `Dial(ctx, telnyx.DialParams) (telnyx.DialResult, error)`. A second carrier must map to these types or change `callworker`'s dial interface. That is a small type change in `callworker`, not a rewrite of the call lifecycle.
- `callworker.Hanger` uses plain strings (`Hangup(ctx, callControlID, commandID string)`), so it has no Telnyx type dependency.
- `callworker` tests drive the lifecycle with fake `Dialer` and `Hanger` implementations (`fakeDialer`, `scriptHanger`, `recordingHanger`). They make no Telnyx HTTP calls.
- `voicecall` and `callstream` are Telnyx media glue. A second carrier would replace them, not reuse them.

No test-only carrier adapter exists.

## Dependency license review

Reproduce with:

```sh
mise exec -- go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./cmd/callharbor | sort -u
```

At commit `14be243` the build graph has 36 third-party modules (`go list -deps`, excluding the main module). Each has a LICENSE file in the module cache. Identification was done by reading each LICENSE header:

- **MIT:** `bmatcuk/doublestar/v4`, `cespare/xxhash/v2`, `dustin/go-humanize`, `go-chi/chi/v5`, `google/jsonschema-go`, `rs/cors`, `segmentio/asm`, `segmentio/encoding`.
- **ISC:** `coder/websocket`.
- **Unlicense (public domain dedication):** `muhlemmer/gu`.
- **BSD-3-Clause:** `google/uuid`, `gorilla/securecookie`, `muhlemmer/httpforwarded`, `remyoudompheng/bigfft`, `yosida95/uritemplate/v3`, `zitadel/schema`, `golang.org/x/{crypto,oauth2,sync,sys,text,time}`, `modernc.org/{sqlite,libc,mathutil,memory}`.
- **Apache-2.0:** `go-jose/go-jose/v4`, `go-logr/logr`, `go-logr/stdr`, `zitadel/oidc/v3`, `go.opentelemetry.io/otel`, `.../otel/log`, `.../otel/metric`, `.../otel/trace`, `go.opentelemetry.io/auto/sdk`.
- **Apache-2.0 with transition notice:** `modelcontextprotocol/go-sdk` v1.9.1. Its LICENSE says that code contributed under MIT stays MIT and new code is Apache-2.0. Both are permissive.

No copyleft or non-commercial license was found among these modules.

The web runtime (`web/`, production dependencies only, from `cd web && npm ls --omit=dev --all`) has `react` 19.3.1 and `react-dom` 19.3.1, both MIT, and the transitive `scheduler` 0.28.0, MIT.

## Maintainability review

- **Boundaries:** the voice engine and recording package are protocol-neutral, with explicit interfaces. `EndpointPolicy` is one type shared by AI endpoints and CIMD fetches.
- **Known debt:** rotation leaves failed/deleted rows and `.damaged` copies under the old key until retention removes them (F10); `callworker.Dialer` carries Telnyx dial types (`Hanger` does not); the recording storage quota is missing (F2).
- **Verification:** `scripts/verify-local.sh --quick` is the fast local check named in `AGENTS.md`. The full command adds the Docker and browser end-to-end suites.

## Open items

- Recording storage quota or per-user limit (F2).
- Master-key file permission check, or continued documentation as operator responsibility (F3).
- Telephony-side coupling: `callworker.Dialer` uses Telnyx dial types (see *Architecture boundaries*). A second carrier would need a type change or adapter in `callworker`.

## Assurance case

This section gives the security argument behind the threat model. It is a repository review, not an independent audit. Each row names the code and tests that were checked to exist at this commit.

### Security claims

The claims follow `.agents/SECURITY.md` and [overview.md](overview.md). Trust boundaries are in [Trust boundaries](#trust-boundaries), and each control's tests are in the [per-risk table](#per-risk-table).

1. Only an authenticated, authorized actor can read or change a user's profiles, calls, recordings, transcripts and secrets. Cross-user access is refused as not-found, and cross-user administrator reads need a stated reason and are audited.
2. Stored provider secrets and recordings are encrypted with AES-256-GCM under a master key kept outside the database and configuration. Secret values are not returned by the telephony or profile APIs.
3. Inbound provider traffic is accepted only when its signature or handshake verifies, and each provider event is applied at most once.
4. Outbound requests to user-configured endpoints cannot reach non-public addresses unless the operator explicitly allows them.
5. A call is not dialed twice for one request: retries reuse the provider command ID (`TestDialRetryReusesCommandIDForTelnyxIdempotency`), and a call whose provider ID was not recorded after a restart is never redialed.

Claims 1–5 are supported by the tests listed in the [per-risk table](#per-risk-table). They are not guarantees for a misconfigured host or proxy, which is out of scope.

### Saltzer and Schroeder principles

| Principle | Implementation | Tests |
| --- | --- | --- |
| Least privilege | Audience- and scope-bound bearer tokens; `user` and `admin` roles; the container runs as the distroless `nonroot` user, UID 65532 (`Dockerfile`, `USER nonroot:nonroot`) | `TestBearerWrongAudienceIsInvalid`, `TestBearerInsufficientScopeIs403WithRequiredScope`, `TestActorRequireEnforcesIdentityAndScope` |
| Fail-safe defaults | Recording is off until opt-in; private AI endpoints are blocked; trusted proxies are none unless configured; an invalid key stops startup (`internal/secrets`, `internal/clientip`) | `TestLoadMasterKeyFailsClosed`, `TestCreateWithoutMasterKeyFailsClosed`, `TestClientIPWithoutTrustedProxyUsesPeer`, `TestCIMDDefaultPolicyBlocksLoopbackFetch` |
| Complete mediation | Every request is checked on each access: session or bearer, CSRF for writes, owner scope in the service layer, and the SSRF policy at dial time | `TestRESTPolicyWriteNeedsAdminAndCSRF`, `TestAIProfileRejectsForeignSecret`, `TestCrossUserWritesAreNotFound`, `TestIDORDeniesCrossUserAccess` |
| Economy of mechanism | REST handlers and MCP tools call one service layer (`internal/service`); AES-GCM from the Go standard library is the one encryption construction for secrets and recordings | `TestInactiveUserBearerIsRejectedWithGrantLive` |
| Open design | The design and algorithms are public (`.agents/SECURITY.md`, this file); security depends on keys, not on secrecy of the code | Crypto from the Go standard library and `golang.org/x/crypto/argon2` |
| Separation of privilege | Admin content reads need a reason and are audited; the OAuth consent decision needs the signed-in user and a CSRF token; the master key is supplied separately from the data | `TestAdminContentBodiesMatchOwnerAndAreAudited`, `TestOAuthE2EConsentAPIRequiresSessionAndCSRF` |
| Least common mechanism | Per-user state is scoped by the actor, not shared globally; each recording has its own file and key context | `TestServiceDetectsRowMovedBetweenOwners`, `TestWriterFilePermissions` |
| Psychological acceptability | Profile secrets are entered once and never shown again; the operator setup is a documented guided path (`docs/operations/docker.md`) | `TestTelephonyCRUDRoundTripNeverReturnsSecret`, `TestGetProfilesReturnsOnlyNonSecretFieldsForOwner` |

The last row is a judgement, and it is not a usability study. The operator guide and the first-admin wizard are the evidence.

### OWASP Top 10 (2021)

| Category | Countering controls | Tests | Residual risk or open item |
| --- | --- | --- | --- |
| A01 Broken access control | Owner scope, admin reason and audit, bearer audience, CSRF on writes | `TestIDORDeniesCrossUserAccess`, `TestAIGranteeCannotMutateOrReadOwnerRoutes`, `TestSecretAPIRequiresCSRFOnWrite` | Admin reads of another user's content are allowed with a reason (by design) |
| A02 Cryptographic failures | AES-256-GCM with fresh nonces and bound AAD; Argon2id passwords; Ed25519 webhook verification | `TestSealUsesFreshNonce`, `TestOpenRejectsTamperAndBindingChanges`, `TestBadSignatureIsRejectedBeforeAnyWrite` | Master-key rotation is offline and resumable (`callharbor rotate-key`, F10); key-file permissions are not checked (F3) |
| A03 Injection | Parameterized SQL (`?` placeholders in `internal/storage`); strict JSON decoding (`DisallowUnknownFields`) in most request decoders | `TestAIProfileRoundTripIsOwnerScoped`, `TestRegisterRejectsOversizedBody` | Checked by code search and tests, not by a dedicated injection scanner |
| A04 Insecure design | Threat model with per-risk tests; fail-closed startup; bounded queues and caches | `TestRecorderBackpressureMakesPartialAndKeepsCall`, `TestCIMDMirrorCapRefusesNewDocumentsButKeepsKnownOnes` | Recording storage quota (F2) |
| A05 Security misconfiguration | Distroless nonroot image; the Compose file publishes the port on `127.0.0.1` only; security headers on every response; fail-closed master-key loading. The application itself listens on `CALLHARBOR_LISTEN_ADDR` (default `:8080`) | `TestSecurityHeadersOnEveryResponse`, `TestHTTPSetupLoginAndSessionCookieFlags` | HSTS is not set by the app (F6); proxy hardening is the operator's responsibility |
| A06 Vulnerable and outdated components | Renovate with 0-day vulnerability updates, `govulncheck`, `npm audit`, Dependabot alerts, dependency review, grype image scan | `govulncheck` and `npm audit` run in `scripts/audit-dependencies.sh` (`mise run audit`), on a daily schedule in `vulnerabilities.yml`, and before a release is first published. `dependency-review` in `required.yml` fails pull requests that add a runtime, development or unknown-scope dependency with an advisory of severity low or higher (the action default is `fail-on-severity: low`; the job sets `fail-on-scopes: runtime, development, unknown`, so new development dependencies are checked too). `vulnerabilities.yml` also scans the published image with grype and fails on a fixable high or critical finding | Advisory response depends on upstream fixes; see [dependency monitoring](openssf-readiness.md) |
| A07 Identification and authentication failures | Argon2id; per-username and per-IP login throttling; PKCE S256; refresh-token rotation with reuse detection | `TestLoginThrottlesPerUsernameAndLocksOut`, `TestLoginThrottlesPerIPAcrossUsernames`, `TestCodeReuseFailsAndRevokesIssuedTokens` | Login lockout can be used for denial of service against a known username |
| A08 Software and data integrity failures | Telnyx webhook signatures; media handshake; SHA-256 manifest checks on restore; release attestations checked by `scripts/verify-release-artifacts.sh` | `TestIngressAcceptsSignedWebhookOnce`, `TestMediaEndpointHTTPRejectWithoutSignature`, `TestRestoreRefusesPathTraversalInManifest` | Release attestation checks are run against published releases (see [openssf-readiness.md](openssf-readiness.md)); they are not Go unit tests |
| A09 Security logging and monitoring failures | Audit rows for admin reads, grant use and refresh reuse; logs omit secrets and paths | `TestDiagnosticsHasNoSecretOrPath`, `TestAdminContentBodiesMatchOwnerAndAreAudited` | No alerting or log-based intrusion detection is built in |
| A10 Server-side request forgery | Dial-time address policy on AI endpoints and CIMD fetches; embedded IPv4 ranges refused; redirects not followed | `TestCIMDDefaultPolicyBlocksLoopbackFetch`, `TestCIMDDialPolicyRefusesZonedAddress`, `TestAIValidatePrivatePolicyByOwner` | Operator-allowed private networks (`CALLHARBOR_AI_PRIVATE_NETWORKS`) are an intended exception |

Open items from [Open items](#open-items) apply to this table.
