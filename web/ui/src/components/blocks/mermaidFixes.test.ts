import { beforeAll, describe, expect, it } from "vitest";
import { firstAccepted, type BlockCheck } from "./blockRepair";
import { mermaidKind } from "./diagramKind";
import { mermaidCandidates } from "./mermaidFixes";

// The fixes are judged by mermaid's own parser, as on the page. Mermaid
// sanitizes labels with DOMPurify, which has nothing to work on without a DOM:
// in this test run its instance is given the few methods mermaid calls, before
// mermaid loads, and labels pass through as they are. Parsing is what is
// tested, and of drawing what needs no DOM: a gantt chart's tasks, which
// mermaid only works out when it draws one (the page's check draws).
let parse: (text: string) => Promise<unknown>;
let tasksOf: (text: string) => Promise<unknown>;
beforeAll(async () => {
  const purifier = (await import("dompurify")).default as unknown as Record<string, unknown>;
  Object.assign(purifier, { addHook() {}, removeHook() {}, removeHooks() {}, removeAllHooks() {}, sanitize: (text: string) => text });
  const mermaid = (await import("mermaid")).default;
  mermaid.initialize({ startOnLoad: false, securityLevel: "strict" });
  parse = (text) => mermaid.parse(text);
  const api = (mermaid as unknown as { mermaidAPI: { getDiagramFromText(text: string): Promise<{ db: { getTasks?(): unknown } }> } }).mermaidAPI;
  tasksOf = async (text) => (await api.getDiagramFromText(text)).db.getTasks?.();
}, 60_000);

async function check(text: string): Promise<BlockCheck<true>> {
  try {
    await parse(text);
    if (mermaidKind(text) === "gantt") await tasksOf(text);
    return { ok: true, value: true };
  } catch (cause) {
    return { ok: false, error: String((cause as Error).message) };
  }
}
const mend = (source: string) => Promise.resolve(firstAccepted(source, mermaidCandidates, check));

describe("a Mermaid source mended before anyone asks a model", () => {
  const mended: [string, string, string][] = [
    ["a label with parentheses",
      "flowchart TD\n  A[开始] --> B[处理(重试)]",
      "flowchart TD\n  A[开始] --> B[\"处理(重试)\"]"],
    ["labels with brackets in several shapes, and a link's text",
      "flowchart TD\n  A{是否(成功)?} -->|否(超时)| B(开始(登录))\n  B --> C[[子程序(x)]]\n  C --> D[(数据库(主))]\n  D --> E[第[1]步]",
      "flowchart TD\n  A{\"是否(成功)?\"} -->|\"否(超时)\"| B(\"开始(登录)\")\n  B --> C[[\"子程序(x)\"]]\n  C --> D[(\"数据库(主)\")]\n  D --> E[\"第[1]步\"]"],
    ["a quote and a bar inside a label",
      "flowchart LR\n  A[他说\"好\"] --> B[选项|说明]",
      "flowchart LR\n  A[\"他说#quot;好#quot;\"] --> B[\"选项|说明\"]"],
    ["a subgraph title with parentheses",
      "flowchart TD\n  subgraph 子图(一)\n    A --> B\n  end",
      "flowchart TD\n  subgraph \"子图(一)\"\n    A --> B\n  end"],
    ["a code fence nested inside the block",
      "```mermaid\nflowchart TD\n  A --> B\n```",
      "flowchart TD\n  A --> B"],
    ["full-width semicolons ending lines",
      "flowchart TD；\n  A --> B；\n  B --> C",
      "flowchart TD\n  A --> B\n  B --> C"],
    ["arrows written with dashes or an arrow sign, outside the labels",
      "graph LR\n  A——>B\n  B —> C[去→来]\n  C → D",
      "graph LR\n  A-->B\n  B --> C[去→来]\n  C --> D"],
    ["a link's text between full-width bars, and a node in full-width brackets",
      "flowchart TD\n  A【开始】 -->｜是｜ B",
      "flowchart TD\n  A[\"开始\"] -->|是| B"],
    ["a message opened with a full-width colon",
      "sequenceDiagram\n  用户->>服务器：登录\n  服务器-->>用户： 返回：成功\n  Note right of 用户：等待",
      "sequenceDiagram\n  用户->>服务器: 登录\n  服务器-->>用户: 返回：成功\n  Note right of 用户: 等待"],
    ["a pie slice's value after a full-width colon",
      "pie title 占比\n  \"A\" ： 30\n  \"B\" : 70",
      "pie title 占比\n  \"A\": 30\n  \"B\" : 70"],
    ["fixes that are needed together",
      "```\nflowchart TD\n  A[输入(文本)] -->｜校验｜ B{通过？}；\n```",
      "flowchart TD\n  A[\"输入(文本)\"] -->|校验| B{通过？}"],
  ];
  it.each(mended)("%s", async (_, source, want) => {
    expect((await check(source)).ok, "the source itself must not parse").toBe(false);
    const verdict = await mend(source);
    expect(verdict.ok && verdict.text).toBe(want);
  });

  it("offers nothing for a source that needs none of the fixes", () => {
    expect(mermaidCandidates("flowchart TD\n  A[开始] --> B{\"判断(x)\"}\n  B -->|是| C")).toEqual([]);
    expect(mermaidCandidates("sequenceDiagram\n  A->>B: 你好：世界")).toEqual([]);
  });

  // A fix that parses is not enough: what is drawn must still say what was
  // written. Every colon of a journey's task is the syntax's own, a title or a
  // section says what it says, and a full-width semicolon is part of a
  // message's text everywhere but at the end of a flowchart's statement.
  const meaningKept: [string, string, string][] = [
    ["a journey task's score and actors, every colon of it",
      "journey\n  title 我的一天\n  section 上班\n    写代码：5：我\n    开会: 3: 我",
      "journey\n  title 我的一天\n  section 上班\n    写代码: 5: 我\n    开会: 3: 我"],
    ["a semicolon at the end of a message",
      "sequenceDiagram\n  用户->>服务器：登录；\n  服务器-->>用户: 成功",
      "sequenceDiagram\n  用户->>服务器: 登录；\n  服务器-->>用户: 成功"],
    ["a gantt chart's title and section",
      "gantt\n  title 项目：计划\n  dateFormat YYYY-MM-DD\n  section 阶段：一\n  任务一 ：a1, 2024-01-01, 3d",
      "gantt\n  title 项目：计划\n  dateFormat YYYY-MM-DD\n  section 阶段：一\n  任务一: a1, 2024-01-01, 3d"],
    ["a pie chart's title",
      "pie title 占比：2024\n  \"A\" ： 30\n  \"B\" : 70",
      "pie title 占比：2024\n  \"A\": 30\n  \"B\" : 70"],
  ];
  it.each(meaningKept)("keeps what is written: %s", async (_, source, want) => {
    expect((await check(source)).ok, "the source itself must not parse").toBe(false);
    const verdict = await mend(source);
    expect(verdict.ok && verdict.text).toBe(want);
  });

  it("never touches an accessible title or description", () => {
    const source = "sequenceDiagram\n  accTitle：登录过程\n  accDescr：用户登录；\n  用户->>服务器：登录";
    for (const candidate of mermaidCandidates(source)) {
      expect(candidate).toContain("\n  accTitle：登录过程\n  accDescr：用户登录；\n");
    }
  });

  const beyond: [string, string][] = [
    ["a reserved word as a node", "flowchart TD\n  A --> end"],
    ["an unknown diagram type", "flowchat TD\n  A --> B"],
    ["a link's text after a colon in a flowchart", "flowchart TD\n  A-->B: 文本"],
    ["an unclosed bracket", "flowchart TD\n  A[开始 --> B"],
    ["prose", "这是一张流程图"],
  ];
  it.each(beyond)("leaves %s to the model", async (_, source) => {
    expect((await mend(source)).ok).toBe(false);
  });
});

describe("a shape whose brackets are more than one character", () => {
  // Mermaid reads [/ /], [\ \], [/ \], [\ /] and ((( ))) as shapes of their
  // own: a label inside one is quoted inside it, and one already quoted is
  // left as it is, whatever the other labels need.
  const mended: [string, string, string][] = [
    ["a parallelogram's label", "flowchart TD\n  A[/输入(文件)/] --> B", 'flowchart TD\n  A[/"输入(文件)"/] --> B'],
    ["the other parallelogram's label", "flowchart TD\n  A[\\输出(文件)\\] --> B", 'flowchart TD\n  A[\\"输出(文件)"\\] --> B'],
    ["a trapezoid's label", "flowchart TD\n  A[/处理(x)\\] --> B", 'flowchart TD\n  A[/"处理(x)"\\] --> B'],
    ["the other trapezoid's label", "flowchart TD\n  A[\\处理(x)/] --> B", 'flowchart TD\n  A[\\"处理(x)"/] --> B'],
    ["a double circle's label", "flowchart TD\n  A(((结束(x)))) --> B", 'flowchart TD\n  A((("结束(x)"))) --> B'],
    ["a quoted parallelogram, beside a label that needs quotes", 'flowchart TD\n  A[/"输入(文件)"/] --> B[处理(重试)]', 'flowchart TD\n  A[/"输入(文件)"/] --> B["处理(重试)"]'],
    ["a quoted trapezoid, beside a label that needs quotes", 'flowchart TD\n  A[\\"处理(x)"/] --> B[处理(重试)]', 'flowchart TD\n  A[\\"处理(x)"/] --> B["处理(重试)"]'],
    ["a quoted double circle, beside a label that needs quotes", 'flowchart TD\n  A((("结束"))) --> B[处理(重试)]', 'flowchart TD\n  A((("结束"))) --> B["处理(重试)"]'],
    ["a plain double circle, beside a label that needs quotes", "flowchart TD\n  A(((结束))) --> B[处理(重试)]", 'flowchart TD\n  A(((结束))) --> B["处理(重试)"]'],
  ];
  it.each(mended)("%s", async (_, source, want) => {
    expect((await check(source)).ok, "the source itself must not parse").toBe(false);
    expect((await check(want)).ok, "what the author meant parses").toBe(true);
    const verdict = await mend(source);
    expect(verdict.ok && verdict.text).toBe(want);
  });
});

describe("what a fix leaves as it was written", () => {
  // Each of these sources has one slip a fix is for, and beside it something
  // that looks like another but is the author's text: a full-width arrow in
  // a link's text, a flag's label or the front matter; a full-width colon in
  // an alias, a quoted label, a loop's label, an attribute's comment, a task's
  // name; a bracket inside a quoted label; full-width brackets in a link's
  // text. What is drawn must be what was written, with only the slip mended.
  const mended: [string, string, string][] = [
    ["an arrow inside a link's text, beside a label that needs quotes",
      "flowchart LR\n  A -- 去→来 --> B\n  C[处理(重试)] --> A",
      'flowchart LR\n  A -- 去→来 --> B\n  C["处理(重试)"] --> A'],
    ["arrows inside a dotted and a thick link's text, beside a label that needs quotes",
      "flowchart LR\n  A -. 去→来 .-> B\n  B == 甲→乙 ==> C\n  C --> D[处理(x)]",
      'flowchart LR\n  A -. 去→来 .-> B\n  B == 甲→乙 ==> C\n  C --> D["处理(x)"]'],
    ["an arrow inside a flag's label, beside a label that needs quotes",
      "flowchart LR\n  A>去→来] --> B\n  C[处理(重试)] --> A",
      'flowchart LR\n  A>去→来] --> B\n  C["处理(重试)"] --> A'],
    ["an arrow in the front matter's title, beside a label that needs quotes",
      "---\ntitle: 流程→结果\n---\nflowchart TD\n  A[处理(重试)] --> B",
      '---\ntitle: 流程→结果\n---\nflowchart TD\n  A["处理(重试)"] --> B'],
    ["an arrow between two nodes, beside one inside a link's text",
      "flowchart LR\n  A → B\n  B -- 甲→乙 --> C",
      "flowchart LR\n  A --> B\n  B -- 甲→乙 --> C"],
    ["full-width brackets inside a link's text, beside a label that needs quotes",
      "flowchart LR\n  A -- 见【附录】 --> B\n  C[处理(重试)] --> A",
      'flowchart LR\n  A -- 见【附录】 --> B\n  C["处理(重试)"] --> A'],
    ["brackets inside a link's text, beside a label that needs quotes",
      "flowchart LR\n  A -- 见[附录(一)] --> B\n  C[处理(重试)] --> A",
      'flowchart LR\n  A -- 见[附录(一)] --> B\n  C["处理(重试)"] --> A'],
    // Between full-width bars a link's text is the author's as between ASCII
    // ones: the bars are mended, and nothing inside them.
    ["an arrow inside a link's text between full-width bars, beside a label that needs quotes",
      "flowchart LR\n  A -->｜是→否｜ B\n  C[处理(重试)] --> A",
      'flowchart LR\n  A -->|是→否| B\n  C["处理(重试)"] --> A'],
    ["full-width brackets inside a link's text between full-width bars, beside a label that needs quotes",
      "flowchart LR\n  A -->｜见【附录】｜ B\n  C[处理(重试)] --> A",
      'flowchart LR\n  A -->|见【附录】| B\n  C["处理(重试)"] --> A'],
    ["parentheses inside a link's text between full-width bars",
      "flowchart LR\n  A →｜是(Y)｜ B",
      'flowchart LR\n  A -->|"是(Y)"| B'],
    ["a quoted label with a closing bracket in it, beside a label that needs quotes",
      'flowchart TD\n  A("右括号)") --> B[处理(重试)]',
      'flowchart TD\n  A("右括号)") --> B["处理(重试)"]'],
    ["an alias with a full-width colon, beside a message that needs one",
      "sequenceDiagram\n  participant A as 用户：张三\n  A->>B：登录",
      "sequenceDiagram\n  participant A as 用户：张三\n  A->>B: 登录"],
    ["a loop's label with a full-width colon, beside a message that needs one",
      "sequenceDiagram\n  loop 每天：检查\n    A->>+B：登录\n    B-->>-A：好的\n  end",
      "sequenceDiagram\n  loop 每天：检查\n    A->>+B: 登录\n    B-->>-A: 好的\n  end"],
    ["a note over two participants",
      "sequenceDiagram\n  A->>B: x\n  Note over A,B：说明",
      "sequenceDiagram\n  A->>B: x\n  Note over A,B: 说明"],
    ["a quoted slice name with a full-width colon, beside a slice that needs one",
      'pie\n  "甲：一" : 30\n  "乙" ： 70',
      'pie\n  "甲：一" : 30\n  "乙": 70'],
    ["an attribute's comment with a full-width colon, beside a relation that needs one",
      'erDiagram\n  CUSTOMER {\n    string name "姓名：全称"\n  }\n  CUSTOMER ||--o{ ORDER ：places',
      'erDiagram\n  CUSTOMER {\n    string name "姓名：全称"\n  }\n  CUSTOMER ||--o{ ORDER: places'],
    ["a quoted state label with a full-width colon, beside a note that needs one",
      'stateDiagram-v2\n  state "等待：确认" as S1\n  note right of S1 ：说明',
      'stateDiagram-v2\n  state "等待：确认" as S1\n  note right of S1: 说明'],
    ["a class relation's label, its cardinalities quoted",
      'classDiagram\n  A "1" --> "*" B ：拥有\n  A <|-- C ：继承',
      'classDiagram\n  A "1" --> "*" B: 拥有\n  A <|-- C: 继承'],
    ["a class relation whose quoted cardinality has a full-width colon",
      'classDiagram\n  A "1：n" --> B ：拥有',
      'classDiagram\n  A "1：n" --> B: 拥有'],
    ["a journey task named with a full-width colon, its separators ASCII, beside one that needs them",
      "journey\n  title 一天\n  section 上班\n    评审：代码: 5: 我\n    写代码：5：我",
      "journey\n  title 一天\n  section 上班\n    评审：代码: 5: 我\n    写代码: 5: 我"],
    ["a gantt task named with a full-width colon, its separator ASCII, beside one that needs one",
      "gantt\n  dateFormat YYYY-MM-DD\n  section S\n  评审：代码 : a1, 2024-01-01, 3d\n  任务B ：b1, 2024-01-05, 2d",
      "gantt\n  dateFormat YYYY-MM-DD\n  section S\n  评审：代码 : a1, 2024-01-01, 3d\n  任务B: b1, 2024-01-05, 2d"],
    // The separators of a gantt task are mended together: with its colon
    // alone mended, mermaid reads the task and cannot draw it.
    ["a gantt task whose separators are all full-width",
      "gantt\n  dateFormat YYYY-MM-DD\n  section S\n  任务A ：a1，2024-01-01，3d",
      "gantt\n  dateFormat YYYY-MM-DD\n  section S\n  任务A: a1, 2024-01-01, 3d"],
    ["a gantt task whose commas are full-width after an ASCII colon",
      "gantt\n  dateFormat YYYY-MM-DD\n  section S\n  任务A : a1，2024-01-01，3d",
      "gantt\n  dateFormat YYYY-MM-DD\n  section S\n  任务A : a1, 2024-01-01, 3d"],
    // A quote that opens a label and never closes is the label's string, not
    // a character to show.
    ["a label opened with a quote that never closes",
      'flowchart TD\n  A["未闭合引号] --> B',
      'flowchart TD\n  A["未闭合引号"] --> B'],
  ];
  it.each(mended)("%s", async (_, source, want) => {
    expect((await check(source)).ok, "the source itself must not draw").toBe(false);
    expect((await check(want)).ok, "what the author meant draws").toBe(true);
    const verdict = await mend(source);
    expect(verdict.ok && verdict.text).toBe(want);
  });

  // Where a full-width colon is not one the syntax needs, or which one it is
  // cannot be told, nothing is guessed: no candidate changes the line.
  const untouched: [string, string, string][] = [
    ["a subgraph title in full-width brackets", "flowchart TD\n  subgraph 第一阶段【准备】\n    A[处理(重试)] --> B\n  end", "  subgraph 第一阶段【准备】"],
    ["a class member given with a full-width colon", "classDiagram\n  A ：+run()\n  B <|-- C ：继承", "  A ：+run()"],
    ["a state transition mermaid reads as written", "stateDiagram-v2\n  S1 --> S2 ：开始\n  note right of S1 ：说明", "  S1 --> S2 ：开始"],
    ["a timeline period mermaid reads as written", "timeline\n  2024 ： 事件\n  2025 ： 事件 ： 另一件", "  2024 ： 事件"],
    ["a journey task with more full-width colons than a task has", "journey\n  section S\n    评审：代码：5：我", "    评审：代码：5：我"],
    ["a gantt task with two full-width colons", "gantt\n  dateFormat YYYY-MM-DD\n  section S\n  评审：代码 ：a1, 2024-01-01, 3d", "  评审：代码 ：a1, 2024-01-01, 3d"],
  ];
  it.each(untouched)("leaves %s as it is", (_, source, line) => {
    for (const candidate of mermaidCandidates(source)) expect(candidate.split("\n")).toContain(line);
  });
});

describe("the fixes on a line written to make them slow", () => {
  // As blocks/localFixCost.test.ts, for what the steps read a line with: a
  // label opened with a quote and a quote far off, a link's text never
  // closed, long runs of the characters a link is made of, a long head before
  // a full-width colon. Each must finish well under a second at 64 KiB.
  const CAP = 64 * 1024;
  const fill = (head: string, filler: string, tail = "") => {
    const room = CAP - new TextEncoder().encode(head + tail).byteLength;
    return head + filler.repeat(Math.floor(room / new TextEncoder().encode(filler).byteLength)) + tail;
  };
  const hostile: [string, string][] = [
    ["labels opened with a quote, and a quote at the end", fill("flowchart TD\n  ", 'A["a] ', '"')],
    ["labels opened with a quote, and blanks after the far quote", fill("flowchart TD\n  ", 'A["a] ', '"' + " ".repeat(2000))],
    ["a link's text that never closes", fill("flowchart TD\n  A -- ", "去→来 ")],
    ["many links' openings", fill("flowchart TD\n  A ", "-- a ")],
    ["a long run of dots", fill("flowchart TD\n  A ", ".", "B")],
    ["a long run of equals signs", fill("flowchart TD\n  A ", "=", "B")],
    ["dotted openings", fill("flowchart TD\n  A ", "-. a ")],
    ["full-width arrows with long gaps", fill("flowchart TD\n  A", " ".repeat(500) + "→")],
    ["links' texts between full-width bars", fill("flowchart TD\n  A ", "-->｜a｜ B ")],
    ["a long gap between a link and full-width bars", fill("flowchart TD\n  A -->", " ", "｜a｜ B")],
    ["full-width bars that never close", fill("flowchart TD\n  A ", "-->｜")],
    ["flags that never close", fill("flowchart TD\n  ", "A>(")],
    ["quotes", fill("flowchart TD\n  A", '"')],
    ["a long head before a full-width colon", fill("sequenceDiagram\n  ", "A", "->>B：x")],
    ["a long head with arrows before a full-width colon", fill("sequenceDiagram\n  ", "A->>", "B：x")],
    ["a class line of relations", fill("classDiagram\n  ", "A <|-- ", "B ：x")],
    ["a journey task of full-width colons", fill("journey\n  section S\n    ", "a：")],
    ["a gantt task of full-width commas", fill("gantt\n  dateFormat YYYY-MM-DD\n  section S\n  任务 ：", "a，")],
    ["a pie slice with a long gap", fill('pie\n  "A"', " ", "：1")],
  ];
  it.each(hostile)("%s", (_, source) => {
    expect(new TextEncoder().encode(source).byteLength).toBeLessThanOrEqual(CAP);
    const start = performance.now();
    mermaidCandidates(source);
    expect(performance.now() - start).toBeLessThan(1_000);
  });
});
