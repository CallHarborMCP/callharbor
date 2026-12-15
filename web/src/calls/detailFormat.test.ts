import { describe, expect, it } from "vitest";
import { causeLabel, channelNote, eventLabel, flagLabel, reasonLabel } from "./detailFormat";

describe("reasonLabel", () => {
  // The voice model's own voicemail report is not a confirmed voicemail. The
  // label must say the model reported it, and must not read as a plain fact.
  it("labels a model-reported voicemail as the model's report", () => {
    expect(reasonLabel("voicemail_reported")).toBe("The voice model reported voicemail");
  });

  // Codes come from the server. Inherited Object keys must not leak as labels.
  it("does not treat inherited object keys as known labels", () => {
    expect(reasonLabel("constructor")).toBe("Reason recorded");
    expect(eventLabel("constructor")).toBe("Constructor");
    expect(flagLabel("constructor")).toBe("constructor");
  });
});

describe("causeLabel", () => {
  it("names the provider speech start in plain words", () => {
    expect(causeLabel("provider_speech_start")).toBe("Recipient started speaking");
  });

  it("numbers a local caller turn", () => {
    expect(causeLabel("caller_turn:1")).toBe("Recipient turn 1");
    expect(causeLabel("caller_turn:12")).toBe("Recipient turn 12");
  });

  it("returns any other value unchanged rather than hiding it", () => {
    expect(causeLabel("caller_turn:0")).toBe("caller_turn:0");
    expect(causeLabel("caller_turn:04")).toBe("caller_turn:04");
    expect(causeLabel("something_new")).toBe("something_new");
  });
});

describe("channelNote with server-supplied channel names", () => {
  // The layout comes from the server as strings. Inherited keys must not become channel names.
  it("names an unknown or inherited channel as unknown instead of printing function source", () => {
    expect(channelNote(["constructor", "__proto__"])).toBe("Left channel: unknown · Right channel: unknown");
  });
});
