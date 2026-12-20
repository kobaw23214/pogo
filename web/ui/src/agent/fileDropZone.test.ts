import { describe, expect, it, vi } from "vitest";
import { carriesFiles, draggedCount, useFileDropZone, type DragLike } from "./fileDropZone";

const files = (n: number | null): DragLike => ({
  dataTransfer: { types: ["Files"], items: n === null ? undefined : Array.from({ length: n }, () => ({ kind: "file" })) },
  preventDefault: vi.fn(),
});
const text: DragLike = { dataTransfer: { types: ["text/plain"], items: [{ kind: "string" }] }, preventDefault: vi.fn() };

describe("what a drag carries", () => {
  it("is files only when the browser says so", () => {
    expect(carriesFiles(files(2))).toBe(true);
    expect(carriesFiles(text)).toBe(false);
    expect(carriesFiles({})).toBe(false);
  });

  it("is counted when the browser lists it, and unknown otherwise", () => {
    expect(draggedCount(files(3))).toBe(3);
    expect(draggedCount(files(null))).toBeNull();
    expect(draggedCount({ dataTransfer: { types: ["Files"], items: [] } })).toBeNull();
    expect(draggedCount({ dataTransfer: { types: ["Files", "text/plain"], items: [{ kind: "file" }, { kind: "string" }] } })).toBe(1);
  });
});

describe("files held over the input", () => {
  it("turn the frame on, with how many, and off when the drag has left every element inside", () => {
    const zone = useFileDropZone();
    zone.onEnter(files(3)); // the card
    zone.onEnter(files(3)); // the textarea inside it
    expect([zone.over.value, zone.count.value]).toEqual([true, 3]);
    zone.onLeave(files(3));
    expect(zone.over.value).toBe(true);
    zone.onLeave(files(3));
    expect([zone.over.value, zone.count.value]).toEqual([false, null]);
  });

  it("let the drop happen and ask for a copy cursor", () => {
    const zone = useFileDropZone();
    const event = files(1);
    zone.onEnter(event);
    zone.onOver(event);
    expect(event.preventDefault).toHaveBeenCalled();
    expect(event.dataTransfer!.dropEffect).toBe("copy");
  });

  it("go on when the drag began over the card and no enter was seen", () => {
    const zone = useFileDropZone();
    zone.onOver(files(2));
    expect([zone.over.value, zone.count.value]).toEqual([true, 2]);
    zone.onLeave(files(2));
    expect(zone.over.value).toBe(false);
  });

  it("are cleared by the drop", () => {
    const zone = useFileDropZone();
    zone.onEnter(files(2));
    zone.reset();
    expect([zone.over.value, zone.count.value]).toEqual([false, null]);
    zone.onLeave(files(2)); // a late leave changes nothing
    expect(zone.over.value).toBe(false);
  });

  it("change nothing for a dragged selection of text, or for someone who cannot attach", () => {
    const zone = useFileDropZone();
    zone.onEnter(text);
    zone.onOver(text);
    expect(zone.over.value).toBe(false);
    expect(text.preventDefault).not.toHaveBeenCalled();
    const closed = useFileDropZone(() => false);
    closed.onEnter(files(2));
    closed.onOver(files(2));
    expect(closed.over.value).toBe(false);
  });
});
