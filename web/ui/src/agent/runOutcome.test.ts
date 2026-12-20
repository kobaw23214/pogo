import { describe, expect, it } from "vitest";
import { reachesSettings, runOutcome, transportCause } from "./runOutcome";
import type { RetryNotice } from "./useAgentStream";

const retry = (extra: Partial<RetryNotice> = {}): RetryNotice => ({ attempt: 2, max: 7, delayMs: 4000, reason: "503 Service Unavailable", kind: "status", status: 503, serverDelay: false, at: 0, ...extra });
const idle = { active: false, retry: null, lastRetry: null };

describe("what the end of a turn says about its run", () => {
  it("is a retry line while a request is being made again", () => {
    const now = retry();
    expect(runOutcome({ ...idle, active: true, retry: now })).toEqual({ kind: "retrying", retry: now });
    expect(runOutcome({ ...idle, active: true })).toBeNull();
  });

  it("is nothing for a run that finished", () => {
    for (const endReason of ["", "end_turn", "completed", "waiting_human"]) expect(runOutcome({ ...idle, endReason })).toBeNull();
  });

  it("is 'stopped' when a person stopped it, and a failure when the server did", () => {
    expect(runOutcome({ ...idle, endReason: "aborted" })).toEqual({ kind: "stopped" });
    expect(runOutcome({ ...idle, endReason: "aborted", abortReason: "idle", error: "15 分钟没有进展" })).toEqual({ kind: "failed", reason: { key: "idle" }, detail: "15 分钟没有进展" });
    expect(runOutcome({ ...idle, endReason: "aborted", abortReason: "time_limit" })).toMatchObject({ kind: "failed", reason: { key: "timeLimit" } });
  });

  it("is 'stopped' by the restart, not by the person, when the server stopped under it", () => {
    expect(runOutcome({ ...idle, endReason: "aborted", abortReason: "restart", error: "服务重启打断了这次运行。" })).toEqual({ kind: "stopped", byRestart: true });
  });

  it("says why the model could not be reached, from the last retry", () => {
    const failed = runOutcome({ ...idle, endReason: "transport_error", lastRetry: retry({ attempt: 3 }), error: "after 4 attempts: 503" });
    expect(failed).toEqual({ kind: "failed", reason: { key: "overloaded", attempts: 3 }, detail: "after 4 attempts: 503" });
    expect(runOutcome({ ...idle, endReason: "transport_error" })).toMatchObject({ reason: { key: "transport" } });
  });

  it.each([
    ["model_schema", "computerModelSchema"], ["model_vision", "computerModelVision"],
    ["model_thinking", "computerModelThinking"], ["model_tools", "computerModelTools"],
    ["model_parameters", "computerModelParameters"],
  ])("points %s to model settings and keeps compatibility separate from network errors", (code, key) => {
    const error = "computer_decision/" + code;
    const outcome = runOutcome({ ...idle, endReason: "computer_decision", error, lastRetry: retry({ kind: "connect" }) });
    expect(outcome).toEqual({ kind: "failed", reason: { key }, detail: error });
    expect(reachesSettings({ key })).toBe(true);
  });

  it("drops unrecognized model diagnostics rather than showing a provider response", () => {
    const outcome = runOutcome({ ...idle, endReason: "computer_decision", error: "computer_decision/model_vision: raw provider response" });
    expect(outcome).toEqual({ kind: "failed", reason: { key: "computerModelIncompatible" }, detail: "computer_decision/model_incompatible" });
  });

  it.each([
    ["missing_argument", "computerArguments"], ["invalid_argument", "computerArguments"],
    ["repair_mismatch", "computerArguments"], ["extra_fields", "computerArguments"],
    ["key_unavailable", "computerKey"], ["invalid_coordinates", "computerCoordinates"],
    ["binding", "computerTarget"], ["state_changed", "computerTarget"],
    ["vision_unavailable", "computerVision"], ["call_shape", "computerFormat"],
    ["protocol", "computerFormat"], ["scope", "computerAction"], ["action", "computerAction"],
    ["validation", "computerDecision"], ["new_category", "computerDecision"],
  ])("explains computer decision %s separately from any earlier provider retry", (category, key) => {
    const error = "computer_decision/" + category;
    const outcome = runOutcome({ ...idle, endReason: "computer_decision", error, lastRetry: retry({ kind: "connect" }) });
    expect(outcome).toEqual({ kind: "failed", reason: { key }, detail: error });
    expect(reachesSettings({ key })).toBe(false);
  });

  it.each([
    ["computer session requires one permitted decision; no action was sent", "computerDecision"],
    ["computer observation no longer current", "computerStale"],
    ["computer unavailable", "computerOffline"], ["computer lease expired", "computerExpired"],
    ["USER_TAKEOVER", "computerTakeover"], ["computer capability denied", "computerDenied"],
    ["computer or run already in use", "computerBusy"],
    ["computer action requires reconciliation", "computerUnknown"],
    ["操作已发出，未能核实结果。本次任务已停止，不会重复执行。", "computerUnknown"],
  ])("recognizes the exact legacy controller error %s and preserves genuine provider errors", (error, key) => {
    const run = { ...idle, endReason: "transport_error", error };
    expect(runOutcome(run)).toEqual({ kind: "failed", reason: { key }, detail: error });
    expect(runOutcome({ ...run, error: "Provider: " + error })).toMatchObject({ reason: { key: "transport" } });
    expect(runOutcome({ ...run, endStatus: 503 })).toMatchObject({ reason: { key: "serverError" } });
    expect(runOutcome({ ...run, limit: { kind: "usage" } })).toMatchObject({ reason: { key: "usageLimit" } });
  });

  it("says the model service answered with an error when it refused the request, not that it could not be reached", () => {
    const refused = runOutcome({ ...idle, endReason: "transport_error", endStatus: 400,
      error: "400 Bad Request: invalid_request_error: The value of the enable_thinking parameter is restricted to True." });
    expect(refused).toEqual({ kind: "failed", reason: { key: "serverError", params: { status: 400 } },
      detail: "400 Bad Request: invalid_request_error: The value of the enable_thinking parameter is restricted to True." });
  });

  it("says which of the provider's limits the run stopped at, not that the service failed", () => {
    const ended = { ...idle, endReason: "transport_error", endStatus: 429 };
    expect(runOutcome({ ...ended, endStatus: 402, limit: { kind: "balance" } })).toMatchObject({ kind: "failed", reason: { key: "balance" } });
    expect(runOutcome({ ...ended, limit: { kind: "usage" } })).toMatchObject({ kind: "failed", reason: { key: "usageLimit" } });
    expect(runOutcome({ ...ended, limit: { kind: "usage", resume_at: 1763278200000 } })).toMatchObject({ reason: { key: "usageLimitUntil", params: { at: 1763278200000 } } });
    expect(runOutcome({ ...ended, limit: { kind: "wait", resume_at: 1763278200000 } })).toMatchObject({ reason: { key: "providerWait", params: { at: 1763278200000 } } });
  });

  it("names the other ways a run can end unfinished", () => {
    expect(runOutcome({ ...idle, endReason: "empty_reply" })).toMatchObject({ reason: { key: "emptyReply" } });
    expect(runOutcome({ ...idle, endReason: "unconfirmed" })).toMatchObject({ kind: "failed", reason: { key: "unconfirmed" } });
    expect(runOutcome({ ...idle, endReason: "max_tokens" })).toMatchObject({ reason: { key: "outputLimit" } });
    expect(runOutcome({ ...idle, endReason: "stagnation" })).toMatchObject({ reason: { key: "stagnation" } });
    expect(runOutcome({ ...idle, endReason: "turn_limit" })).toMatchObject({ reason: { key: "limit", params: { limit: "turn_limit" } } });
    expect(runOutcome({ ...idle, endReason: "something_new", error: "x" })).toMatchObject({ reason: { key: "other" }, detail: "x" });
  });

  it("reports an error the stream raised outside a run's end", () => {
    expect(runOutcome({ ...idle, streamError: "send failed" })).toEqual({ kind: "failed", reason: { key: "other" }, detail: "send failed" });
  });
});

describe("why the model could not be reached", () => {
  it("reads the kind and status of the retry", () => {
    expect(transportCause(retry({ kind: "connect" })).key).toBe("connect");
    expect(transportCause(retry({ kind: "no_response", attempt: 1 }))).toEqual({ key: "noResponse", attempts: 1 });
    expect(transportCause(retry({ status: 429 })).key).toBe("busy");
    expect(transportCause(retry({ status: 500 }))).toEqual({ key: "serverError", params: { status: 500 }, attempts: 2 });
    expect(transportCause(retry({ kind: "stalled" })).key).toBe("interrupted");
    expect(transportCause(retry({ kind: "repetition" })).key).toBe("repetition");
    expect(transportCause(null)).toEqual({ key: "transport" });
  });
});

describe("a failure the model settings can do something about (board 65)", () => {
  it("is a service that could not be reached, never answered, or refused the key or the address", () => {
    for (const reason of [{ key: "transport" }, { key: "connect" }, { key: "noResponse" }, { key: "serverError", params: { status: 401 } }, { key: "serverError", params: { status: 403 } }, { key: "serverError", params: { status: 404 } }]) {
      expect(reachesSettings(reason), JSON.stringify(reason)).toBe(true);
    }
  });

  it("is not a busy or broken service, a provider's limit, or the conversation's own trouble", () => {
    for (const reason of [{ key: "busy" }, { key: "overloaded" }, { key: "serverError", params: { status: 500 } }, { key: "serverError" }, { key: "balance" }, { key: "usageLimit" }, { key: "interrupted" }, { key: "emptyReply" }, { key: "contextOverflow" }, { key: "other" }]) {
      expect(reachesSettings(reason), JSON.stringify(reason)).toBe(false);
    }
  });

  it("follows from what the run's end says", () => {
    const refused = runOutcome({ active: false, retry: null, lastRetry: { attempt: 3, max: 3, delayMs: 0, reason: "connection refused", kind: "connect", status: 0, serverDelay: false, at: 0 }, endReason: "transport_error", error: "x" });
    expect(refused?.kind === "failed" && reachesSettings(refused.reason)).toBe(true);
    const keyRefused = runOutcome({ active: false, retry: null, lastRetry: null, endReason: "transport_error", endStatus: 401, error: "401" });
    expect(keyRefused?.kind === "failed" && reachesSettings(keyRefused.reason)).toBe(true);
  });
});
