import { attachmentWorkspacePath, isEditableOfficeFile, sameWorkspaceFile, workspaceFilePath } from "@/agent/officeFiles";
import { revealTreeFolder } from "@/components/fileTreeStore";
import { composerOccurrenceID } from "@/agent/composerParts";
import { openTab, PREVIEW_PREFIX, SKILL_PREFIX, type OpenFileTarget } from "@/components/dockSheets";
import { computed } from "vue";
import { api } from "@/api/client";
import { relativeAttachmentName } from "@/agent/attachTree";
import { workspaceFromRoot, workspaceRelativePath } from "@/agent/workspaceReference";
import type { Attachment } from "@/agent/page/usePageState";
import type { ChipPreviewEntry } from "@/agent/page/useAttachments";
import type { PageStateApi } from "./usePageState";
import type { AttachmentsApi } from "./useAttachments";
import type { DockApi } from "./useDock";
import type { SessionListApi } from "./useSessionList";
import type { RoomApi } from "./useRoom";
import type { ComposerReferencesApi } from "./useComposerReferences";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "canUse" | "unsupported" | "current" | "attachments" | "t" | "showFlash" | "cwd"> &
  Pick<RoomApi,
    "roomViewer"> &
  Pick<AttachmentsApi,
    "cancelPendingAnswerFile" | "attachPop" | "TEXT_PREVIEW_EXTS" | "chipPreview" | "IMAGE_EXTS" |
    "kindOfName"> &
  Pick<DockApi,
    "browserFocusPolicy" | "hubTabs" | "hubActiveTab" | "hubAt" | "activeSheet"> &
  Pick<SessionListApi,
    "currentWorkspace" | "workspacePath"> &
  Pick<ComposerReferencesApi,
    "focusComposer">;

// Opening an attachment or a workspace file in the preview.
export function useFilePreview(page: Needs) {
  const {
    canUse, unsupported, current, attachments, cancelPendingAnswerFile, attachPop, TEXT_PREVIEW_EXTS,
    chipPreview, IMAGE_EXTS, kindOfName, browserFocusPolicy, hubTabs, hubActiveTab, hubAt, activeSheet,
    currentWorkspace, t, showFlash, cwd, roomViewer, workspacePath, focusComposer
  } = page;

  // workspaceFileUrl builds the raw-bytes URL for a workspace-relative path
  // (attachment images in bubbles and the floating panel's thumbnails).
  function workspaceFileUrl(path: string): string {
    const ws = currentWorkspace.value;
    return api.attachmentUrl(ws ? `${ws}/${path}` : path);
  }

  function openAttachmentPreview(a: OpenFileTarget & { lineStart?: number; lineEnd?: number; citation?: boolean }) {
    cancelPendingAnswerFile.value();
    if (!canUse("attachments")) return unsupported();
    browserFocusPolicy.manual();
    if (a.skill) {
      const sessionId = current.value;
      if (!sessionId) return;
      const path = a.skillPath || "SKILL.md";
      const id = `${SKILL_PREFIX}${sessionId}:${a.skill}:${path}`;
      hubTabs.value = openTab(hubTabs.value, {
        id,
        label: a.name,
        kind: "skill",
        skill: a.skill,
        path,
        parentSession: sessionId,
        closable: true,
      });
      hubActiveTab.value = id;
      hubAt.value = null;
      activeSheet.value = "hub";
      attachPop.value = false;
      return;
    }
    const ws = currentWorkspace.value;
    const full = attachmentWorkspacePath(ws, a.path);
    // A folder (a read that named a directory) opens in the files tree. One the
    // tree cannot show falls through to a preview tab, which says it is a folder.
    if (a.folder && openFolderInTree(full)) return;
    const existing = hubTabs.value.find(tab => tab.kind === "preview" && sameWorkspaceFile(tab.path, full));
    const id = existing?.id || `${PREVIEW_PREFIX}${full}`;
    hubTabs.value = openTab(hubTabs.value, {
      id,
      label: a.name,
      kind: "preview",
      path: full,
      citation: a.citation,
      lineStart: a.lineStart,
      lineEnd: a.lineEnd,
      ...(a.round ? { round: a.round } : {}),
      closable: true,
    });
    hubActiveTab.value = id;
    hubAt.value = null;
    activeSheet.value = "hub";
    attachPop.value = false;
  }

  let previewSequence = 0;
  async function previewAttachment(a: Attachment) {
    if (!canUse("attachments")) return unsupported();
    const sequence = ++previewSequence;
    const session = current.value;
    const ext = a.name.slice(a.name.lastIndexOf(".") + 1).toLowerCase();
    // Rewinds and workspace references may have only a path. Resolve that
    // path in the current workspace just as the full dock preview does.
    if (a.kind === "video" || kindOfName(a.name) === "video" || (a.path && kindOfName(a.path) === "video")) {
      if (a.status !== "ready" || (!a.file && !a.path)) return;
      const video = a.file ?? api.attachmentUrl(attachmentWorkspacePath(dockWorkspace.value, a.path!));
      chipPreview.value = { name: a.name, ext, video };
      return;
    }
    // A staged chip may retain local bytes after uploading. Its persisted Office
    // file is still the one editable document, never another local grid copy.
    if (a.path && isEditableOfficeFile(a.path)) { openAttachmentPreview({ path: a.path, name: a.name }); return; }
    // A rewind-restored chip has a path but no local bytes: its preview is the
    // dock's preview tab, the same door the bubble's file cards use.
    if (!a.file) {
      if (a.path) openAttachmentPreview({ path: a.path, name: a.name });
      return;
    }
    if (a.status !== "ready") return;
    const entry: ChipPreviewEntry = { name: a.name, ext };
    if (a.kind === "image") entry.url = a.preview ?? URL.createObjectURL(a.file);
    else if (ext === "pdf") {
      entry.url = URL.createObjectURL(a.file);
      entry.urlOwned = true;
    } else if (ext === "xlsx" || ext === "xlsm") entry.bytes = await a.file.arrayBuffer();
    else if (TEXT_PREVIEW_EXTS.has(ext)) entry.text = await a.file.text();
    else entry.unsupported = true;
    // A slow text/spreadsheet read must not replace a newer video preview.
    if (sequence === previewSequence && session === current.value) chipPreview.value = entry;
  }

  function attachRewindDrafts(items: { path: string; name: string }[]) {
    const byRoot = new Map<string, { path: string; name: string; dir: string }[]>();
    const loose: { path: string; name: string }[] = [];
    for (const it of items) {
      // The dir the upload recorded — uploads/ off, basename off — regroups a
      // folder's members instead of raining them back as loose files.
      const rel = relativeAttachmentName(it.path);
      const slash = rel.lastIndexOf("/");
      const dir = slash < 0 ? "" : rel.slice(0, slash);
      if (!dir) {
        loose.push(it);
        continue;
      }
      const root = dir.split("/")[0];
      const list = byRoot.get(root) ?? [];
      if (!list.length) byRoot.set(root, list);
      list.push({ ...it, dir });
    }
    for (const l of loose) {
      const ext = l.name.slice(l.name.lastIndexOf(".") + 1).toLowerCase();
      const kind = IMAGE_EXTS.has(ext) ? "image" : kindOfName(l.name);
      attachments.value.push({
        key: composerOccurrenceID(),
        name: l.name,
        kind,
        status: "ready",
        path: l.path,
        // Image chips thumbnail by URL; blob: previews are the local-file path.
        preview: kind === "image" ? workspaceFileUrl(l.path) : undefined,
      });
    }
    for (const [root, members] of byRoot) {
      attachments.value.push({
        key: composerOccurrenceID(),
        name: root ? `${root}/` : "files/",
        kind: "folder",
        status: "ready",
        members,
        // done starts full: nothing will upload — a re-send reuses the paths.
        folder: { total: members.length, done: members.length, failed: 0, skipped: 0 },
      });
    }
  }

  // The workspace the dock's files panel shows, from the server's root: the
  // conversation's, and before the first message the one the conversation will
  // be created in (the folder the top bar's chip names) — the panel used to
  // show the server's root for a draft, files the draft could not reference.
  const dockWorkspace = computed(() => current.value ? currentWorkspace.value : workspaceFromRoot(workspacePath.value, cwd.value || ""));

  // A folder, named as the preview tabs name paths (attachmentWorkspacePath):
  // from the server's root, or absolute. The files sheet opens on its tree, down
  // to the folder. False, with nothing changed, when the tree the dock shows
  // cannot reach it, for the caller to fall back on.
  function openFolderInTree(path: string): boolean {
    const normalized = workspaceFilePath(path);
    const folder = normalized.startsWith("/") ? workspaceFromRoot(normalized, cwd.value || "") : normalized;
    if (!folder || !revealTreeFolder(dockWorkspace.value || "", folder)) return false;
    activeSheet.value = "files";
    attachPop.value = false;
    return true;
  }

  // "引用到输入框" in the files panel (board 41): a file already in the
  // workspace joins the message as a ready chip. Nothing uploads — the server
  // reads it where it is. The panel names the file from the server's root; a
  // message names its files from the conversation's workspace, and a draft's
  // workspace is the one it will be created in.
  function referenceWorkspaceFile(path: string) {
    if (!canUse("attachments")) return unsupported();
    if (roomViewer.value) return;
    const workspace = dockWorkspace.value;
    const rel = workspaceRelativePath(path, workspace);
    if (rel === null) {
      showFlash(t("agentView.flash.referenceOutside"), "error");
      return;
    }
    // Referencing the same file twice is one chip, not two.
    if (!attachments.value.some((a) => !a.members && a.path === rel)) {
      const name = rel.slice(rel.lastIndexOf("/") + 1);
      const ext = name.slice(name.lastIndexOf(".") + 1).toLowerCase();
      const kind = IMAGE_EXTS.has(ext) ? "image" : kindOfName(name);
      attachments.value.push({
        key: composerOccurrenceID(),
        name,
        kind,
        status: "ready",
        path: rel,
        preview: kind === "image" ? api.attachmentUrl(workspace ? `${workspace}/${rel}` : rel) : undefined,
      });
    }
    focusComposer();
  }

  return {
    workspaceFileUrl, openAttachmentPreview, previewAttachment, attachRewindDrafts, dockWorkspace,
    referenceWorkspaceFile, openFolderInTree,
  };
}

export type FilePreviewApi = ReturnType<typeof useFilePreview>;
