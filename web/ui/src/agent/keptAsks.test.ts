import { afterEach, describe, expect, it, vi } from "vitest";
import { webUnitsApi, type KeptAsk, type UnitRequest } from "@/api/webUnits";
import { forgetKeptLists, keptList, keptOf, stillWaiting } from "./keptAsks";

// What an Agent asked for in a conversation while nobody could be asked: read
// once per conversation for the line after each step and the card above the
// composer (board 54, 60（二）H).

const ask = (id: string, at: string, state: KeptAsk["state"] = "pending"): KeptAsk => ({ id, kind: "restart", service_id: "wu_1", agent: "ag_1", session: "s1", card: {}, state, created_at: at });
const version = (id: string, at: string, state: UnitRequest["state"] = "pending"): UnitRequest => ({
  id, state, service_version: 2, based_on: 1, current_version: 1, files: { added: 0, modified: 1, deleted: 0 }, changes: [], message: "", agent: "ag_1", session: "s1",
  created_at: at, created_by: "", away: true, service_id: "wu_1", name: "请假",
});

afterEach(() => { forgetKeptLists(); vi.restoreAllMocks(); });

describe("what a conversation kept for its owner", () => {
  it("is read once for every place that shows it, and again when asked to", async () => {
    const read = vi.spyOn(webUnitsApi, "sessionAsks").mockResolvedValue({ asks: [ask("wa_1", "2026-11-27T03:20:00Z")], requests: [version("wr_1", "2026-11-27T03:31:00Z")] });
    const list = keptList("s1");
    expect(keptList("s1")).toBe(list);
    await Promise.all([list.load(), list.load()]);
    await list.load();
    expect(read).toHaveBeenCalledTimes(1);
    await list.load(true);
    expect(read).toHaveBeenCalledTimes(2);
    expect(keptOf(list, "wa_1").ask?.id).toBe("wa_1");
    expect(keptOf(list, "wr_1").version?.name).toBe("请假");
    expect(keptOf(list, "wa_9")).toEqual({});
  });

  it("puts what still waits newest first, and leaves out what was decided; one of no use stays until it is seen", async () => {
    vi.spyOn(webUnitsApi, "sessionAsks").mockResolvedValue({
      asks: [ask("wa_1", "2026-11-27T03:20:00Z"), ask("wa_2", "2026-11-27T03:40:00Z", "accepted"), ask("wa_3", "2026-11-27T03:10:00Z", "stale"), ask("wa_4", "2026-11-27T03:50:00Z", "seen")],
      requests: [version("wr_1", "2026-11-27T03:31:00Z"), version("wr_2", "2026-11-27T03:45:00Z", "declined")],
    });
    const list = keptList("s2");
    await list.load();
    expect(stillWaiting(list).map(one => "ask" in one ? one.ask.id : one.version.id)).toEqual(["wr_1", "wa_1", "wa_3"]);
  });

  it("keeps what it read when a read fails", async () => {
    const read = vi.spyOn(webUnitsApi, "sessionAsks").mockResolvedValueOnce({ asks: [ask("wa_1", "2026-11-27T03:20:00Z")], requests: [] });
    const list = keptList("s3");
    await list.load();
    read.mockRejectedValueOnce(new Error("offline"));
    await list.load(true);
    expect(list.asks.value.map(one => one.id)).toEqual(["wa_1"]);
  });
});
