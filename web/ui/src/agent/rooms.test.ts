import { describe, expect, it } from "vitest";
import type { RoomLogEntry, RoomMember, RoomRole } from "@/api/types";
import roomMessages from "@/i18n/messages/rooms";
import {
  canRecallRoomLine, decidesForRun, joinedRoomSince, mergeRoomLog, ownsQueued, parseRoomBudget, placeRoomLines, removesViewer, ROOM_AUDIT_GROUPS,
  roomAuditText, roomBudgetState, roomCardState, roomContextNote, roomDestination, roomEventText, roomEventsCounts, roomFileSize,
  roomInitial, roomLineSegments, roomMemberActions, roomMentionCandidates, roomMentions, roomRecallNotice, roomRetryText, roomRoleKey,
  roomSystemText, roomTokens, roomTokensExact, waitingLine, ROOM_AUTO_ACTOR, roomActorName, roomKeepsChatIn,
  roomNamedAgents, otherAgentAnswer, roomPlainText, roomMentionSpans, roomListMeta, roomFirstPage,
} from "./rooms";
import type { RoomCard } from "@/api/types";

const t = (key: string, params?: Record<string, unknown>) => `${key}${params ? JSON.stringify(params) : ""}`;

describe("group conversation rules", () => {
  it("lets the driver and the owner decide, and everyone outside rooms", () => {
    const bob = { id: "u_b", name: "bob" };
    expect(decidesForRun("member", bob, "bob")).toBe(true);
    expect(decidesForRun("member", bob, "carol")).toBe(false);
    expect(decidesForRun("member", undefined, "carol")).toBe(false);
    expect(decidesForRun("owner", bob, "alice")).toBe(true);
    expect(decidesForRun("", undefined, "anyone")).toBe(true);
    expect(decidesForRun(undefined, undefined, "anyone")).toBe(true);
  });

  it("names who decides", () => {
    expect(waitingLine({ id: "u_b", name: "bob" }, t)).toBe('rooms.waitingFor{"name":"bob"}');
    expect(waitingLine(undefined, t)).toBe("rooms.waitingOwner");
  });

  it("keeps a queued message its author's", () => {
    const carol = { id: "u_c", name: "carol" };
    expect(ownsQueued("member", carol, "carol")).toBe(true);
    expect(ownsQueued("member", carol, "bob")).toBe(false);
    expect(ownsQueued("member", undefined, "bob")).toBe(false);
    expect(ownsQueued("owner", carol, "alice")).toBe(true);
    expect(ownsQueued("", undefined, "x")).toBe(true);
  });

  it("gives a viewer no say in a run and no hold on a queued message", () => {
    const carol = { id: "u_c", name: "carol" };
    // Made a viewer while her own run is under way, or with a message queued.
    expect(decidesForRun("viewer", carol, "carol")).toBe(false);
    expect(decidesForRun("viewer", undefined, "carol")).toBe(false);
    expect(ownsQueued("viewer", carol, "carol")).toBe(false);
  });

  it("waits for the owner when the run's driver can no longer decide", () => {
    const carol = { id: "u_c", name: "carol" };
    const member = (username: string, role: RoomRole): RoomMember => ({ username, role, added_at: 1 });
    const members = [member("alice", "owner"), member("carol", "viewer")];
    expect(waitingLine(carol, t, members)).toBe("rooms.waitingOwnerOnly");
    // Someone who left the room is in nobody's list.
    expect(waitingLine({ id: "u_b", name: "bob" }, t, members)).toBe("rooms.waitingOwnerOnly");
    expect(waitingLine(undefined, t, members)).toBe("rooms.waitingOwner");
    expect(waitingLine(carol, t, [member("alice", "owner"), member("carol", "member")])).toBe('rooms.waitingFor{"name":"carol"}');
    expect(waitingLine({ id: "u_a", name: "alice" }, t, members)).toBe('rooms.waitingFor{"name":"alice"}');
  });

  it("names roles and offers the owner what each row allows", () => {
    // Every account in a room is a member now; an old viewer row reads as one.
    expect([roomRoleKey("owner"), roomRoleKey("member"), roomRoleKey("viewer")]).toEqual(["rooms.owner", "rooms.member", "rooms.member"]);
    const row = (username: string, role: RoomRole) => ({ username, role });
    expect(roomMemberActions("owner", row("bob", "member"), "alice")).toEqual(["transfer", "remove"]);
    expect(roomMemberActions("owner", row("carol", "viewer"), "alice")).toEqual(["transfer", "remove"]);
    expect(roomMemberActions("owner", row("alice", "owner"), "alice")).toEqual([]);
    expect(roomMemberActions("member", row("carol", "member"), "bob")).toEqual([]);
    expect(roomMemberActions("", row("bob", "member"), "anyone")).toEqual([]);
  });

  it("describes a change of roles", () => {
    expect(roomEventText({ kind: "owner_transferred", actor: "alice", subject: "bob" }, t)).toBe('rooms.ev_owner_transferred{"actor":"alice","subject":"bob"}');
    expect(roomEventText({ kind: "role_viewer", actor: "alice", subject: "carol" }, t)).toBe('rooms.ev_role_viewer{"actor":"alice","subject":"carol"}');
    expect(roomEventText({ kind: "role_member", actor: "alice", subject: "carol" }, t)).toBe('rooms.ev_role_member{"actor":"alice","subject":"carol"}');
    expect(roomEventText({ kind: "viewer_added", actor: "bob", subject: "alice" }, t)).toBe('rooms.ev_viewer_added{"actor":"bob","subject":"alice"}');
    // A change of roles removes nobody.
    expect(removesViewer({ kind: "role_viewer", actor: "alice", subject: "carol" }, "carol")).toBe(false);
  });

  it("describes room events and notices the viewer's removal", () => {
    expect(roomEventText({ kind: "stopped", actor: "bob" }, t)).toBe('rooms.ev_stopped{"actor":"bob","subject":""}');
    expect(removesViewer({ kind: "member_removed", actor: "alice", subject: "bob" }, "bob")).toBe(true);
    expect(removesViewer({ kind: "member_left", actor: "bob", subject: "bob" }, "bob")).toBe(true);
    expect(removesViewer({ kind: "member_added", actor: "alice", subject: "bob" }, "bob")).toBe(false);
    expect(removesViewer({ kind: "member_removed", actor: "alice", subject: "carol" }, "bob")).toBe(false);
  });

  it("formats avatars", () => {
    expect(roomInitial("bob")).toBe("B");
    expect(roomInitial("张三")).toBe("张");
    expect(roomInitial("  ")).toBe("?");
  });

  it("describes a room in the list by members, creation and talk, never by the Agent it was created with", () => {
    const now = 10_000_000_000;
    const members: RoomMember[] = [{ username: "admin", role: "owner", added_at: 1 }, { username: "test1", role: "member", added_at: 1 }];
    // The two moments are written by the caller (the time module); this
    // module only says where each goes.
    const when = { day: (ms: number) => `day(${ms})`, ago: (ms: number) => `ago(${ms})` };
    const room = { members, created_at: now - 3 * 86_400_000, talks: 12, last_talk: now - 2 * 3_600_000 };
    expect(roomListMeta(room, t, when)).toBe(
      `rooms.members{"n":2} · rooms.createdOn{"date":"day(${room.created_at})"} · rooms.lastTalk{"ago":"ago(${room.last_talk})"} · rooms.talks{"n":12}`,
    );
    expect(roomListMeta({ ...room, talks: 0, last_talk: 0 }, t, when)).toBe(`rooms.members{"n":2} · rooms.createdOn{"date":"day(${room.created_at})"} · rooms.noTalk`);
    expect(roomListMeta({ members, created_at: 0 }, t, when)).toBe('rooms.members{"n":2} · rooms.noTalk');
  });
});

describe("public rooms", () => {
  it("offers on a card what the person can do with the room", () => {
    const card = { members: 3, max: 20 };
    expect(roomCardState(card)).toBe("open");
    expect(roomCardState({ ...card, members: 20 })).toBe("full");
    expect(roomCardState({ ...card, request: "pending" })).toBe("pending");
    // The answer to their own request outranks the room having filled up.
    expect(roomCardState({ ...card, members: 20, request: "declined" })).toBe("declined");
    // Someone already in it is shown the way in, whatever else is true.
    expect(roomCardState({ ...card, members: 20, my_role: "viewer" })).toBe("joined");
  });

  it("opens a room from its card only for its own people, the ones the card names its Agent to", () => {
    // The card someone outside the room gets: no Agent, no conversation.
    const outside: RoomCard = { id: "r1", title: "周报", owner: "alice", members: 3, max: 20 };
    expect(roomCardState(outside)).toBe("open");
    expect(roomFirstPage(outside)).toBeNull();
    // A member's card names both.
    const inside: RoomCard = { ...outside, my_role: "member", agent_id: "ag_a", session_id: "s1" };
    expect(roomFirstPage(inside)).toEqual({ agentId: "ag_a", sessionId: "s1" });
    // Half of it is not a page.
    expect(roomFirstPage({ session_id: "s1" })).toBeNull();
    expect(roomFirstPage({ agent_id: "ag_a" })).toBeNull();
  });

  it("says when a declined account may ask again", () => {
    const now = 1_000_000_000;
    expect(roomRetryText(now + 23.5 * 3_600_000, t, now)).toBe('rooms.retryHours{"n":24}');
    expect(roomRetryText(now + 61 * 60_000, t, now)).toBe('rooms.retryHours{"n":2}');
    expect(roomRetryText(now + 20 * 60_000, t, now)).toBe('rooms.retryMinutes{"n":20}');
    expect(roomRetryText(now - 5, t, now)).toBe('rooms.retryMinutes{"n":1}');
    expect(roomRetryText(undefined, t, now)).toBe('rooms.retryMinutes{"n":1}');
  });

  it("notices a room the person was just let into, once", () => {
    const listed = new Set(["s1"]);
    // The first poll has nothing to compare with.
    expect(joinedRoomSince(null, ["s1", "s9"], listed)).toBe(false);
    expect(joinedRoomSince(new Set(["s1"]), ["s1", "s2"], listed)).toBe(true);
    // A known room that merely got its first unread line is not news.
    expect(joinedRoomSince(new Set<string>(), ["s1"], listed)).toBe(false);
    // Another Agent's room, never in this list, is reported the poll it shows
    // up and not on every poll after.
    expect(joinedRoomSince(new Set(["s1", "s2"]), ["s1", "s2"], listed)).toBe(false);
  });

  it("describes a room going public and someone being let in", () => {
    expect(roomEventText({ kind: "visibility_public", actor: "alice" }, t)).toBe('rooms.ev_visibility_public{"actor":"alice","subject":""}');
    expect(roomEventText({ kind: "visibility_private", actor: "alice" }, t)).toBe('rooms.ev_visibility_private{"actor":"alice","subject":""}');
    expect(roomEventText({ kind: "join_approved", actor: "alice", subject: "carol" }, t)).toBe('rooms.ev_join_approved{"actor":"alice","subject":"carol"}');
    expect(roomEventText({ kind: "join_approved_viewer", actor: "alice", subject: "carol" }, t)).toBe('rooms.ev_join_approved_viewer{"actor":"alice","subject":"carol"}');
  });
});

describe("usage, budget and audit", () => {
  it("writes token counts in full and at a glance", () => {
    expect(roomTokensExact(0)).toBe("0");
    expect(roomTokensExact(8420)).toBe("8,420");
    expect(roomTokensExact(1234567)).toBe("1,234,567");
    // Small counts stay exact; large ones are written the way the language does.
    expect(roomTokens(8420, "zh-CN")).toBe("8,420");
    expect(roomTokens(12000, "zh-CN")).toBe("1.2 万");
    expect(roomTokens(250_000_000, "zh-TW")).toBe("2.5 億");
    expect(roomTokens(12000, "en")).toBe("12K");
    expect(roomTokens(3_400_000, "en")).toBe("3.4M");
  });

  it("places a room against its budget", () => {
    expect(roomBudgetState(5000, 0)).toEqual({ level: "none", pct: 0 });
    expect(roomBudgetState(5000, undefined)).toEqual({ level: "none", pct: 0 });
    expect(roomBudgetState(0, 1000)).toEqual({ level: "ok", pct: 0 });
    expect(roomBudgetState(799, 1000)).toEqual({ level: "ok", pct: 79 });
    // Four fifths gone: everyone is warned.
    expect(roomBudgetState(800, 1000)).toEqual({ level: "near", pct: 80 });
    expect(roomBudgetState(999, 1000)).toEqual({ level: "near", pct: 99 });
    // Spent means spent, also when a queued run took the room past it.
    expect(roomBudgetState(1000, 1000)).toEqual({ level: "spent", pct: 100 });
    expect(roomBudgetState(1300, 1000)).toEqual({ level: "spent", pct: 130 });
  });

  it("reads a typed budget, and knows what is not one", () => {
    expect(parseRoomBudget("")).toBe(0);
    expect(parseRoomBudget("  ")).toBe(0);
    expect(parseRoomBudget("150,000")).toBe(150000);
    expect(parseRoomBudget("1 000 000")).toBe(1000000);
    expect(parseRoomBudget("0")).toBe(0);
    for (const bad of ["abc", "-5", "1.5", "1e6", "１２３"]) expect(parseRoomBudget(bad)).toBeNull();
  });

  it("says what each audit line records", () => {
    expect(roomAuditText({ seq: 1, ts: 1, kind: "ask", actor: "bob", detail: "写周报" }, t)).toBe('rooms.au_ask{"actor":"bob","subject":"","detail":"写周报"}');
    expect(roomAuditText({ seq: 2, ts: 1, kind: "approve", actor: "alice", subject: "write", detail: "report.md" }, t))
      .toBe('rooms.au_approve{"actor":"alice","subject":"write","detail":"report.md"}');
    // Spend is input plus output, in full.
    expect(roomAuditText({ seq: 3, ts: 1, kind: "usage", actor: "bob", usage: { input: 12000, output: 345 } }, t)).toBe('rooms.au_usage{"actor":"bob","tokens":"12,345"}');
    // Changes to the room read as they do in the conversation.
    expect(roomAuditText({ seq: 4, ts: 1, kind: "role_viewer", actor: "alice", subject: "carol" }, t)).toBe('rooms.ev_role_viewer{"actor":"alice","subject":"carol"}');
    expect(roomAuditText({ seq: 5, ts: 1, kind: "budget", actor: "alice", subject: "150000" }, t)).toBe('rooms.ev_budget{"actor":"alice","tokens":"150,000"}');
    expect(roomAuditText({ seq: 6, ts: 1, kind: "budget", actor: "alice", subject: "0" }, t)).toBe('rooms.ev_budget_none{"actor":"alice"}');
    // A kind this build does not know is shown by name, never dropped.
    expect(roomAuditText({ seq: 7, ts: 1, kind: "something_new", actor: "alice", subject: "x" }, t)).toBe("alice · something_new · x");
  });

  it("has a sentence in every language for every kind the audit can be narrowed to", () => {
    const own = new Set(["ask", "steer", "usage", "approve", "deny", "answer", "model", "policy", "rewind", "compact",
      "join_requested", "join_withdrawn", "join_declined", "file_save", "file_mkdir", "file_rename", "file_delete", "upload", "recall", "auto",
      "lend", "lend_share", "lend_withhold"]);
    const key = (kind: string) => (own.has(kind) ? `au_${kind}` : kind === "participation" ? "ev_participation_mention" : `ev_${kind}`);
    for (const [locale, messages] of Object.entries(roomMessages.messages)) {
      for (const [group, kinds] of Object.entries(ROOM_AUDIT_GROUPS)) {
        expect(messages, `${locale}: auditGroup_${group}`).toHaveProperty(`auditGroup_${group}`);
        for (const kind of kinds) expect(messages, `${locale}: ${kind}`).toHaveProperty(key(kind));
      }
    }
  });

  it("names the Agent's speaking up unasked in the ledger and the usage", () => {
    expect(roomActorName(ROOM_AUTO_ACTOR, t)).toBe("rooms.autoActor");
    expect(roomActorName("bob", t)).toBe("bob");
    expect(roomAuditText({ seq: 8, ts: 1, kind: "auto", actor: ROOM_AUTO_ACTOR, subject: "wait", detail: "carol 说她去查", usage: { input: 300, output: 20 } }, t))
      .toBe('rooms.au_auto{"outcome":"rooms.autoOutcome_wait","detail":"carol 说她去查"}');
    expect(roomAuditText({ seq: 9, ts: 1, kind: "usage", actor: ROOM_AUTO_ACTOR, usage: { input: 1, output: 1 } }, t)).toBe('rooms.au_usage{"actor":"rooms.autoActor","tokens":"2"}');
    // An outcome this build does not know is shown as it is.
    expect(roomAuditText({ seq: 10, ts: 1, kind: "auto", actor: ROOM_AUTO_ACTOR, subject: "later" }, t)).toBe('rooms.au_auto{"outcome":"later","detail":""}');
    for (const [locale, messages] of Object.entries(roomMessages.messages)) {
      for (const k of ["modeAuto", "participationAutoHint", "ev_participation_auto", "autoActor", "autoTag", "autoJudged",
        "autoOutcome_speak", "autoOutcome_wait", "autoOutcome_no", "autoOutcome_held", "autoOutcome_stale"]) {
        expect(messages, `${locale}: ${k}`).toHaveProperty(k);
      }
    }
  });

  it("says who lent what and what became of each result", () => {
    expect(roomAuditText({ seq: 11, ts: 1, kind: "lend", actor: "alice", subject: "fx" }, t)).toBe('rooms.au_lend{"actor":"alice","subject":"fx","detail":""}');
    expect(roomAuditText({ seq: 12, ts: 1, kind: "lend_withhold", actor: "alice", subject: "fx · whoami", detail: "timeout" }, t))
      .toBe('rooms.au_lend_withhold{"actor":"alice","subject":"fx · whoami","detail":"rooms.lendReason_timeout"}');
    for (const [locale, messages] of Object.entries(roomMessages.messages)) {
      for (const k of ["lendToggle", "lendHint", "lentMine", "lentOthers", "lentView", "lentShare", "lentWithhold", "lendReason_declined", "lendReason_timeout", "lendReason_stopped"]) {
        expect(messages, `${locale}: ${k}`).toHaveProperty(k);
      }
    }
  });

  it("announces a budget change in the room", () => {
    expect(roomEventText({ kind: "budget", actor: "alice", subject: "2000000" }, t)).toBe('rooms.ev_budget{"actor":"alice","tokens":"2,000,000"}');
    expect(roomEventText({ kind: "budget", actor: "alice", subject: "0" }, t)).toBe('rooms.ev_budget_none{"actor":"alice"}');
  });
});

const line = (seq: number, ts: number, extra: Partial<RoomLogEntry> = {}): RoomLogEntry => ({ seq, id: `r${seq}`, ts, kind: "chat", text: `line ${seq}`, author: { id: "u_b", name: "bob" }, ...extra });

describe("members talking among themselves", () => {
  it("keeps one copy of each line, the newest, in seq order", () => {
    const log = [line(1, 10), line(3, 30)];
    const merged = mergeRoomLog(log, [line(2, 20), { ...line(3, 30), text: "", recalled: true }]);
    expect(merged.map((e) => e.seq)).toEqual([1, 2, 3]);
    expect(merged[2]).toMatchObject({ recalled: true, text: "" });
    expect(log).toHaveLength(2);
    expect(mergeRoomLog(log, [])).not.toBe(log);
  });

  it("places lines after the exchange they were written during, older ones first", () => {
    const entries = [line(1, 5), line(2, 15), line(3, 25, { kind: "answer" }), line(4, 26), line(5, 40, { kind: "system", event: "renamed" })];
    const { lead, after } = placeRoomLines([10, undefined, 20, 30], entries);
    expect(lead.map((e) => e.seq)).toEqual([1]);
    // The exchange without a start time shares its predecessor's, so a line
    // written after both follows the later of the two.
    expect(after.map((xs) => xs.map((e) => e.seq))).toEqual([[], [2], [4], [5]]);
    expect(placeRoomLines([], entries).lead.map((e) => e.seq)).toEqual([1, 2, 4, 5]);
  });

  it("offers recall to the author for ten minutes", () => {
    const own = line(1, 1_000, { author: { id: "u_a", name: "alice" } });
    expect(canRecallRoomLine(own, "alice", 1_000 + 599_000)).toBe(true);
    expect(canRecallRoomLine(own, "alice", 1_000 + 601_000)).toBe(false);
    expect(canRecallRoomLine(own, "bob", 2_000)).toBe(false);
    expect(canRecallRoomLine({ ...own, recalled: true }, "alice", 2_000)).toBe(false);
    expect(canRecallRoomLine({ ...own, kind: "system" }, "alice", 2_000)).toBe(false);
  });

  it("reads who a draft calls out", () => {
    const members = ["alice", "bob", "bobby", "张三"];
    expect(roomMentions("@bob 你看下", "数据助手", members, "alice")).toEqual({ agent: false, members: ["bob"] });
    expect(roomMentions("@bobby and @bob", "数据助手", members, "alice")).toEqual({ agent: false, members: ["bobby", "bob"] });
    expect(roomMentions("@bobx 不是成员", "数据助手", members, "alice").members).toEqual([]);
    expect(roomMentions("@数据助手帮我整理", "数据助手", members, "alice")).toEqual({ agent: true, members: [] });
    expect(roomMentions("@agent 帮我整理，@张三看一下", "数据助手", members, "alice")).toEqual({ agent: true, members: ["张三"] });
    expect(roomMentions("mail bob@bob.example", "数据助手", members, "alice")).toEqual({ agent: false, members: [] });
    expect(roomMentions("@alice 我自己", "数据助手", members, "alice").members).toEqual([]);
    expect(roomMentions("你好@bob", "数据助手", members, "alice").members).toEqual(["bob"]);
  });

  it("highlights the names a line calls out", () => {
    expect(roomLineSegments("hi @bob, and @carol", ["bob"])).toEqual([{ text: "hi " }, { text: "@bob", mention: "bob" }, { text: ", and @carol" }]);
    expect(roomLineSegments("plain", [])).toEqual([{ text: "plain" }]);
  });

  it("sends chat to the room only when the room keeps chat and the draft is plain text", () => {
    expect(roomDestination("mention", false, true)).toBe("room");
    expect(roomDestination("mention", true, true)).toBe("agent");
    expect(roomDestination("mention", false, false)).toBe("agent");
    expect(roomDestination("every", false, true)).toBe("agent");
    expect(roomDestination(undefined, false, true)).toBe("agent");
    // A room whose Agent may speak up unasked keeps chat like "mention".
    expect(roomDestination("auto", false, true)).toBe("room");
    expect(roomDestination("auto", true, true)).toBe("agent");
    expect(roomKeepsChatIn("auto") && roomKeepsChatIn("mention") && !roomKeepsChatIn("every") && !roomKeepsChatIn(undefined)).toBe(true);
    expect(roomEventText({ kind: "participation", actor: "alice", subject: "auto" }, t)).toBe('rooms.ev_participation_auto{"actor":"alice"}');
  });

  it("tells which of a room's Agents a draft is for", () => {
    const agents = [{ agent_id: "a1", name: "周报助手" }, { agent_id: "a2", name: "Data Bot" }, { agent_id: "a3", name: "Data" }];
    expect(roomNamedAgents("@Data Bot 算一下", agents, "a1")).toEqual(["a2"]);
    // The longer name wins over its prefix, and the alias is the page's own.
    expect(roomNamedAgents("@Data 看看", agents, "a1")).toEqual(["a3"]);
    expect(roomNamedAgents("@Agent 总结", agents, "a2")).toEqual(["a2"]);
    expect(roomNamedAgents("@周报助手 和 @Data Bot 一起", agents, "a1")).toEqual(["a1", "a2"]);
    expect(roomNamedAgents("没有点名", agents, "a1")).toEqual([]);
  });

  it("draws another Agent's answers among the chat, never the page's own", () => {
    const theirs = line(7, 50, { kind: "answer", agent: { id: "a2", name: "Data Bot" }, text: "2300", author: { id: "u_a", name: "alice" } });
    const mine = line(8, 60, { kind: "answer", agent: { id: "a1", name: "周报助手" }, text: "写好了" });
    const legacy = line(9, 70, { kind: "answer" });
    expect(otherAgentAnswer(theirs, "a1") && !otherAgentAnswer(mine, "a1") && !otherAgentAnswer(legacy, "a1") && !otherAgentAnswer(theirs, "")).toBe(true);
    expect(placeRoomLines([10], [theirs, mine, legacy], "a1").after[0]!.map((e) => e.seq)).toEqual([7]);
    expect(placeRoomLines([10], [theirs, mine, legacy]).after[0]).toEqual([]);
  });

  it("reads an Agent's Markdown excerpt as plain text", () => {
    expect(roomPlainText("**2300**\n\n依据：`2580 − 280`")).toBe("2300\n\n依据：2580 − 280");
    expect(roomPlainText("## 结论\n- 第一点\n* 第二点")).toBe("结论\n• 第一点\n• 第二点");
    // A lone asterisk or a product name with underscores stays.
    expect(roomPlainText("3 * 4 = 12，见 file_name_v2.csv")).toBe("3 * 4 = 12，见 file_name_v2.csv");
  });

  it("offers every Agent of the room in the @ picker", () => {
    const c = roomMentionCandidates("", "周报助手", ["alice", "bob"], "alice", [], ["Data Bot"]);
    expect(c.map((x) => [x.name, x.kind])).toEqual([["周报助手", "agent"], ["Data Bot", "agent"], ["bob", "member"]]);
    expect(roomMentionCandidates("dat", "周报助手", ["alice", "bob"], "alice", [], ["Data Bot"]).map((x) => x.name)).toEqual(["Data Bot"]);
  });

  it("offers the Agent first, then members by how well they match", () => {
    const members = ["alice", "bob", "carol", "rebob"];
    expect(roomMentionCandidates("", "数据助手", members, "alice", ["bob"])).toEqual([
      { name: "数据助手", kind: "agent", online: true },
      { name: "bob", kind: "member", online: true },
      { name: "carol", kind: "member", online: false },
      { name: "rebob", kind: "member", online: false },
    ]);
    expect(roomMentionCandidates("bo", "数据助手", members, "alice", []).map((c) => c.name)).toEqual(["bob", "rebob"]);
    expect(roomMentionCandidates("ag", "数据助手", members, "alice", []).map((c) => c.name)).toEqual(["数据助手"]);
    expect(roomMentionCandidates("ali", "数据助手", members, "alice", [])).toEqual([]);
  });

  it("describes participation changes and system lines", () => {
    expect(roomEventText({ kind: "participation", actor: "alice", subject: "every" }, t)).toBe('rooms.ev_participation_every{"actor":"alice"}');
    expect(roomEventText({ kind: "participation", actor: "alice", subject: "mention" }, t)).toBe('rooms.ev_participation_mention{"actor":"alice"}');
    expect(roomSystemText(line(1, 1, { kind: "system", event: "member_added", subject: "carol", author: { id: "u_a", name: "alice" } }), t))
      .toBe('rooms.ev_member_added{"actor":"alice","subject":"carol"}');
  });

  it("says what a recall did to the line and its files", () => {
    expect(roomRecallNotice({ seen_by_agent: false }, t)).toBe("rooms.recallDone");
    expect(roomRecallNotice({ seen_by_agent: false, files_removed: 2, files_kept: 0 }, t)).toBe('rooms.recallDone · rooms.recallFilesRemoved{"n":2}');
    expect(roomRecallNotice({ seen_by_agent: true, files_removed: 0, files_kept: 1 }, t)).toBe('rooms.recallSeen · rooms.recallFilesKept{"n":1}');
    expect(roomRecallNotice({ seen_by_agent: false, files_removed: 1, files_kept: 2 }, t))
      .toBe('rooms.recallDone · rooms.recallFilesRemoved{"n":1} · rooms.recallFilesKept{"n":2}');
  });

  it("notes what the Agent read alongside a request, images included", () => {
    expect(roomContextNote({ count: 3, omitted: 0 }, t)).toBe('rooms.agentSaw{"n":3}');
    expect(roomContextNote({ count: 30, omitted: 4, images: 0 }, t)).toBe('rooms.agentSawOmitted{"n":30,"m":4}');
    expect(roomContextNote({ count: 3, omitted: 0, images: 2 }, t)).toBe('rooms.agentSaw{"n":3}rooms.agentSawImages{"n":2}');
  });

  it("writes file sizes the way a bubble shows them", () => {
    expect(roomFileSize(undefined)).toBe("");
    expect(roomFileSize(512)).toBe("512 B");
    expect(roomFileSize(2048)).toBe("2.0 KB");
    expect(roomFileSize(300 * 1024)).toBe("300 KB");
    expect(roomFileSize(5 * 1024 * 1024)).toBe("5.0 MB");
  });

  it("reads how many room lines a request carried", () => {
    expect(roomEventsCounts('<room_events count="3" omitted="2">\n<msg from="bob">hi</msg>\n</room_events>')).toEqual({ count: 3, omitted: 2 });
    expect(roomEventsCounts("hello")).toBeNull();
  });
});

describe("mention pills", () => {
  it("marks each @mention as an Agent or a member, by the server's rules", () => {
    const agents = ["写作", "写作伙伴"];
    const members = ["test1", "bob"];
    const text = "@写作伙伴 帮 @test1 看看，@Agent 也行，mail@bob.com 不算，@bobby 也不是";
    const spans = roomMentionSpans(text, agents, members);
    expect(spans.map((s) => [text.slice(s.start, s.end), s.kind])).toEqual([
      ["@写作伙伴", "agent"],
      ["@test1", "member"],
      ["@Agent", "agent"],
    ]);
  });

  it("finds nothing outside the room's names", () => {
    expect(roomMentionSpans("@nobody hi", ["写作"], ["bob"])).toEqual([]);
    expect(roomMentionSpans("", ["写作"], ["bob"])).toEqual([]);
  });
});
