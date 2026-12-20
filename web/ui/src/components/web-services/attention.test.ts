import { describe, expect, it } from "vitest";
import { wanting, wantedPlace } from "./attention";
import { siteItem, unitItem } from "./model";
import { aSite, aUnit } from "./testing";

// What a phone's top bar has a button for, and where the button goes (ui-details 66).
describe("what the Web services want the person for", () => {
  const running = unitItem(aUnit({ id: "a" }));
  const waiting = unitItem(aUnit({ id: "b", pending_requests: 1 }));
  const failed = unitItem(aUnit({ id: "c", state: "failed", running: false }));
  const stopped = unitItem(aUnit({ id: "d", state: "stopped", running: false }));
  const site = siteItem(aSite({ service_id: "ws_e", state: "failed" }));

  it("is a version waiting for them, or a service that failed; nothing that runs or was stopped", () => {
    expect(wanting([running, stopped])).toEqual([]);
    expect(wanting([running, waiting, failed, stopped, site]).map(item => item.id)).toEqual(["b", "c", "ws_e"]);
  });

  it("leads straight to the one service, or to the list when there are more", () => {
    expect(wantedPlace([waiting])).toEqual({ kind: "unit", id: "b", tab: "overview" });
    expect(wantedPlace([site])).toEqual({ kind: "site", id: "ws_e", tab: "overview" });
    expect(wantedPlace([waiting, failed])).toEqual({ kind: "list" });
    expect(wantedPlace([])).toEqual({ kind: "list" });
  });
});
