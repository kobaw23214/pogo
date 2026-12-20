import { computed, defineAsyncComponent, onScopeDispose, reactive, ref, watch } from "vue";
import { composerOccurrenceID } from "@/agent/composerParts";
import { attachTree, type AttachFile } from "@/agent/attachTree";
import type { UploadCardState } from "@/agent/uploadCard";
import { attachmentReady, prepareDraftImage } from "@/agent/composerDraftFiles";
import type { Attachment } from "@/agent/page/usePageState";
import { ATTACH_GROUPS, DEFAULT_ATTACH_EXTS, allowedKinds, refusal, type AttachKindGroup } from "@/agent/attachKinds";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";

// Local previews never trigger an upload. A restored chip can instead
// supply the URL of an already uploaded file.
export interface ChipPreviewEntry {
  name: string;
  ext: string;
  video?: Blob | string; // the player manages its own temporary object URL
  url?: string; // image or pdf
  urlOwned?: boolean; // pdf: created for the dialog, revoked on close
  text?: string; // text-ish files
  bytes?: ArrayBuffer; // xlsx, for the spreadsheet component
  unsupported?: boolean;
}

type DraftNeeds = Pick<PageStateApi, "attachments" | "canUse" | "unsupported" | "t" | "showFlash"> &
  Pick<RoomApi, "roomViewer">;
type Needs = DraftNeeds & Pick<PageStateApi, "stream" | "timeline" | "current">;

// Attachments in the composer: picking, pasting and dropping files and folders, upload state,
// and the chip preview.
export function useAttachments(page: Needs) {
  const { stream, timeline } = page;
  // An asynchronous folder walk must never finish in another conversation.
  let generation = 0;
  watch(page.current, () => { generation++; }, { flush: "sync" });
  onScopeDispose(() => { generation++; });
  const draft = useComposerAttachmentDraft(page, () => generation);

  // The spreadsheet viewer for the chip quick-look's xlsx mode: same async
  // chunk FilePreview uses, so a spreadsheet click is the only thing that ever
  // pays for exceljs.
  const VueOfficeExcel = defineAsyncComponent(async () => {
    await import("@vue-office/excel/lib/index.css");
    const mod = await import("@vue-office/excel");
    return mod.default ?? mod;
  });

  // The floating workspace-attachments popover's open state: a row click closes
  // it, because the click's meaning was "open this in the dock", not "keep the
  // list up over the thing it just opened".
  const attachPop = ref(false);
  // Optimistic bubbles' upload waiting states, keyed by the message's client
  // id: while an entry lives, the bubble renders the bytes-weighted upload card
  // (AskUploadCard) instead of attachments that don't have server paths yet.
  // An entry dies with its send — success swaps the real blocks in, failure
  // drops the bubble and hands the draft back to the composer.
  const uploadStates = reactive<Record<string, UploadCardState>>({});

  // The session's workspace attachments, newest last, deduped by path: the
  // floating button above the composer opens onto this list (the Gemini
  // reading — a quiet handle on everything this conversation has accumulated).
  // Two witnesses, unioned: the stream's uploads list (server-attributed, so a
  // file uploaded but never sent still counts) and the timeline's message
  // blocks (which covers sessions written before the ledger existed).
  const sessionAttachments = computed(() => {
    const seen = new Set<string>();
    const out: { path: string; name: string; image: boolean }[] = [];
    const push = (path: string, name: string, image: boolean) => {
      if (seen.has(path)) return;
      seen.add(path);
      out.push({ path, name, image });
    };
    for (const u of stream.uploads.value) push(u.path, u.name, u.kind === "image");
    for (const it of timeline.value) {
      if (it.kind !== "user") continue;
      for (const p of it.images ?? []) push(p, p.split("/").pop() || p, true);
      for (const f of it.files ?? []) push(f.path, f.name, false);
    }
    return out;
  });

  // The popover's shape: the same trie the sent bubbles build from their files[]
  // (agent/attachTree), fed the session's whole attachment list, so a folder
  // upload keeps the folder it was uploaded as. The hasDir rule is the bubble's
  // — a list of loose files has no tree to show and keeps its flat rows.
  const sessionTree = computed(() => attachTree(sessionAttachments.value));

  // The workspace-attachments popover and the bubbles' file cards open their
  // file as a preview tab in the dock's browser area — the way a browser opens a
  // PDF or an image as a tab. The path is timeline-shaped (workspace-relative),
  // so the session's workspace is rejoined the same way workspaceFileUrl does;
  // the id carries the full path, which is what makes a second click focus the
  // tab instead of stacking a duplicate.
  const cancelPendingAnswerFile = { value: () => {} };
  const cancelPendingSentinelNavigation = { value: () => {} };
  const cancelPendingTaskNavigation = { value: () => {} };

  // askTreeHasDir picks the bubble's attachment rendering: the tree only earns
  // its keep when the entries' paths hold a directory (a folder upload); a
  // message of loose files keeps the flat chips. attachTree memoizes on the
  // files[] reference, so asking twice per render (chips guard + tree mount)
  // builds the trie once.
  function askTreeHasDir(files?: AttachFile[]): boolean {
    return files?.length ? attachTree(files).hasDir : false;
  }

  const chipPreview = ref<ChipPreviewEntry | null>(null);
  const chipPreviewOpen = computed({
    get: () => chipPreview.value !== null,
    set: (v) => {
      if (!v) closeChipPreview();
    },
  });
  function closeChipPreview() {
    chipPreview.value = null;
  }
  function releasePreview(entry: ChipPreviewEntry | null) {
    if (entry?.urlOwned && entry.url) URL.revokeObjectURL(entry.url);
  }
  watch(chipPreview, (_, previous) => releasePreview(previous), { flush: "sync" });
  watch(page.current, closeChipPreview);
  onScopeDispose(() => releasePreview(chipPreview.value), true);
  const TEXT_PREVIEW_EXTS = new Set([
    "txt", "md", "json", "xml", "html", "htm", "yaml", "yml", "log", "ini",
    "conf", "py", "go", "js", "ts", "sh", "sql", "csv", "tsv",
  ]);
  // The file preview restores withdrawn attachments as path-only chips.
  const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "webp", "gif", "bmp"]);

  return {
    ...draft, VueOfficeExcel, attachPop, uploadStates, sessionAttachments, sessionTree,
    cancelPendingAnswerFile, cancelPendingSentinelNavigation, cancelPendingTaskNavigation,
    askTreeHasDir, chipPreview, chipPreviewOpen, closeChipPreview, TEXT_PREVIEW_EXTS, IMAGE_EXTS,
  };
}

/** The shared attachment doors and local chips. The optional generation fences
 * folder walks when an editor can switch to another session while mounted. */
export function useComposerAttachmentDraft(page: DraftNeeds, generation: () => number = () => 0) {
  const { attachments, canUse, unsupported, t, showFlash, roomViewer } = page;
  const attachInput = ref<HTMLInputElement | null>(null);
  const folderInput = ref<HTMLInputElement | null>(null);
  // Local bytes, or paths from a previous upload or a withdrawn message.
  const sendableAttachments = computed(() => attachments.value.filter(attachmentReady));

  // --- attachments -------------------------------------------------------------

  // pickAttach answers the attach menu's question and trips the matching door.
  // The menu (ComposerAttachMenu) has closed by the time its choice arrives,
  // so the OS dialog takes the stage alone.
  function pickAttach(door: "files" | "folder") {
    if (!canUse("attachments")) return unsupported();
    (door === "files" ? attachInput : folderInput).value?.click();
  }

  // attachFiles takes files from any of the three doors (button, paste, drop)
  // and makes each a LOCAL chip: validated at the door, prepared (images
  // downscaled, exotic image types re-encoded to jpeg) — and nothing more. A
  // file in the composer is a draft, not an upload; the workspace's uploads/
  // gains bytes only when a message is actually sent (see send()).
  function attachFiles(files: File[] | FileList) {
    if (!canUse("attachments")) return unsupported();
    if (roomViewer.value) return;
    for (const f of Array.from(files)) {
      const isImage = f.type.startsWith("image/");
      const key = composerOccurrenceID();
      const preview = isImage ? URL.createObjectURL(f) : undefined;
      const chip: Attachment = reactive({
        key,
        name: f.name || "attachment",
        kind: isImage ? "image" : kindOfName(f.name),
        status: "ready",
        preview,
      });
      attachments.value.push(chip);
      // The door check runs at attach so a mis-aimed drag fails now, not at
      // send time; the server stays the backstop for everything it checks.
      const bad = attachmentDoorError(f);
      if (bad) {
        chip.status = "error";
        chip.error = bad;
        chip.note = attachmentDoorNote(f);
        continue;
      }
      if (isImage) void prepareDraftImage(chip, f);
      else chip.file = f;
    }
  }

  // attachAllowed is the effective allowlist from /api/attachments/policy —
  // the same list saveAttachment enforces. Seeded with the server default
  // (every group but the binaries, agent/attachKinds.ts) so the door works
  // before the fetch lands or when it cannot; the server re-reads prefs per
  // upload and stays the backstop.
  const attachAllowed = ref(new Set<string>(DEFAULT_ATTACH_EXTS));
  // The groups that list is made of, from the same policy.
  const attachGroups = ref<readonly AttachKindGroup[]>(ATTACH_GROUPS);

  // What the box takes, in the reader's words (walkthrough 9): the + menu and
  // the sentence a refused file gets say what the list says, not a list of
  // their own.
  const attachKindsText = computed(() =>
    allowedKinds(attachAllowed.value, attachGroups.value)
      .map((kind) => (kind.exts ? kind.exts.join(" ") : t(`attach.kind.${kind.group}`)))
      .join(t("attach.kindSeparator")),
  );
  const attachFilesDescription = computed(() => {
    const kinds = attachKindsText.value;
    return t("attach.filesDesc", { kinds: kinds.charAt(0).toLocaleUpperCase() + kinds.slice(1) });
  });

  // The per-file cap, from the same policy as the list above. Seeded with the
  // built-in default so the door works before the fetch lands.
  const attachMaxMB = ref(25);

  // The file picker's accept attribute, derived from the same list: what the
  // dialog offers is what the door admits is what the server keeps.
  const attachAccept = computed(() => [...attachAllowed.value].sort().join(","));

  // attachmentDoorError mirrors the server's allowlist and size cap
  // (web/attachments.go saveAttachment) so the chip can refuse instantly; the
  // list itself is fetched (attachAllowed), never duplicated here.
  function attachmentDoorError(f: File): string {
    if (f.size > attachMaxMB.value << 20) return t("agentView.attach.tooLarge", { mb: attachMaxMB.value });
    const dot = f.name.lastIndexOf(".");
    const ext = dot < 0 ? "" : f.name.slice(dot).toLowerCase();
    if (attachAllowed.value.has(ext)) return "";
    // A whole group turned off is the administrator's to turn on, and says so.
    const why = refusal(ext, attachAllowed.value, attachGroups.value);
    if ("groupOff" in why) return t("attach.groupOff", { ext: ext.slice(1) || f.name, kind: t(`attach.kind.${why.groupOff}`) });
    return t("attach.unsupportedLong", { ext: ext.slice(1) || f.name, kinds: attachKindsText.value });
  }

  // The same refusal in a few words, for the face of the card (ui-details 21);
  // the sentence above is its tip.
  function attachmentDoorNote(f: File): string {
    if (f.size > attachMaxMB.value << 20) return t("attach.tooLarge", { mb: attachMaxMB.value });
    const dot = f.name.lastIndexOf(".");
    return t("attach.unsupported", { ext: dot < 0 ? f.name : f.name.slice(dot + 1).toLowerCase() });
  }

  // kindOfName mirrors the server's extension classes for the chip's icon while
  // the upload is still in flight; the server's answer is authoritative after.
  function kindOfName(name: string): string {
    const ext = name.slice(name.lastIndexOf(".") + 1).toLowerCase();
    switch (ext) {
      case "mp4":
      case "webm":
      case "mov":
        return "video";
      case "pdf":
        return "pdf";
      case "doc":
      case "docx":
        return "word";
      case "xlsx":
        return "excel";
      case "csv":
      case "tsv":
        return "csv";
    }
    return "text";
  }

  // onPaste keeps text pastes text: only clipboard items that are files are
  // intercepted. A pasted FOLDER joins here too — Chromium exposes it both as
  // a zero-byte pseudo-file in .files (what the door used to refuse as
  // "unsupported type") and as a real directory entry on items: measured on
  // the real thing, webkitGetAsEntry() works on paste in Chromium even though
  // the specs only promise it for drops. So the entries are captured
  // synchronously (they die at the first await) and the folder walks the same
  // walkEntry the drop channel uses. With a folder aboard, .files is ignored
  // wholesale — its folder entry is the bogus pseudo-file, not data.
  function onPaste(e: ClipboardEvent) {
    if (!canUse("attachments")) {
      if (e.clipboardData?.files.length) { e.preventDefault(); unsupported(); }
      return;
    }
    const dt = e.clipboardData;
    if (!dt) return;
    // Synchronous capture, before any await: the entries handed out here stay
    // usable, the DataTransfer itself does not.
    const entries = dt.items
      ? Array.from(dt.items)
          .filter((it) => it.kind === "file")
          .map((it) => it.webkitGetAsEntry?.() ?? null)
          .filter((en): en is FileSystemEntry => !!en)
      : [];
    const hasDir = entries.some((en) => en.isDirectory);
    if (!hasDir) {
      // Plain files: .files on Chromium; the items walk is the fallback for
      // browsers that only populate it. No type filter here: the door
      // (attachAllowed, the server's own list) decides, and a file it refuses
      // shows as an error chip saying why — silently swallowing a paste reads
      // as "paste does not work".
      const files: File[] = Array.from(dt.files ?? []);
      if (!files.length) {
        for (const it of dt.items ?? []) {
          if (it.kind === "file") {
            const f = it.getAsFile();
            if (f) files.push(f);
          }
        }
      }
      if (files.length) {
        e.preventDefault();
        attachFiles(files);
      }
      return;
    }
    e.preventDefault();
    const origin = generation();
    void (async () => {
      const limit = { count: 0, truncated: false };
      for (const en of entries) {
        if (en.isDirectory) {
          const members: { file: File; name: string; dir: string }[] = [];
          let skipped = 0;
          await walkEntry(en as FileSystemDirectoryEntry, en.name, members, () => skipped++, limit);
          if (origin !== generation()) return;
          attachFolderChip(en.name, members, skipped);
        } else if (en.isFile) {
          const f = await entryFile(en as FileSystemFileEntry);
          if (origin !== generation()) return;
          if (f) attachFiles([f]);
        }
      }
      if (limit.truncated) showFlash(t("agentView.attach.tooMany", { max: FOLDER_MAX_FILES }), "error");
    })();
  }

  // --- folder uploads ------------------------------------------------------------
  //
  // Two doors bring a tree in, both standard-but-prefixed platform APIs (this
  // is the same pair Cloudflare Pages' drag-deploy and every folder-uploading
  // product uses; the newer showDirectoryPicker() is Chromium-only and so not
  // a door at all):
  //   * drop: DataTransferItem.webkitGetAsEntry() + recursive readEntries()
  //   * picker: a second hidden input with the webkitdirectory attribute,
  //     whose Files carry webkitRelativePath
  // Paste can never join them: the OS clipboard carries files, not folders.
  //
  // The walk is bounded (count and depth), dot-dirs and dependency dirs are
  // pruned whole (the Netlify rule — nobody means .git or node_modules by
  // "upload this folder"), and the tree becomes ONE chip whose members upload
  // under their subdir, preserving structure server-side.

  const FOLDER_MAX_FILES = 500;
  const FOLDER_MAX_DEPTH = 12;
  const FOLDER_SKIP_DIRS = new Set(["node_modules", "__pycache__", "venv", ".venv"]);

  // readAllEntries drains a directory reader. readEntries hands out at most
  // ~100 entries per call and tells nobody there are more — stopping at the
  // first batch is the classic way to lose nine tenths of a folder.
  function readAllEntries(dir: FileSystemDirectoryEntry): Promise<FileSystemEntry[]> {
    const reader = dir.createReader();
    const out: FileSystemEntry[] = [];
    return new Promise((resolve, reject) => {
      const readBatch = () =>
        reader.readEntries(
          (batch) => {
            if (!batch.length) resolve(out);
            else {
              out.push(...batch);
              readBatch();
            }
          },
          (err) => reject(err),
        );
      readBatch();
    });
  }

  // entryFile wraps the callback-only entry.file() in a promise; a file the
  // browser cannot hand over (locked, vanished) is null, not a rejection —
  // the walk counts it as skipped and moves on.
  function entryFile(en: FileSystemFileEntry): Promise<File | null> {
    return new Promise((res) => en.file((f) => res(f), () => res(null)));
  }

  // walkEntry collects one dropped tree into members. relPath is the path from
  // the drop root down to (not including) the file — the subdir the upload
  // lands under. Dot-named and skipped directories are pruned without counting
  // (a node_modules is not a skipped file, it is a non-event); unreadable
  // files count as skipped so the chip can say so.
  async function walkEntry(
    dir: FileSystemDirectoryEntry,
    relPath: string,
    members: { file: File; name: string; dir: string }[],
    onSkip: () => void,
    limit: { count: number; truncated: boolean },
    depth = 0,
  ): Promise<void> {
    if (depth > FOLDER_MAX_DEPTH) {
      onSkip();
      return;
    }
    let entries: FileSystemEntry[];
    try {
      entries = await readAllEntries(dir);
    } catch {
      onSkip();
      return;
    }
    for (const en of entries) {
      if (en.isDirectory) {
        if (FOLDER_SKIP_DIRS.has(en.name) || en.name.startsWith(".")) continue;
        await walkEntry(
          en as FileSystemDirectoryEntry,
          relPath ? `${relPath}/${en.name}` : en.name,
          members,
          onSkip,
          limit,
          depth + 1,
        );
      } else if (en.isFile) {
        if (limit.count >= FOLDER_MAX_FILES) {
          limit.truncated = true;
          continue;
        }
        const f = await entryFile(en as FileSystemFileEntry);
        if (!f) {
          onSkip();
          continue;
        }
        limit.count++;
        members.push({ file: f, name: f.name, dir: relPath });
      }
    }
  }

  // attachFolderChip runs the door check over a walked tree and makes the
  // folder ONE chip. Members that fail it (type outside the server allowlist,
  // over the per-file cap) are counted as skipped, not silently dropped — a
  // drag of a 600-file mixed tree should say what it did, not half-happen.
  function attachFolderChip(
    root: string,
    collected: { file: File; name: string; dir: string }[],
    unreadable: number,
  ) {
    const members: { file: File; name: string; dir: string }[] = [];
    let skipped = unreadable;
    for (const m of collected) {
      if (attachmentDoorError(m.file)) skipped++;
      else members.push(m);
    }
    if (!members.length && !skipped) return;
    attachments.value.push({
      key: composerOccurrenceID(),
      name: root ? `${root}/` : "files/",
      kind: "folder",
      status: members.length ? "ready" : "error",
      error: members.length ? undefined : t("agentView.attach.noneAccepted"),
      members,
      folder: { total: members.length, done: 0, failed: 0, skipped },
    });
    if (skipped) showFlash(t("agentView.attach.folderSkipped", { n: skipped }), "error");
  }

  // onDrop: entries must be grabbed synchronously — the DataTransfer dies when
  // the handler returns, the entries it handed out do not, so the async walk
  // runs on those. Files at the top level of the drop ride as plain chips;
  // folders become one chip each. Chromium sometimes mirrors a dropped folder
  // into .files as a bogus zero-byte File; deriving everything from entries
  // when any exist sidesteps that without special cases.
  async function onDrop(e: DragEvent) {
    if (!canUse("attachments")) { e.preventDefault(); return unsupported(); }
    if (roomViewer.value) return;
    const dt = e.dataTransfer;
    if (!dt) return;
    const plain = Array.from(dt.files ?? []);
    const entries = dt.items
      ? Array.from(dt.items)
          .filter((it) => it.kind === "file")
          .map((it) => it.webkitGetAsEntry?.() ?? null)
          .filter((en): en is FileSystemEntry => !!en)
      : [];
    if (!entries.length) {
      if (plain.length) attachFiles(plain);
      return;
    }
    const origin = generation();
    const limit = { count: 0, truncated: false };
    for (const en of entries) {
      if (en.isFile) {
        const f = await entryFile(en as FileSystemFileEntry);
        if (origin !== generation()) return;
        if (f) attachFiles([f]);
      } else if (en.isDirectory) {
        const members: { file: File; name: string; dir: string }[] = [];
        let skipped = 0;
        // relPath starts at the root's own name so the tree lands whole:
        // uploads/<root>/<sub>/file, and two folders that both contain a
        // src/ never fold into one.
        await walkEntry(en as FileSystemDirectoryEntry, en.name, members, () => skipped++, limit);
        if (origin !== generation()) return;
        attachFolderChip(en.name, members, skipped);
      }
    }
    if (limit.truncated) showFlash(t("agentView.attach.tooMany", { max: FOLDER_MAX_FILES }), "error");
  }

  // onFolderPicked handles the webkitdirectory input. Its Files carry
  // webkitRelativePath ("<root>/sub/file") — the root segment included, which
  // is what keeps two same-named folders from two picks apart on disk.
  function onFolderPicked(e: Event) {
    if (!canUse("attachments")) return unsupported();
    const input = e.target as HTMLInputElement;
    const files = Array.from(input.files ?? []);
    input.value = "";
    if (!files.length) return;
    const groups = new Map<string, { members: { file: File; name: string; dir: string }[]; skipped: number }>();
    let count = 0;
    let truncated = false;
    for (const f of files) {
      const rel = f.webkitRelativePath || f.name;
      const segs = rel.split("/");
      // The whole path below the root is pruned by the same rule the drop
      // walk applies: dot-dirs and dependency dirs are non-events.
      if (segs.length > 1 && segs.slice(0, -1).some((s) => FOLDER_SKIP_DIRS.has(s) || s.startsWith("."))) {
        continue;
      }
      if (count >= FOLDER_MAX_FILES) {
        truncated = true;
        continue;
      }
      count++;
      const root = segs.length > 1 ? segs[0] : "";
      // dir includes the root, matching the drop channel's tree.
      const dir = segs.length > 1 ? segs.slice(0, -1).join("/") : "";
      let g = groups.get(root);
      if (!g) groups.set(root, (g = { members: [], skipped: 0 }));
      if (attachmentDoorError(f)) g.skipped++;
      else g.members.push({ file: f, name: f.name, dir });
    }
    for (const [root, g] of groups) attachFolderChip(root, g.members, g.skipped);
    if (truncated) showFlash(t("agentView.attach.tooMany", { max: FOLDER_MAX_FILES }), "error");
  }

  // folderChipTitle is the folder chip's hover text: the tree's shape at a
  // glance, plus everything that did not ride along.
  function folderChipTitle(a: Attachment): string {
    const f = a.folder!;
    const bits = [t("agentView.attach.folderCount", { n: f.total })];
    if (f.skipped) bits.push(t("agentView.attach.folderSkipped", { n: f.skipped }));
    if (a.error) bits.push(a.error);
    return `${a.name} · ${bits.join(" · ")}`;
  }

  function removeAttachment(key: string) {
    const i = attachments.value.findIndex((a) => a.key === key);
    if (i >= 0) {
      const a = attachments.value[i];
      if (a.status === "uploading" && a.preview) URL.revokeObjectURL(a.preview);
      attachments.value.splice(i, 1);
    }
  }

  return {
    attachInput, folderInput, sendableAttachments, pickAttach, attachFiles, attachAllowed,
    attachGroups, attachFilesDescription, attachMaxMB, attachAccept, kindOfName, onPaste,
    onDrop, onFolderPicked, folderChipTitle, removeAttachment,
  };
}

export type AttachmentsApi = ReturnType<typeof useAttachments>;
