import { computed, effectScope, nextTick, ref } from "vue";
import { EditorState } from "prosemirror-state";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { InputLayout, MessageInputPart } from "@/api/types";
import type { ElementPick } from "@/agent/elementPicker";
import { shortcutComposerPart, skillComposerPart, type ComposerPart } from "@/agent/composerParts";
import { composerDocument, composerDocumentParts, inlineComposerSchema } from "@/agent/inlineComposerModel";
import { composerInputParts, inputPartsBlocks } from "@/agent/orderedInput";
import type { Attachment } from "./usePageState";

const lifecycle = vi.hoisted(() => ({ cleanup: [] as (() => void)[] }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), onBeforeUnmount: (cleanup: () => void) => lifecycle.cleanup.push(cleanup) }));
import { useComposerReferences } from "./useComposerReferences";
import { useReferenceInsertion } from "./useReferenceInsertion";

const scopes: ReturnType<typeof effectScope>[] = [];
beforeEach(() => { vi.stubGlobal("localStorage", { removeItem: vi.fn(), setItem: vi.fn() }); });
afterEach(() => {
  for (const cleanup of lifecycle.cleanup.splice(0)) cleanup();
  for (const scope of scopes.splice(0)) scope.stop();
  vi.unstubAllGlobals();
});

function mount(extra: Record<string, unknown> = {}) {
  const input = ref("");
  const page = {
    input, composerBody: computed(() => input.value), composerParts: ref<ComposerPart[]>([]), composerLayout: ref<InputLayout>("top"),
    composerComposing: ref(false), composerToken: ref(null), syncingComposer: ref(false),
    current: ref("s"), stream: { switching: ref(false), inbox: ref([]) },
    inboxDrafts: { restoredMessages: () => [] },
    inlineComposer: ref({ focus: vi.fn(), setTextSelection: vi.fn() }),
    inputBox: ref({ focus: vi.fn(), selectionStart: 1, selectionEnd: 3 }),
    attachments: ref<Attachment[]>([]), composerFileCatalog: new Map(), elementPicks: ref<ElementPick[]>([]),
    saveComposerDraft: vi.fn(), pendingWorkspace: ref(null), NEW_SESSION_DRAFT_KEY: "new",
    restoreComposerDraft: vi.fn(), storeKey: (key: string) => key, persistComposerDrafts: vi.fn(),
    informationInsertSequence: ref(0), informationInserting: ref(false), informationSource: ref(null), kindOfName: () => "file",
  };
  const scope = effectScope(); scopes.push(scope);
  const references = scope.run(() => useComposerReferences(page as unknown as Parameters<typeof useComposerReferences>[0]))!;
  const insertion = scope.run(() => useReferenceInsertion({ ...page, ...references, ...extra } as unknown as Parameters<typeof useReferenceInsertion>[0]))!;
  return { page, references, insertion };
}

function typedDraft(): ComposerPart[] {
  // The same ProseMirror document and atoms as InlineComposer, typed in order.
  let editor = EditorState.create({ doc: composerDocument([]) });
  editor = editor.apply(editor.tr.insertText("文字 A"));
  editor = editor.apply(editor.tr.replaceSelectionWith(inlineComposerSchema.nodes.reference.create({ part: shortcutComposerPart({ id: "shortcut-a", title: "快捷方式", content: "快捷方式内容" }) })));
  editor = editor.apply(editor.tr.insertText("文字 B"));
  editor = editor.apply(editor.tr.replaceSelectionWith(inlineComposerSchema.nodes.reference.create({ part: skillComposerPart("office") })));
  return composerDocumentParts(editor.doc);
}
const expected: MessageInputPart[] = [
  { type: "text", text: "文字 A" },
  { type: "shortcut", shortcut_id: "shortcut-a", title: "快捷方式", text: "快捷方式内容" },
  { type: "text", text: "文字 B" },
  { type: "skill", name: "office" },
];

describe("reference insertion and ordered drafts", () => {
  it("serializes inline text, shortcut, text, skill in the exact typing order", () => {
    const { page, references } = mount();
    page.composerLayout.value = "inline";
    references.updateComposerParts(typedDraft());
    // useSend.buildParts uses this serializer for both inbox and message sends.
    expect(composerInputParts(page.composerParts.value, () => [])).toEqual(expected);
  });
  it("restores ordered history as an editable inline draft without moving either card", async () => {
    const { page, insertion } = mount();
    insertion.restoreOrderedDraft(inputPartsBlocks(expected), "inline");
    await nextTick();
    expect(page.composerLayout.value).toBe("inline");
    expect(page.input.value).toBe("文字 A文字 B");
    expect(composerInputParts(page.composerParts.value, () => [])).toEqual(expected);
    expect(page.inlineComposer.value.focus).toHaveBeenCalledOnce();
  });
  it("changes only the presentation, preserving order and the top editor's selection", async () => {
    const { page, references, insertion } = mount();
    references.updateComposerParts(typedDraft());
    insertion.toggleComposerLayout(); await nextTick();
    expect(page.composerLayout.value).toBe("inline");
    expect(page.inlineComposer.value.setTextSelection).toHaveBeenCalledWith(1, 3);
    expect(composerInputParts(page.composerParts.value, () => [])).toEqual(expected);
    insertion.toggleComposerLayout(); await nextTick();
    expect(page.composerLayout.value).toBe("top");
    expect(composerInputParts(page.composerParts.value, () => [])).toEqual(expected);
    expect(page.inputBox.value.focus).toHaveBeenCalledOnce();
  });
  it("does not switch while the input method is composing", () => {
    const { page, insertion } = mount();
    page.composerComposing.value = true;
    insertion.toggleComposerLayout();
    expect(page.composerLayout.value).toBe("top");
  });
  it("puts what a panel has for the person to ask after what is typed, on its own line, once, and sends nothing", () => {
    const hubMaximized = ref(true);
    const { page, insertion } = mount({ peekComposer: () => null, workflowCanvasActive: ref(false), hubMaximized, restoreFloatingConversation: vi.fn(), setWorkflowConversationOpen: vi.fn() });
    insertion.onPanelDraft("把 commons-lang3 改用 3.14.0");
    expect(page.input.value).toBe("把 commons-lang3 改用 3.14.0");
    expect(hubMaximized.value).toBe(false);
    page.input.value = "先看看\n";
    insertion.onPanelDraft("把 commons-lang3 改用 3.14.0");
    insertion.onPanelDraft("把 commons-lang3 改用 3.14.0");
    expect(page.input.value).toBe("先看看\n把 commons-lang3 改用 3.14.0");
    // A command is not something a panel may put there.
    insertion.onPanelDraft("/model other");
    expect(page.input.value).toBe("先看看\n把 commons-lang3 改用 3.14.0");
    expect(page.inputBox.value.focus).toHaveBeenCalled();
  });
});
