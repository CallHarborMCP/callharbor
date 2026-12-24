import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { CallDetailView } from "./CallDetailView";
import { buildBrief, buildCall, buildEvents, buildRecording, buildTranscript, buildTurn, jsonResponse } from "./detailTestData";
import type { Fidelity } from "./detailApi";
import { requestedUrls, stubRoutes, type Routes } from "./detailFetchStub";

const CALL = "/api/v1/calls/call_7Q2K9";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

/** Routes every detail endpoint to a sensible default. Tests override what they care about. */
function defaults(overrides: Routes = {}): Routes {
  return {
    [CALL]: jsonResponse(200, buildCall()),
    [`${CALL}/brief`]: jsonResponse(200, buildBrief()),
    [`${CALL}/events`]: jsonResponse(200, buildEvents([])),
    [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([])),
    [`${CALL}/recording`]: jsonResponse(200, buildRecording()),
    ...overrides,
  };
}

function renderCall(callId = "call_7Q2K9") {
  render(<CallDetailView callId={callId} />);
}

describe("CallDetailView page", () => {
  it("shows the existing facts, adds Language from the brief, and links back to the calls list", async () => {
    stubRoutes(defaults());
    renderCall();

    const facts = await screen.findByRole("region", { name: "Call facts" });
    expect(within(facts).getByText("Dental office")).toBeInTheDocument();
    expect(within(facts).getByText("+14155550111")).toBeInTheDocument();
    expect(within(facts).getByText("2 min 32 s")).toBeInTheDocument();
    expect(within(facts).getByText("Confirmed USD 1.25")).toBeInTheDocument();
    expect(within(facts).getByText("Ended", { selector: ".ch-badge" })).toBeInTheDocument();
    expect(await within(facts).findByText("en-US")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to calls" })).toHaveAttribute("href", "/calls");
  });

  it("shows 'Pending assessment' in facts when no outcome is recorded", async () => {
    stubRoutes(defaults({ [CALL]: jsonResponse(200, buildCall({ task_outcome: null })) }));
    renderCall();
    const facts = await screen.findByRole("region", { name: "Call facts" });
    expect(within(facts).getByText("Pending assessment")).toBeInTheDocument();
  });

  it("shows 'Call not found' for a missing or foreign call, without an error alert", async () => {
    stubRoutes({ [CALL]: jsonResponse(404, { error: { code: "not_found" } }) });
    renderCall();
    expect(await screen.findByText("Call not found.")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows the page error with Retry, and Retry loads the call again", async () => {
    let attempt = 0;
    stubRoutes({
      [CALL]: () => {
        attempt += 1;
        return attempt === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, buildCall());
      },
      [`${CALL}/brief`]: jsonResponse(200, buildBrief()),
      [`${CALL}/events`]: jsonResponse(200, buildEvents([])),
      [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([])),
      [`${CALL}/recording`]: jsonResponse(200, buildRecording()),
    });
    renderCall();

    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("region", { name: "Call facts" })).toBeInTheDocument();
  });

  it("names each section with an h2 and puts the secondary sections in the side column", async () => {
    stubRoutes(defaults());
    renderCall();
    await screen.findByRole("region", { name: "Call facts" });
    for (const name of ["Outcome", "Transcript", "Recording", "Brief", "Timeline", "Technical details"]) {
      expect(screen.getByRole("heading", { level: 2, name })).toBeInTheDocument();
    }
    const side = screen.getByRole("complementary", { name: "More about this call" });
    expect(within(side).getByRole("region", { name: "Brief" })).toBeInTheDocument();
    expect(within(side).getByRole("region", { name: "Timeline" })).toBeInTheDocument();
    expect(within(side).getByRole("region", { name: "Technical details" })).toBeInTheDocument();
  });

  it("keeps the brief, timeline and technical details collapsed until they are opened", async () => {
    stubRoutes(defaults());
    renderCall();
    await screen.findByRole("region", { name: "Call facts" });
    for (const name of ["Brief", "Timeline", "Technical details"]) {
      const details = screen.getByRole("region", { name }).querySelector("details");
      expect(details, name).not.toBeNull();
      expect(details).not.toHaveAttribute("open");
    }
    // The transcript and the outcome are the primary content, so they are never inside a disclosure.
    expect(screen.getByRole("region", { name: "Transcript" }).closest("details")).toBeNull();
    expect(screen.getByRole("region", { name: "Outcome" }).closest("details")).toBeNull();
  });

  it("loads each section on its own, so a failed section does not block the others", async () => {
    stubRoutes(defaults({ [`${CALL}/events`]: jsonResponse(500, { error: { code: "internal" } }) }));
    renderCall();

    const timeline = await screen.findByRole("region", { name: "Timeline" });
    expect(await within(timeline).findByRole("alert")).toHaveTextContent("Something went wrong. Try again.");
    // The brief still loads and shows.
    expect(await screen.findByText("Move the cleaning appointment to next week.")).toBeInTheDocument();
  });
});

describe("brief", () => {
  it("shows the full brief, including a 20,000-character field and its end marker", async () => {
    const long = `${"Keep the sentence going. ".repeat(800)}END-OF-BRIEF-MARKER`;
    expect(long.length).toBeGreaterThanOrEqual(20000);
    stubRoutes(defaults({ [`${CALL}/brief`]: jsonResponse(200, buildBrief({ brief: { ...buildBrief().brief!, context: long } })) }));
    renderCall();

    const brief = await screen.findByRole("region", { name: "Brief" });
    expect(await within(brief).findByText((text) => text.includes("END-OF-BRIEF-MARKER"))).toBeInTheDocument();
    const block = within(brief).getByText((text) => text.includes("END-OF-BRIEF-MARKER"));
    expect(block.textContent).toBe(long);
    expect(within(brief).queryByRole("button", { name: /show more|show full/i })).not.toBeInTheDocument();
  });

  it("numbers the success criteria from 1 and keeps the list in order", async () => {
    stubRoutes(defaults());
    renderCall();
    const brief = await screen.findByRole("region", { name: "Brief" });
    const list = await within(brief).findByRole("list", { name: "Success criteria, numbered from 1" });
    const items = within(list).getAllByRole("listitem");
    expect(items.map((item) => item.textContent)).toEqual([
      "Appointment booked for next week.",
      "Confirmation number read back.",
    ]);
  });

  it("shows the version and sha256 as an immutable record, in Technical details", async () => {
    stubRoutes(defaults());
    renderCall();
    const technical = await screen.findByRole("region", { name: "Technical details" });
    expect(await within(technical).findByText(/Immutable record/)).toHaveTextContent(`version 1`);
    expect(within(technical).getByText("a".repeat(64))).toBeInTheDocument();
  });

  it("says the brief was removed by retention when it is unavailable", async () => {
    stubRoutes(defaults({ [`${CALL}/brief`]: jsonResponse(200, { call_id: "call_7Q2K9", available: false, version: null, sha256: null, brief: null }) }));
    renderCall();
    const brief = await screen.findByRole("region", { name: "Brief" });
    expect(await within(brief).findByText("This call's brief was removed by retention.")).toBeInTheDocument();
  });

  it("shows a brief section error with Retry, without hiding the page", async () => {
    let attempt = 0;
    stubRoutes(
      defaults({
        [`${CALL}/brief`]: () => {
          attempt += 1;
          return attempt === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, buildBrief());
        },
      }),
    );
    renderCall();
    const brief = await screen.findByRole("region", { name: "Brief" });
    fireEvent.click(within(await within(brief).findByRole("alert")).getByRole("button", { name: "Retry" }));
    expect(await within(brief).findByText("Move the cleaning appointment to next week.")).toBeInTheDocument();
  });
});

describe("task outcome", () => {
  const assessment = {
    reason_codes: ["alternative_accepted", "criteria_unmet"],
    source: "voice_session" as const,
    assessed_at: "2026-11-30T14:07:50Z",
    evidence: [
      { kind: "transcript_turn" as const, seq: 4, criterion: 1, met: true, speaker: "callee" as const, fidelity: "played" },
      { kind: "transcript_turn" as const, seq: 6, criterion: 2, met: false, speaker: "assistant" as const, fidelity: "played" },
      { kind: "call_event" as const, seq: 9, code: "hangup_requested" },
    ],
  };

  it("shows the outcome, the human reason, the source and the assessed time, with raw codes in Technical details", async () => {
    stubRoutes(defaults({ [CALL]: jsonResponse(200, buildCall({ details: { ...buildCall().details, task_assessment: assessment } })) }));
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });
    expect(within(outcome).getByText("Partial success")).toBeInTheDocument();
    expect(within(outcome).getByText(/Reported by the voice session/)).toBeInTheDocument();
    expect(within(outcome).getByText("An alternative was accepted")).toBeInTheDocument();
    // The raw reason code is not in the outcome panel; it is in Technical details.
    expect(within(outcome).queryByText("alternative_accepted")).toBeNull();
    const assessed = outcome.querySelector("time");
    expect(assessed).toHaveAttribute("dateTime", "2026-11-30T14:07:50.000Z");
    const technical = screen.getByRole("region", { name: "Technical details" });
    expect(within(technical).getByText("alternative_accepted")).toBeInTheDocument();
    expect(within(technical).getByText("hangup_requested")).toBeInTheDocument();
  });

  it("names the criterion with its text from the brief, and marks met and not met", async () => {
    stubRoutes(defaults({ [CALL]: jsonResponse(200, buildCall({ details: { ...buildCall().details, task_assessment: assessment } })) }));
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });
    expect(await within(outcome).findByText("Appointment booked for next week.", { exact: false })).toBeInTheDocument();
    expect(within(outcome).getByText("Met")).toBeInTheDocument();
    expect(within(outcome).getByText("Not met")).toBeInTheDocument();
  });

  it("says not assessed yet when there is no outcome", async () => {
    stubRoutes(defaults({ [CALL]: jsonResponse(200, buildCall({ task_outcome: null, details: { ...buildCall().details, task_assessment: null } })) }));
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });
    expect(within(outcome).getByText(/Not assessed yet/)).toBeInTheDocument();
  });

  it("explains a failed outcome and an unknown outcome in plain words", async () => {
    stubRoutes(defaults({ [CALL]: jsonResponse(200, buildCall({ task_outcome: "failed" })) }));
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });
    expect(within(outcome).getByText(/did not meet its success criteria/)).toBeInTheDocument();
  });

  it("explains an unknown outcome", async () => {
    stubRoutes(defaults({ [CALL]: jsonResponse(200, buildCall({ task_outcome: "unknown" })) }));
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });
    expect(within(outcome).getByText(/not enough evidence/)).toBeInTheDocument();
  });

  it("moves focus to the transcript turn an evidence link names", async () => {
    stubRoutes(
      defaults({
        [CALL]: jsonResponse(200, buildCall({ details: { ...buildCall().details, task_assessment: assessment } })),
        [`${CALL}/transcript`]: jsonResponse(
          200,
          buildTranscript([buildTurn({ seq: 4, text: "Yes, Tuesday at ten works." }), buildTurn({ seq: 6, speaker: "callee", text: "No." })]),
        ),
      }),
    );
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });
    const link = await within(outcome).findByRole("link", { name: "Transcript turn 4" });
    expect(link).toHaveAttribute("href", "#turn-4");

    const turn = await screen.findByText("Yes, Tuesday at ten works.");
    const li = turn.closest("li");
    expect(li).toHaveAttribute("id", "turn-4");
    fireEvent.click(link);
    expect(li).toHaveFocus();
    expect(window.location.hash).toBe("");
  });

  it("moves focus to a transcript turn even while the brief and timeline are collapsed", async () => {
    stubRoutes(
      defaults({
        [CALL]: jsonResponse(200, buildCall({ details: { ...buildCall().details, task_assessment: assessment } })),
        [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([buildTurn({ seq: 4, text: "Still in the DOM." })])),
      }),
    );
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });
    const link = await within(outcome).findByRole("link", { name: "Transcript turn 4" });
    const li = (await screen.findByText("Still in the DOM.")).closest("li");
    fireEvent.click(link);
    expect(li).toHaveFocus();
    // The collapsed disclosures stay closed: the evidence link does not open them.
    expect(screen.getByRole("region", { name: "Brief" }).querySelector("details")).not.toHaveAttribute("open");
    expect(screen.getByRole("region", { name: "Timeline" }).querySelector("details")).not.toHaveAttribute("open");
  });

  it("explains a turn on a later page, and focuses it once Load more turns has loaded it", async () => {
    const later = { kind: "transcript_turn" as const, seq: 5, criterion: 1, met: true, speaker: "callee" as const, fidelity: "played" };
    stubRoutes(
      defaults({
        [CALL]: jsonResponse(200, buildCall({ details: { ...buildCall().details, task_assessment: { ...assessment, evidence: [later] } } })),
        [`${CALL}/transcript`]: (url) =>
          jsonResponse(
            200,
            url.searchParams.get("cursor") === "t2"
              ? buildTranscript([buildTurn({ seq: 5, text: "Later page turn." })])
              : buildTranscript([buildTurn({ seq: 1, text: "First page turn." })], { next_cursor: "t2" }),
          ),
      }),
    );
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });
    await screen.findByText("First page turn.");

    fireEvent.click(await within(outcome).findByRole("link", { name: "Transcript turn 5" }));
    const status = within(outcome).getByRole("status");
    expect(status).toHaveTextContent(/turn 5/);
    expect(status).toHaveTextContent(/not loaded yet/);
    expect(status).toHaveTextContent(/Load more turns/);

    fireEvent.click(within(screen.getByRole("region", { name: "Transcript" })).getByRole("button", { name: "Load more turns" }));
    const laterTurn = await screen.findByText("Later page turn.");
    expect(within(outcome).getByRole("status")).toBeEmptyDOMElement();

    fireEvent.click(within(outcome).getByRole("link", { name: "Transcript turn 5" }));
    expect(laterTurn.closest("li")).toHaveFocus();
    expect(window.location.hash).toBe("");
  });

  it("explains that a turn cannot be shown while the transcript loads, and again after it fails to load", async () => {
    let release: (response: Response) => void = () => undefined;
    const held = new Promise<Response>((resolve) => {
      release = resolve;
    });
    stubRoutes(
      defaults({
        [CALL]: jsonResponse(200, buildCall({ details: { ...buildCall().details, task_assessment: assessment } })),
        [`${CALL}/transcript`]: () => held,
      }),
    );
    renderCall();
    const outcome = await screen.findByRole("region", { name: "Outcome" });

    fireEvent.click(await within(outcome).findByRole("link", { name: "Transcript turn 4" }));
    expect(within(outcome).getByRole("status")).toHaveTextContent(/turn 4/);
    expect(within(outcome).getByRole("status")).toHaveTextContent(/still loading/);

    await act(async () => {
      release(jsonResponse(500, { error: { code: "internal" } }));
    });
    await waitFor(() => expect(within(outcome).getByRole("status")).toHaveTextContent(/did not load/));
    expect(within(outcome).getByRole("status")).toHaveTextContent(/Retry/);
  });
});

describe("timeline", () => {
  it("shows human labels, raw kinds, state and reason, with detail pairs", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/events`]: jsonResponse(
          200,
          buildEvents([
            {
              seq: 1,
              kind: "call.queued",
              state: "queued",
              reason_code: null,
              provider: null,
              correlation_id: null,
              occurred_at: "2026-11-30T14:05:00Z",
              detail: {},
            },
            {
              seq: 2,
              kind: "answered",
              state: "active",
              reason_code: null,
              provider: "telnyx",
              correlation_id: null,
              occurred_at: "2026-11-30T14:05:09Z",
              detail: { audible: true, played_ms: 1200, code: "ok" },
            },
          ]),
        ),
      }),
    );
    renderCall();
    const timeline = await screen.findByRole("region", { name: "Timeline" });
    expect(await within(timeline).findByText("Call queued")).toBeInTheDocument();
    expect(within(timeline).getByText("call.queued")).toBeInTheDocument();
    expect(within(timeline).getByText("Recipient answered")).toBeInTheDocument();
    expect(within(timeline).getByText("answered")).toBeInTheDocument();
    expect(within(timeline).getByText("Audible")).toBeInTheDocument();
    expect(within(timeline).getByText("yes")).toBeInTheDocument();
    expect(within(timeline).getByText("1200 ms")).toBeInTheDocument();
  });

  it("shows a generic label for an unknown kind", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/events`]: jsonResponse(200, buildEvents([{ seq: 1, kind: "vendor.weird_thing", state: null, reason_code: null, provider: null, correlation_id: null, occurred_at: "2026-11-30T14:05:00Z", detail: {} }])),
      }),
    );
    renderCall();
    const timeline = await screen.findByRole("region", { name: "Timeline" });
    expect(await within(timeline).findByText("Vendor weird thing")).toBeInTheDocument();
    expect(within(timeline).getByText("vendor.weird_thing")).toBeInTheDocument();
  });

  it("flags a failure and a provider error in text, not colour alone", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/events`]: jsonResponse(
          200,
          buildEvents([
            { seq: 1, kind: "provider.error", state: null, reason_code: null, provider: "telnyx", correlation_id: null, occurred_at: "2026-11-30T14:05:00Z", detail: {} },
            { seq: 2, kind: "call.failed", state: "failed", reason_code: "busy", provider: null, correlation_id: null, occurred_at: "2026-11-30T14:05:02Z", detail: {} },
            { seq: 3, kind: "hangup", state: "ended", reason_code: "hangup", provider: null, correlation_id: null, occurred_at: "2026-11-30T14:06:00Z", detail: {} },
          ]),
        ),
      }),
    );
    renderCall();
    const timeline = await screen.findByRole("region", { name: "Timeline" });
    expect(await within(timeline).findAllByText("Problem:")).toHaveLength(2);
    // A normal hangup is not flagged.
    const items = within(timeline).getAllByRole("listitem");
    expect(items[2]).not.toHaveClass("ch-timeline-item--problem");
  });

  it("loads the next page with Load more until the cursor is empty", async () => {
    const fetchMock = stubRoutes(
      defaults({
        [`${CALL}/events`]: (url) =>
          jsonResponse(
            200,
            url.searchParams.get("cursor") === "p2"
              ? buildEvents([{ seq: 2, kind: "answered", state: null, reason_code: null, provider: null, correlation_id: null, occurred_at: "2026-11-30T14:05:09Z", detail: {} }])
              : buildEvents([{ seq: 1, kind: "ringing", state: null, reason_code: null, provider: null, correlation_id: null, occurred_at: "2026-11-30T14:05:03Z", detail: {} }], { next_cursor: "p2" }),
          ),
      }),
    );
    renderCall();
    const timeline = await screen.findByRole("region", { name: "Timeline" });
    expect(await within(timeline).findByText("Ringing the recipient")).toBeInTheDocument();
    fireEvent.click(within(timeline).getByRole("button", { name: "Load more events" }));
    expect(await within(timeline).findByText("Recipient answered")).toBeInTheDocument();
    expect(within(timeline).queryByRole("button", { name: "Load more events" })).not.toBeInTheDocument();
    expect(requestedUrls(fetchMock)).toContainEqual(`${CALL}/events?cursor=p2`);
  });
});

describe("transcript", () => {
  it("renders each turn as a list item with its id, speaker and m:ss range", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/transcript`]: jsonResponse(
          200,
          buildTranscript([
            buildTurn({ seq: 1, speaker: "assistant", started_ms: 1000, ended_ms: 4000, text: "Hello there." }),
            buildTurn({ seq: 2, speaker: "callee", started_ms: 65000, ended_ms: 70000, text: "Speaking." }),
            buildTurn({ seq: 3, speaker: "system", started_ms: 0, ended_ms: null, text: "Connected." }),
          ]),
        ),
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    expect(await within(transcript).findByText("Hello there.")).toBeInTheDocument();
    expect(document.getElementById("turn-1")).toBeInTheDocument();
    expect(document.getElementById("turn-2")).toHaveTextContent("1:05–1:10");
    expect(document.getElementById("turn-1")).toHaveTextContent("0:01–0:04");
    expect(within(document.getElementById("turn-2")!).getByText("Recipient")).toBeInTheDocument();
    expect(within(document.getElementById("turn-3")!).getByText("System")).toBeInTheDocument();
  });

  it("shows each fidelity label as text", async () => {
    const fidelities = [
      ["interrupted_text_includes_unplayed", "Includes text that was not played"],
      ["playout_unconfirmed", "Playout unconfirmed"],
      ["not_played", "Not played"],
      ["provider_asr_approximate", "Approximate (speech recognition)"],
      ["unavailable", "Provenance unavailable"],
    ] as const;
    stubRoutes(
      defaults({
        [`${CALL}/transcript`]: jsonResponse(
          200,
          buildTranscript(fidelities.map(([fidelity], index) => buildTurn({ seq: index + 1, fidelity, text: `turn ${index + 1}` }))),
        ),
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    for (const [, label] of fidelities) {
      expect(await within(transcript).findByText(label, { exact: true, selector: ".ch-fidelity" })).toBeInTheDocument();
    }
  });

  // The server sends fidelity as a free string so that future values fall back. An inherited key
  // such as "__proto__" must not reach React as an object, and "constructor" must not render a function.
  it.each(["constructor", "__proto__"])("falls back to the unavailable explanation for the inherited fidelity %s", async (fidelity) => {
    stubRoutes(defaults({ [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([buildTurn({ fidelity: fidelity as Fidelity, text: "Odd." })])) }));
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    expect(await within(transcript).findByText("Provenance unavailable", { exact: true, selector: ".ch-fidelity" })).toBeInTheDocument();
    expect(within(transcript).getByText(/no record of what was played/)).toBeInTheDocument();
  });

  it("adds no note for a plain played turn, so its text is the whole row", async () => {
    stubRoutes(defaults({ [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([buildTurn({ seq: 1, text: "Clear." })])) }));
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    const turn = await within(transcript).findByText("Clear.");
    expect(turn.closest("li")?.querySelector(".ch-turn-note")).toBeNull();
    expect(within(transcript).queryByText(/Playout unconfirmed/)).not.toBeInTheDocument();
  });

  it("shows an estimated played time as an estimate, and an exact one as played to", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/transcript`]: jsonResponse(
          200,
          buildTranscript([
            buildTurn({ seq: 1, played_ms: 83000, played_is_estimate: true, text: "estimated" }),
            buildTurn({ seq: 2, played_ms: 12000, played_is_estimate: false, text: "exact" }),
          ]),
        ),
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    expect(await within(transcript).findByText("Played time estimated: 1:23")).toBeInTheDocument();
    expect(within(transcript).getByText("Played to 0:12")).toBeInTheDocument();
  });

  it("omits an exact played time that repeats the turn end, and keeps it when it differs, is estimated or has a fidelity note", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/transcript`]: jsonResponse(
          200,
          buildTranscript([
            // Range 0:01–0:06, played to 0:06: the same clock as the end, so the line would repeat it.
            buildTurn({ seq: 1, started_ms: 1000, ended_ms: 6000, played_ms: 6000, text: "repeats end" }),
            // Range 0:07–0:10, played to 0:09: a different moment, so it is shown.
            buildTurn({ seq: 2, started_ms: 7000, ended_ms: 10000, played_ms: 9000, text: "differs" }),
            // An estimate is always shown, even when it equals the end.
            buildTurn({ seq: 3, started_ms: 11000, ended_ms: 16000, played_ms: 16000, played_is_estimate: true, text: "estimate" }),
            // A fidelity caveat keeps the note, but the repeated played time is still left out.
            buildTurn({ seq: 4, started_ms: 17000, ended_ms: 20000, played_ms: 20000, fidelity: "playout_unconfirmed", text: "caveat" }),
          ]),
        ),
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    const turnNote = async (text: string) => (await within(transcript).findByText(text)).closest("li")?.querySelector(".ch-turn-note");
    expect(await turnNote("repeats end")).toBeNull();
    expect((await turnNote("differs"))?.textContent).toContain("Played to 0:09");
    expect((await turnNote("estimate"))?.textContent).toContain("Played time estimated: 0:16");
    const caveat = await turnNote("caveat");
    expect(caveat?.textContent).toContain("Playout unconfirmed");
    expect(caveat?.textContent).not.toContain("Played to");
  });

  it("marks partial turns and shows per-turn quality flags and the page banner", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/transcript`]: jsonResponse(
          200,
          buildTranscript([buildTurn({ finality: "partial", quality_flags: ["playout_unconfirmed"], text: "still going" })], {
            finalized: false,
            quality_flags: ["two_party_incomplete"],
          }),
        ),
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    expect(await within(transcript).findByText("Partial")).toBeInTheDocument();
    expect(within(transcript).getByText(/Transcript in progress/)).toBeInTheDocument();
    expect(within(transcript).getByText(/The conversation is incomplete on one side/)).toBeInTheDocument();
    expect(within(transcript).getByText("Playback could not be confirmed")).toBeInTheDocument();
  });

  it("keeps turn text with its line breaks, unclipped", async () => {
    const text = "First line.\nSecond line that is quite long.\n\nThird after a blank line.";
    stubRoutes(defaults({ [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([buildTurn({ text })])) }));
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    const body = await within(transcript).findByText((content) => content.startsWith("First line."));
    expect(body.textContent).toBe(text);
  });

  it("says no transcript was recorded when there are no turns", async () => {
    stubRoutes(defaults());
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    expect(await within(transcript).findByText("No transcript was recorded for this call.")).toBeInTheDocument();
  });

  it("loads more turns and keeps earlier ones", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/transcript`]: (url) =>
          jsonResponse(
            200,
            url.searchParams.get("cursor") === "t2"
              ? buildTranscript([buildTurn({ seq: 2, text: "Second page turn." })])
              : buildTranscript([buildTurn({ seq: 1, text: "First page turn." })], { next_cursor: "t2" }),
          ),
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    expect(await within(transcript).findByText("First page turn.")).toBeInTheDocument();
    fireEvent.click(within(transcript).getByRole("button", { name: "Load more turns" }));
    expect(await within(transcript).findByText("Second page turn.")).toBeInTheDocument();
    expect(within(transcript).getByText("First page turn.")).toBeInTheDocument();
  });

  it("shows a turn start as a seek button when a recording is playable, and seeks the player", async () => {
    stubRoutes(defaults({ [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([buildTurn({ seq: 1, started_ms: 65500, text: "Seek me." })])) }));
    const play = vi.fn(() => Promise.resolve());
    const pause = vi.fn();
    const originalPlay = HTMLMediaElement.prototype.play;
    const originalPause = HTMLMediaElement.prototype.pause;
    HTMLMediaElement.prototype.play = play as unknown as () => Promise<void>;
    HTMLMediaElement.prototype.pause = pause;
    try {
      renderCall();
      const recording = await screen.findByRole("region", { name: "Recording" });
      const audio = (await within(recording).findByLabelText("Call recording")) as HTMLAudioElement;
      const transcript = await screen.findByRole("region", { name: "Transcript" });
      const seek = await within(transcript).findByRole("button", { name: "Play recording from 1:05, assistant turn 1" });
      fireEvent.click(seek);
      expect(audio.currentTime).toBeCloseTo(65.5, 2);
      expect(play).toHaveBeenCalled();
    } finally {
      HTMLMediaElement.prototype.play = originalPlay;
      HTMLMediaElement.prototype.pause = originalPause;
    }
  });

  it("shows plain start times, not seek buttons, when no recording can play", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/recording`]: jsonResponse(404, { error: { code: "not_found" } }),
        [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([buildTurn({ seq: 1, started_ms: 2000, ended_ms: 5000 })])),
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    expect(await within(transcript).findByText("0:02", { exact: false })).toBeInTheDocument();
    expect(within(transcript).queryByRole("button", { name: /Play recording/ })).not.toBeInTheDocument();
  });

  it("shows a transcript section error with Retry", async () => {
    let attempt = 0;
    stubRoutes(
      defaults({
        [`${CALL}/transcript`]: () => {
          attempt += 1;
          return attempt === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, buildTranscript([buildTurn({ text: "Back." })]));
        },
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    fireEvent.click(within(await within(transcript).findByRole("alert")).getByRole("button", { name: "Retry" }));
    expect(await within(transcript).findByText("Back.")).toBeInTheDocument();
  });
});

describe("recording", () => {
  it("does not request metadata or audio when recording was off", async () => {
    const fetchMock = stubRoutes(defaults({ [CALL]: jsonResponse(200, buildCall({ details: { ...buildCall().details, record_requested: false, record_effective: false } })) }));
    renderCall();
    const recording = await screen.findByRole("region", { name: "Recording" });
    expect(within(recording).getByText("Recording was off for this call.")).toBeInTheDocument();
    expect(requestedUrls(fetchMock).some((url) => url.includes("/recording"))).toBe(false);
    expect(within(recording).queryByLabelText("Call recording")).not.toBeInTheDocument();
  });

  it("renders a native audio element from download_path, with duration and channel layout", async () => {
    stubRoutes(defaults());
    renderCall();
    const recording = await screen.findByRole("region", { name: "Recording" });
    const audio = (await within(recording).findByLabelText("Call recording")) as HTMLAudioElement;
    expect(audio.tagName).toBe("AUDIO");
    expect(audio).toHaveAttribute("controls");
    expect(audio).toHaveAttribute("preload", "metadata");
    expect(audio.getAttribute("src")).toBe(`${CALL}/recording/audio`);
    expect(within(recording).getByText("2:32")).toBeInTheDocument();
    expect(within(recording).getByText("Left channel: recipient · Right channel: assistant")).toBeInTheDocument();
  });

  it("offers a download link with the download attribute and ?download=1", async () => {
    stubRoutes(defaults());
    renderCall();
    const recording = await screen.findByRole("region", { name: "Recording" });
    const link = await within(recording).findByRole("link", { name: "Download recording" });
    expect(link).toHaveAttribute("download");
    expect(link.getAttribute("href")).toBe(`${CALL}/recording/audio?download=1`);
  });

  it("shows a clear partial warning and the human-readable quality flags", async () => {
    stubRoutes(
      defaults({
        [`${CALL}/recording`]: jsonResponse(200, buildRecording({ status: "partial", partial: true, quality_flags: ["caller_gap_filled", "write_failed"] })),
      }),
    );
    renderCall();
    const recording = await screen.findByRole("region", { name: "Recording" });
    expect(await within(recording).findByText("Partial recording.")).toBeInTheDocument();
    expect(within(recording).getByText("Gaps in the recipient's audio were filled")).toBeInTheDocument();
    expect(within(recording).getByText("Part of the recording could not be written")).toBeInTheDocument();
    // A partial recording still plays.
    expect(await within(recording).findByLabelText("Call recording")).toBeInTheDocument();
  });

  it("shows 'Recording in progress' with no player", async () => {
    stubRoutes(defaults({ [`${CALL}/recording`]: jsonResponse(200, buildRecording({ status: "recording", byte_count: 0, finalized_at: null })) }));
    renderCall();
    const recording = await screen.findByRole("region", { name: "Recording" });
    expect(await within(recording).findByText(/Recording in progress/)).toBeInTheDocument();
    expect(within(recording).queryByLabelText("Call recording")).not.toBeInTheDocument();
  });

  it("shows 'No recording is available' for a 404", async () => {
    stubRoutes(defaults({ [`${CALL}/recording`]: jsonResponse(404, { error: { code: "not_found" } }) }));
    renderCall();
    const recording = await screen.findByRole("region", { name: "Recording" });
    expect(await within(recording).findByText("No recording is available for this call.")).toBeInTheDocument();
    expect(within(recording).queryByLabelText("Call recording")).not.toBeInTheDocument();
  });

  it("shows 'Recordings are not available on this server.' for a 503", async () => {
    stubRoutes(defaults({ [`${CALL}/recording`]: jsonResponse(503, { error: { code: "unavailable" } }) }));
    renderCall();
    const recording = await screen.findByRole("region", { name: "Recording" });
    expect(await within(recording).findByText("Recordings are not available on this server.")).toBeInTheDocument();
  });

  it("shows a recording section error with Retry", async () => {
    let attempt = 0;
    stubRoutes(
      defaults({
        [`${CALL}/recording`]: () => {
          attempt += 1;
          return attempt === 1 ? jsonResponse(500, { error: { code: "internal" } }) : jsonResponse(200, buildRecording());
        },
      }),
    );
    renderCall();
    const recording = await screen.findByRole("region", { name: "Recording" });
    fireEvent.click(within(await within(recording).findByRole("alert")).getByRole("button", { name: "Retry" }));
    expect(await within(recording).findByLabelText("Call recording")).toBeInTheDocument();
  });
});

describe("events and transcript paging do not interfere", () => {
  it("keeps the transcript usable while a timeline request is still pending", async () => {
    let release: () => void = () => undefined;
    const pending = new Promise<void>((resolve) => {
      release = resolve;
    });
    stubRoutes(
      defaults({
        [`${CALL}/events`]: async () => {
          await pending;
          return jsonResponse(200, buildEvents([]));
        },
        [`${CALL}/transcript`]: jsonResponse(200, buildTranscript([buildTurn({ text: "Still here." })])),
      }),
    );
    renderCall();
    const transcript = await screen.findByRole("region", { name: "Transcript" });
    expect(await within(transcript).findByText("Still here.")).toBeInTheDocument();
    await act(async () => {
      release();
    });
    await waitFor(() => expect(screen.getByRole("region", { name: "Timeline" })).toBeInTheDocument());
  });
});
