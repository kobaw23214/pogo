import { describe, expect, it, vi } from "vitest";
import { useAgentStream } from "./useAgentStream";
import type { WebServiceRecord } from "@/api/webServices";
import { aBuild } from "@/components/web-services/testing";
const record: WebServiceRecord = { service_id: "ws_one", name: "counter", profile: "python-web", project_root: "app", generation: 1, revision: 2, state: "ready", lease_expires_at: "2026-11-05T20:00:00Z" };
describe("managed website state events", () => {
  it("accepts only current live host records, without deriving availability from tool history", () => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    const stream = useAgentStream({ attachments: false });
    try {
      void stream.connect("current");
      const event = { type: "web_service_changed" as const, seq: 1, ts: 1, web_service: record };
      stream.apply(event); expect(stream.webServiceChanged.value).toBeNull();
      stream.apply(event, { sessionId: "current", replay: true }); expect(stream.webServiceChanged.value).toBeNull();
      stream.apply(event, { sessionId: "other", replay: false }); expect(stream.webServiceChanged.value).toBeNull();
      stream.apply({ ...event, web_service: { ...record, generation: -1 } }, { sessionId: "current", replay: false }); expect(stream.webServiceChanged.value).toBeNull();
      stream.apply(event, { sessionId: "current", replay: false }); expect(stream.webServiceChanged.value).toEqual({ sessionId: "current", record });
      void stream.connect("next"); expect(stream.webServiceChanged.value).toBeNull();
      stream.apply(event, { sessionId: "current", replay: false }); expect(stream.webServiceChanged.value).toBeNull();
    } finally { stream.disconnect(); vi.unstubAllGlobals(); }
  });
});
describe("a build's events", () => {
  const event = (value: unknown) => ({ type: "web_service_build_changed" as const, seq: 1, ts: 1, web_service: value as never });
  const build = aBuild(1);
  it("are the whole build of this conversation as it is now, and nothing of an earlier one's", () => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    const stream = useAgentStream({ attachments: false });
    try {
      void stream.connect("current");
      const change = event({ service_id: "ws_one", build });
      stream.apply(change); expect(stream.webServiceBuildChanged.value).toBeNull();
      stream.apply(change, { sessionId: "current", replay: true }); expect(stream.webServiceBuildChanged.value).toBeNull();
      stream.apply(change, { sessionId: "other", replay: false }); expect(stream.webServiceBuildChanged.value).toBeNull();
      stream.apply(change, { sessionId: "current", replay: false }); expect(stream.webServiceBuildChanged.value).toEqual({ sessionId: "current", serviceId: "ws_one", build });
      const later = aBuild(3); stream.apply(event({ service_id: "ws_one", unit: "unit-1", build: later }), { sessionId: "current", replay: false });
      expect(stream.webServiceBuildChanged.value).toEqual({ sessionId: "current", serviceId: "ws_one", unitId: "unit-1", build: later });
      // A build is not a change of the service itself.
      expect(stream.webServiceChanged.value).toBeNull();
      void stream.connect("next"); expect(stream.webServiceBuildChanged.value).toBeNull();
      stream.apply(change, { sessionId: "current", replay: false }); expect(stream.webServiceBuildChanged.value).toBeNull();
    } finally { stream.disconnect(); vi.unstubAllGlobals(); }
  });
  it.each([undefined, null, "x", {}, { service_id: "ws_one" }, { service_id: "../x", build }, { service_id: "ws_one", build: { ...build, steps: undefined } }, { service_id: "ws_one", build: { ...build, build_id: 7 } }])("of another shape are left alone: %o", value => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    const stream = useAgentStream({ attachments: false });
    try {
      void stream.connect("current"); stream.apply(event(value), { sessionId: "current", replay: false });
      expect(stream.webServiceBuildChanged.value).toBeNull();
    } finally { stream.disconnect(); vi.unstubAllGlobals(); }
  });
});
