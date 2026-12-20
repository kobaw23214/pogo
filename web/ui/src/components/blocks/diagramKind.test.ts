import { describe, expect, it } from "vitest";
import { mermaidKind } from "./diagramKind";

describe("naming a Mermaid diagram by what it draws", () => {
  it("reads the kind off the first meaningful line", () => {
    expect(mermaidKind("flowchart LR\n  A --> B")).toBe("flowchart");
    expect(mermaidKind("graph TD\n  A --> B")).toBe("flowchart");
    expect(mermaidKind("sequenceDiagram\n  A->>B: hi")).toBe("sequence");
    expect(mermaidKind("classDiagram\n  class A")).toBe("class");
    expect(mermaidKind("stateDiagram-v2\n  [*] --> A")).toBe("state");
    expect(mermaidKind("erDiagram\n  A ||--o{ B : has")).toBe("er");
    expect(mermaidKind("gantt\n  title x")).toBe("gantt");
    expect(mermaidKind("pie title x\n  \"a\": 1")).toBe("pie");
    expect(mermaidKind("mindmap\n  root")).toBe("mindmap");
    expect(mermaidKind("gitGraph\n  commit")).toBe("git");
  });

  it("looks past blank lines, comments, directives and front matter", () => {
    expect(mermaidKind("\n\n%% a note\n%%{init: {'theme':'base'}}%%\nsequenceDiagram\n  A->>B: hi")).toBe("sequence");
    expect(mermaidKind("---\ntitle: 流程\n---\nflowchart LR\n  A --> B")).toBe("flowchart");
  });

  it("calls anything else a diagram", () => {
    expect(mermaidKind("quadrantChart\n  x-axis a --> b")).toBe("other");
    expect(mermaidKind("")).toBe("other");
    expect(mermaidKind("graphical nonsense")).toBe("other");
  });
});
