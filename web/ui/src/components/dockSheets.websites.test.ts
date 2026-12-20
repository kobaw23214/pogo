import { describe, expect, it } from "vitest";
import { migrateSheet, openTab, restoreTabs, siteTabId, unitTabId, type DockTab } from "./dockSheets";
import { browserSheetVisible } from "@/agent/browserSheets";
const website: DockTab = { id: "website:session_one:ws_one", kind: "website", parentSession: "session_one", webServiceId: "ws_one", label: "Counter", closable: true };
describe("website dock references", () => {
  it.each(["https://bearer.preview.test/", `http://192.168.1.10:19770/_pogo/web/${"a".repeat(48)}/`])("restores the reference but drops credentials and the explicit-open instruction: %s", url => {
    const stored = { open: [{ ...website, url, preview_url: url, websiteOpenRequest: 123 }] };
    const restored = restoreTabs(stored, []);
    expect(restored.tabs).toEqual([website]); expect(JSON.stringify(restored)).not.toContain(url); expect(restored.tabs[0]?.websiteOpenRequest).toBeUndefined();
  });
  it("reuses the existing tab for a new explicit click and does not expose another conversation's tab", () => {
    const next = openTab([website], { ...website, websiteOpenRequest: 2 });
    expect(next).toHaveLength(1); expect(next[0]?.websiteOpenRequest).toBe(2);
    expect(browserSheetVisible(website, "session_one")).toBe(true); expect(browserSheetVisible(website, "session_two")).toBe(false);
    expect(restoreTabs({ open: [{ ...website, parentSession: "session_two" }] }, []).tabs).toEqual([]);
  });
});
describe("the pages of standing services", () => {
  const standing: DockTab = { id: "website:unit:unit-1", kind: "website", webUnitId: "unit-1", label: "Counter", closable: true };
  it("have tabs of their own, told from a conversation's", () => {
    expect(unitTabId("unit-1")).toBe(standing.id); expect(siteTabId("session_one", "ws_one")).toBe(website.id);
    // No conversation is called "unit": its tab would be read as a service's.
    expect(restoreTabs({ open: [{ ...website, id: siteTabId("unit", "ws_one"), parentSession: "unit" }] }, []).tabs[0]).toMatchObject({ parentSession: "unit", webServiceId: "ws_one" });
  });
  it("are restored by the service alone, without the address or the instruction to open", () => {
    const stored = { open: [{ ...standing, parentSession: "session_one", url: "https://bearer.preview.test/", websiteOpenRequest: 4 }] };
    expect(restoreTabs(stored, []).tabs).toEqual([standing]);
    expect(restoreTabs({ open: [{ ...standing, label: "" }] }, []).tabs).toEqual([{ ...standing, label: "unit-1" }]);
  });
  it.each([{ webUnitId: "unit-2" }, { webUnitId: "../x", id: "website:unit:../x" }, { id: "website:unit:" , webUnitId: "" }])("are not restored from a tab that is not theirs: %o", odd => {
    expect(restoreTabs({ open: [{ ...standing, ...odd }] }, []).tabs).toEqual([]);
  });
  it("stay from one conversation to the next", () => {
    expect(browserSheetVisible(standing, "session_one")).toBe(true); expect(browserSheetVisible(standing, "session_two")).toBe(true); expect(browserSheetVisible(standing, null)).toBe(true);
  });
  it("and the panel they are managed in is kept open across a reload", () => {
    expect(migrateSheet({ sheet: "web-services" })).toEqual({ sheet: "web-services", tab: null });
  });
});
