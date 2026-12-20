import { describe, expect, it } from "vitest";
import type { AssistantWorkItem } from "@/api/platform";
import type { SessionInfo } from "@/api/types";
import { canvasReturn, canvasSession, entryView, hasActiveWork, isAssistantConversation, isRouterSession, latestOrdinarySession, listedSessions, minutesSince, sessionDisplayTitle, sessionRows, sessionRowStatus, sessionWorkflowActions, waitingCount, workIdOfCall, workNeedsUser, workStoppedUnconfirmed, preferenceOfCall, type SessionRow } from "./assistantMode";
import type { RowStatus } from "./sessionGroups";

describe("where an Agent's page opens", () => {
  it("is where the account last chose to work with it, and the assistant when it never chose", () => {
    expect(entryView("session")).toBe("session");
    expect(entryView("assistant")).toBe("assistant");
    for (const none of ["", undefined, null, "sessions"]) expect(entryView(none)).toBe("assistant");
  });
});

describe("session titles in the assistant window", () => {
  it("show the task in place of a title an early brief gave its session", () => {
    expect(sessionDisplayTitle("# 工作项 w2：notes/weekly.md 这是协调助手交给你的一项工作。你负责把它做完； ## 目标 另外帮我写…")).toBe("notes/weekly.md");
    expect(sessionDisplayTitle("# 工作项 w1：重启 laojunshan 网站")).toBe("重启 laojunshan 网站");
    expect(sessionDisplayTitle("做一个天坛网站")).toBe("做一个天坛网站");
    expect(sessionDisplayTitle("# 工作项 w3：")).toBe("# 工作项 w3：");
    expect(sessionDisplayTitle("")).toBe("");
  });
});

const session = (id: string, updated: number, assistant?: SessionInfo["assistant"]): SessionInfo => ({ path: `/s/${id}`, id, title: id, messages: 1, updated, assistant });
const item = (id: string, state: AssistantWorkItem["state"], extra: Partial<AssistantWorkItem> = {}): AssistantWorkItem =>
  ({ id, title: id, state, worker_session_id: `worker-${id}`, pending_gates: 0, created_at: "", updated_at: "", ...extra });

describe("assistant sessions in the ordinary list", () => {
  // "worker" is a binding written before work sessions became ordinary ones.
  const sessions = [session("plain-old", 1), session("router", 9, { role: "router" }), session("worker", 8, { role: "worker", work_id: "w1" }), session("plain-new", 5)];

  it("hides only the assistant window, and only while another session is open", () => {
    expect(listedSessions(sessions, "plain-old").map(s => s.id)).toEqual(["plain-old", "worker", "plain-new"]);
    expect(listedSessions(sessions, "router").map(s => s.id)).toEqual(["plain-old", "router", "worker", "plain-new"]);
    expect(listedSessions(sessions, null).map(s => s.id)).toEqual(["plain-old", "worker", "plain-new"]);
  });

  it("lists the group conversations on a group conversation's page and nowhere else, and never returns to one", () => {
    const room: SessionInfo = { ...session("room", 10), room: { id: "r1", members: 2, my_role: "owner", workspace: "", participation: "mention" } };
    const room2: SessionInfo = { ...session("room2", 3), room: { id: "r2", members: 3, my_role: "member", workspace: "", participation: "mention" } };
    const withRooms = [...sessions, room, room2];
    expect(listedSessions(withRooms, "room").map(s => s.id)).toEqual(["room", "room2"]);
    expect(listedSessions(withRooms, "plain-old").map(s => s.id)).toEqual(["plain-old", "worker", "plain-new"]);
    expect(listedSessions(withRooms, null).map(s => s.id)).toEqual(["plain-old", "worker", "plain-new"]);
    expect(latestOrdinarySession(withRooms)).toBe("worker");
    expect(latestOrdinarySession([room])).toBeNull();
  });

  it("returns to the latest session and knows which one is the Router", () => {
    expect(latestOrdinarySession(sessions)).toBe("worker");
    expect(latestOrdinarySession([session("router", 9, { role: "router" })])).toBeNull();
    expect(isRouterSession(sessions, "router")).toBe(true);
    expect(isRouterSession(sessions, "worker")).toBe(false);
    expect(isRouterSession(sessions, null)).toBe(false);
  });

  it("knows the assistant's conversation on an Agent's page, by the list or by the status before the list has it", () => {
    expect(isAssistantConversation(true, sessions, "router", "")).toBe(true);
    expect(isAssistantConversation(true, [], "router-new", "router-new")).toBe(true);
    expect(isAssistantConversation(true, sessions, "worker", "router")).toBe(false);
    expect(isAssistantConversation(true, sessions, null, "")).toBe(false);
    expect(isAssistantConversation(true, sessions, null, "router")).toBe(false);
    // Outside an Agent's own page there is no assistant mode.
    expect(isAssistantConversation(false, sessions, "router", "router")).toBe(false);
  });

  it("puts a session over the workflow canvas, never the assistant, and comes back to the assistant", () => {
    expect(canvasSession("plain-old", sessions)).toBe("plain-old"); // the one open in the peek
    expect(canvasSession(null, sessions)).toBe("worker"); // else the one session mode opens
    expect(canvasSession(null, [session("router", 9, { role: "router" })])).toBeNull(); // a new one is made
    const borrow = { router: "router", session: "plain-new", peek: false, used: false };
    expect(canvasReturn(borrow, "plain-new", sessions)).toEqual({ router: "router", peek: null });
    expect(canvasReturn({ ...borrow, used: true }, "plain-new", sessions)).toEqual({ router: "router", peek: "plain-new" });
    expect(canvasReturn({ ...borrow, peek: true }, "plain-new", sessions)).toEqual({ router: "router", peek: "plain-new" });
    expect(canvasReturn(borrow, "plain-old", sessions)).toBeNull(); // the user moved on
    expect(canvasReturn(borrow, "plain-new", sessions.filter(s => s.id !== "router"))).toBeNull();
  });
});

describe("what work needs from the user", () => {
  const gate = { gate_id: "gate", call_id: "call", tool: "bash", deadline: 1 };
  const question = { request_id: "q", call_id: "ask", revision: 1, questions: [], deadline: 1 };
  const items = [
    item("w1", "done"),
    item("w2", "running"),
    item("w3", "waiting_human", { pending_gates: 2, gates: [gate], questions: [question, { ...question, request_id: "optional", async: true }] }),
    item("w4", "idle", { last_report: { status: "needs_user", summary: "格式？", at: "" } }),
    item("w5", "queued"),
    item("w6", "idle", { last_report: { status: "done", summary: "好了", at: "" } }),
    item("w7", "dropped"),
  ];

  it("offers a trial only for its idle session's latest reported turn and always prefers a live workflow confirmation", () => {
    const trial = { kind: "review_trial" as const, name: "Report", workflow_id: "wf", run_id: "trial", turn_id: "worker-turn" };
    const confirm = { ...trial, kind: "confirm_step" as const, run_id: "other-run", turn_id: "older-turn", step_id: "review" };
    const fresh = { status: "done" as const, summary: "Trial complete", run_id: trial.turn_id, at: "" };
    const worker = item("w1", "done", { worker_session_id: "worker", reports: [fresh], workflow_actions: [trial] });
    expect(sessionWorkflowActions([worker], "worker", trial.turn_id)).toEqual([trial]);
    expect(waitingCount([worker])).toBe(0);
    expect(sessionWorkflowActions([worker], "worker")).toEqual([]);
    expect(sessionWorkflowActions([worker], "other", trial.turn_id)).toEqual([]);
    expect(sessionWorkflowActions([worker], "worker", "new-user-turn")).toEqual([]);
    expect(sessionWorkflowActions([{ ...worker, last_report: { ...fresh, run_id: "later" } }], "worker", trial.turn_id)).toEqual([]);
    expect(sessionWorkflowActions([{ ...worker, state: "running" }], "worker", trial.turn_id)).toEqual([]);
    const waiting = item("w0", "done", { worker_session_id: "worker", workflow_actions: [confirm] });
    expect(sessionWorkflowActions([worker, waiting], "worker", trial.turn_id)).toEqual([confirm]);
    expect(sessionWorkflowActions([worker, waiting], "worker")).toEqual([confirm]);
  });

  it("counts every approval or question and knows when work is live", () => {
    expect(workNeedsUser(items[3]!)).toBe(false);
    expect(workNeedsUser(item("w8", "idle", { last_report: { status: "blocked", summary: "", at: "" } }))).toBe(false);
    expect(workNeedsUser(items[5]!)).toBe(false);
    expect(waitingCount(items)).toBe(2);
    const action = { kind: "confirm_step" as const, workflow_id: "flow", run_id: "trial", step_id: "node", turn_id: "turn", name: "Report" };
    expect(waitingCount([{ ...items[2]!, workflow_actions: [action, { ...action, kind: "review_trial" }] }])).toBe(3);
    expect(waitingCount([item("w9", "idle", { workflow_actions: [action] })])).toBe(1);
    expect(hasActiveWork(items)).toBe(true);
    expect(hasActiveWork([item("w1", "done"), item("w5", "queued")])).toBe(false);
  });

  it("keeps an interrupted confirmation visible without counting a live decision", () => {
    // The server stopped while the card waited: idle, nothing asks, and the
    // user goes on from there.
    const stopped = item("w9", "idle", { end_reason: "unconfirmed" });
    expect(workStoppedUnconfirmed(stopped)).toBe(true);
    expect(workNeedsUser(stopped)).toBe(false);
    expect(waitingCount([stopped])).toBe(0);
    expect(hasActiveWork([stopped])).toBe(false);
    // Going on, it is the run that shows.
    expect(workStoppedUnconfirmed({ ...stopped, state: "running" })).toBe(false);
    expect(workNeedsUser({ ...stopped, state: "running" })).toBe(false);
  });
});

describe("work item cards from the Router's calls", () => {
  it("reads the item a start created or a send addressed, and nothing else", () => {
    expect(workIdOfCall({ name: "work_item", args: { action: "start", title: "x" }, result: { text: "Started work item w12 (x). Its report will appear on your work board." } })).toBe("w12");
    expect(workIdOfCall({ name: "work_item", args: { action: "start" }, result: { text: "Queued work item w3 (y): 3 items are already running." } })).toBe("w3");
    expect(workIdOfCall({ name: "work_item", args: { action: "send", work_id: "w4", kind: "addition" } })).toBe("w4");
    expect(workIdOfCall({ name: "work_item", args: { action: "send", work_id: "../w4" } })).toBeNull();
    expect(workIdOfCall({ name: "work_item", args: { action: "list" }, result: { text: "- w1 [open] x" } })).toBeNull();
    expect(workIdOfCall({ name: "work_item", args: { action: "start" } })).toBeNull();
    expect(workIdOfCall({ name: "bash", args: { action: "start" }, result: { text: "work item w1" } })).toBeNull();
  });

  it("measures whole minutes and tolerates missing times", () => {
    const now = Date.parse("2026-11-08T10:30:00Z");
    expect(minutesSince("2026-11-08T10:24:30Z", now)).toBe(5);
    expect(minutesSince("2026-11-08T10:31:00Z", now)).toBe(0);
    expect(minutesSince("", now)).toBeNull();
    expect(minutesSince(undefined, now)).toBeNull();
  });
});

describe("the work panel's session list", () => {
  const sessions = [
    session("router", 20, { role: "router" }),
    session("worker-w2", 15, { role: "worker", work_id: "w2" }),
    session("site", 10),
    session("old", 3),
    { ...session("empty", 30), messages: 0 },
  ];

  it("lists every session but the Router alike, newest first, with the unfinished item each one carries", () => {
    const items = [
      item("w4", "idle", { worker_session_id: "worker-w2" }),
      item("w3", "running", { worker_session_id: "site" }),
      item("w2", "done", { worker_session_id: "worker-w2" }),
      item("w1", "done", { worker_session_id: "old" }),
    ];
    const rows = sessionRows(sessions, items, id => id === "old");
    expect(rows.map(r => r.id)).toEqual(["worker-w2", "site", "old"]);
    expect(rows[0]).toMatchObject({ busy: false });
    expect(rows[0]!.work?.id).toBe("w4");
    expect(rows[1]).toMatchObject({ busy: true });
    expect(rows[1]!.work?.id).toBe("w3");
    // A finished item no longer marks its session.
    expect(rows[2]).toMatchObject({ busy: true, work: null });
    expect(Object.keys(rows[0]!)).not.toContain("worker");
  });

  it("shows a pending workflow from an earlier handoff in the same session", () => {
    const later = item("w4", "done", { worker_session_id: "site" });
    const earlier = item("w1", "done", { worker_session_id: "site",
      workflow_actions: [{ kind: "confirm_step", name: "Review", workflow_id: "wf", run_id: "run", turn_id: "turn", step_id: "review" }] });
    const row = sessionRows(sessions, [later, earlier]).find(entry => entry.id === "site")!;
    expect(row.work?.id).toBe("w1");
    expect(sessionRowStatus(row)).toBe("waiting");
  });

  it("keeps a session the assistant just opened, before its first message is recorded", () => {
    const rows = sessionRows([{ ...session("fresh", 1, { role: "worker", work_id: "w9" }), messages: 0 }], [item("w9", "queued", { worker_session_id: "fresh" })]);
    expect(rows.map(r => r.id)).toEqual(["fresh"]);
  });

});

describe("the work panel's session states", () => {
  const row = (status?: RowStatus, work: AssistantWorkItem | null = null, busy = false): SessionRow => ({ id: "s", title: "s", messages: 1, status, work, busy });

  it("uses the sidebar's status for the original session, ahead of busy and work running", () => {
    const original = session("s", 1);
    const rows = sessionRows([original], [], () => true, null, s => s === original ? "waiting" : "time");
    expect(sessionRowStatus(rows[0]!)).toBe("waiting");
    expect(sessionRowStatus(row("waiting", item("w1", "running"), true))).toBe("waiting");
    expect(sessionRowStatus(row("stopped", null))).toBe("stopped");
    expect(sessionRowStatus(row("stopped", item("w1", "running"), true))).toBe("stopped");
  });

  it("keeps live requests ahead of a saved report or an interrupted step", () => {
    expect(sessionRowStatus(row("running", item("w1", "waiting_human", { gates: [{ gate_id: "g", call_id: "c", tool: "bash", deadline: 1 }] }), true))).toBe("waiting");
    expect(sessionRowStatus(row("stopped", item("w1", "idle", { last_report: { status: "blocked", summary: "", at: "" } })))).toBe("stopped");
    expect(sessionRowStatus(row("running", item("w1", "idle", { end_reason: "unconfirmed" }), true))).toBe("stopped");
    expect(sessionRowStatus(row("waiting", item("w1", "idle", { end_reason: "unconfirmed" })))).toBe("waiting");
  });

  it("puts running before queued, and keeps work items active without a busy signal", () => {
    expect(sessionRowStatus(row("running", item("w1", "queued")))).toBe("running");
    expect(sessionRowStatus(row("time", item("w1", "running")))).toBe("running");
    expect(sessionRowStatus(row("time", item("w1", "queued")))).toBe("queued");
  });

  it.each(["resuming", "unread", "fresh", "time"] as const)("leaves the sidebar's %s as time even when the fallback busy signal is stale", status => {
    expect(sessionRowStatus(row(status, null, true))).toBe("idle");
  });

  it("keeps the standalone list's existing busy and work-item behavior without statusOf", () => {
    expect(sessionRowStatus(row(undefined, null, true))).toBe("running");
    expect(sessionRowStatus(row(undefined, item("w1", "queued")))).toBe("queued");
    expect(sessionRowStatus(row(undefined, item("w1", "waiting_human", { gates: [{ gate_id: "g", call_id: "c", tool: "bash", deadline: 1 }] }), true))).toBe("waiting");
    expect(sessionRowStatus(row())).toBe("idle");
  });
});

describe("preferences the assistant saved", () => {
  const call = (args: Record<string, unknown>, text: string, isError = false) => ({ name: "preference", args, result: { text, is_error: isError } });
  it("reads what the host took and nothing it refused", () => {
    expect(preferenceOfCall(call({ action: "save", id: "weekly-report", title: "周报格式", text: "周报分三段" }, "Saved preference weekly-report (周报格式). It is listed…")))
      .toEqual({ action: "save", id: "weekly-report", title: "周报格式", text: "周报分三段" });
    expect(preferenceOfCall(call({ action: "delete", id: "weekly-report", quote: "不用了" }, "Deleted preference weekly-report. Tell the user it is forgotten.")))
      .toEqual({ action: "delete", id: "weekly-report", title: "weekly-report", text: "" });
    expect(preferenceOfCall(call({ action: "save", id: "upload", title: "x", text: "y" }, "the quote is not in the user's recent messages", true))).toBeNull();
    expect(preferenceOfCall(call({ action: "save", id: "other", title: "x", text: "y" }, "Saved preference weekly-report (x).")) ).toBeNull();
    expect(preferenceOfCall({ name: "work_item", args: { action: "save", id: "a-b" }, result: { text: "Saved preference a-b (x)." } })).toBeNull();
    expect(preferenceOfCall({ name: "preference", args: { action: "save", id: "a-b" }, result: null })).toBeNull();
  });
});

