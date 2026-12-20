// Files dragged over the input (ui-details 21): while they hover, the input
// card — and only it — turns into a dashed frame that says what letting go
// will do, "松开，添加 3 个文件". This keeps the state: whether files are over
// the card, and how many when the browser says.
//
// Enter and leave fire for every element the pointer crosses inside the card,
// so they are counted; the frame goes when the count is back to zero, on the
// drop, or when the drag ends anywhere. Only a drag that carries files
// counts: dragging a selection of text over the input changes nothing.
import { ref } from "vue";

/** What a drag carries, as far as the page may know before the drop. */
export interface DragLike {
  dataTransfer?: {
    types?: readonly string[] | ArrayLike<string>;
    items?: ArrayLike<{ kind: string }>;
    dropEffect?: string;
  } | null;
  preventDefault?: () => void;
}

/** Whether a drag carries files at all. */
export function carriesFiles(event: DragLike): boolean {
  const types = event.dataTransfer?.types;
  return !!types && Array.from(types).includes("Files");
}

/**
 * How many things a drag carries, or null when the browser keeps that to
 * itself until the drop (Safari lists the types but not the items).
 */
export function draggedCount(event: DragLike): number | null {
  const items = event.dataTransfer?.items;
  if (!items) return null;
  const files = Array.from(items).filter((item) => item.kind === "file").length;
  return files > 0 ? files : null;
}

export function useFileDropZone(enabled: () => boolean = () => true) {
  const over = ref(false);
  const count = ref<number | null>(null);
  let depth = 0;

  function reset() {
    depth = 0;
    over.value = false;
    count.value = null;
  }
  function onEnter(event: DragLike) {
    if (!enabled() || !carriesFiles(event)) return;
    depth++;
    over.value = true;
    count.value = draggedCount(event);
  }
  function onOver(event: DragLike) {
    if (!enabled() || !carriesFiles(event)) return;
    // Without this the drop never fires; "copy" is what the cursor should say.
    event.preventDefault?.();
    if (event.dataTransfer) event.dataTransfer.dropEffect = "copy";
    if (!over.value) {
      // An enter that was missed (the drag began over the card).
      depth = Math.max(depth, 1);
      over.value = true;
      count.value = draggedCount(event);
    }
  }
  function onLeave(event: DragLike) {
    if (!over.value || !carriesFiles(event)) return;
    depth = Math.max(0, depth - 1);
    if (depth === 0) reset();
  }
  return { over, count, onEnter, onOver, onLeave, reset };
}
