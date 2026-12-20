import { prepareImage } from "./attachImage";
import type { Attachment } from "./page/usePageState";

// Keep the actual files in browser storage. JSON only carries the ordered
// document and chip metadata. The workspace is untouched until Send.
interface Bytes { file?: Blob; members?: (File | undefined)[] }
interface FileStore {
  read(key: string): Promise<Bytes | undefined>;
  write(key: string, value?: Bytes): Promise<void>;
}

let database: Promise<IDBDatabase> | undefined;
function openDatabase() {
  if (!database) {
    database = new Promise<IDBDatabase>((resolve, reject) => {
      const request = indexedDB.open("pogo-composer", 1);
      request.onupgradeneeded = () => request.result.createObjectStore("files");
      request.onerror = request.onblocked = () => reject(new Error("Draft storage unavailable"));
      request.onsuccess = () => {
        const db = request.result;
        db.onversionchange = () => { db.close(); database = undefined; };
        resolve(db);
      };
    });
  }
  return database;
}

const files: FileStore = {
  async read(key) {
    const db = await openDatabase();
    return new Promise((resolve, reject) => {
      const request = db.transaction("files").objectStore("files").get(key);
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => reject(request.error);
    });
  },
  async write(key, value) {
    const db = await openDatabase();
    return new Promise((resolve, reject) => {
      const tx = db.transaction("files", "readwrite");
      tx.oncomplete = () => resolve();
      tx.onabort = () => reject(tx.error);
      if (value) tx.objectStore("files").put(value, key);
      else tx.objectStore("files").delete(key);
    });
  },
};

// Covers immediate SPA re-entry before a transaction commits, and keeps
// unsent files usable on this page if the browser disallows IndexedDB.
const pending = new Map<string, Bytes>();

export async function prepareDraftImage(chip: Attachment, file: Blob) {
  chip.status = "uploading";
  chip.file = file; // navigation can interrupt downscaling
  const force = !["image/png", "image/jpeg", "image/webp"].includes(file.type);
  const prepared = await prepareImage(file, chip.name, force).catch(() => ({ blob: file, name: chip.name }));
  chip.file = prepared.blob;
  chip.name = prepared.name;
  chip.status = "ready";
}

function needsBytes(chip: Attachment) {
  return chip.members ? chip.members.some(member => !member.path) : !chip.path;
}

export function attachmentReady(chip: Attachment) {
  return chip.status === "ready" && (chip.members
    ? chip.members.length > 0 && chip.members.every(member => member.path || member.file instanceof Blob)
    : !!chip.path || chip.file instanceof Blob);
}

type Drafts = Map<string, { attachments: Attachment[] }>;

export function createDraftFiles(scope: string, unavailable: () => string, warn: () => void, storage = files) {
  const id = (sid: string, chip: Attachment) => JSON.stringify([scope, sid, chip.key]);
  // Stable Blob / member-array identities avoid rewriting large files on
  // every keystroke. Undefined denotes an existing record still on disk.
  const saved = new Map<string, Blob | Attachment["members"]>();
  const restoring = new WeakSet<Attachment>();
  let disposed = false;

  function track(sid: string, chip: Attachment) {
    if (needsBytes(chip)) saved.set(id(sid, chip), undefined);
    else if (chip.status === "uploading") chip.status = "ready";
  }

  async function restore(sid: string, chip: Attachment) {
    const key = id(sid, chip);
    if (!saved.has(key) || restoring.has(chip) || attachmentReady(chip) || chip.status === "error") return;
    restoring.add(chip);
    const preparing = chip.status === "uploading" && chip.kind === "image";
    chip.status = "uploading";
    try {
      const data = pending.get(key) ?? await storage.read(key);
      if (disposed) return;
      if (chip.members) {
        const members = chip.members.map((member, index) => member.path ? member : { ...member, file: data?.members?.[index] });
        if (members.some(member => !member.path && !(member.file instanceof Blob))) throw new Error();
        chip.members = members;
      } else {
        if (!(data?.file instanceof Blob)) throw new Error();
        chip.file = data.file;
        if (chip.kind === "image") chip.preview = URL.createObjectURL(data.file);
      }
      saved.set(key, chip.members ?? chip.file);
      if (preparing && chip.file) await prepareDraftImage(chip, chip.file);
      else chip.status = "ready";
    } catch {
      chip.error = chip.note = unavailable();
      chip.status = "error";
    } finally {
      restoring.delete(chip);
    }
  }

  function sync(drafts: Drafts) {
    const keep = new Set<string>();
    for (const [sid, draft] of drafts) {
      for (const chip of draft.attachments) {
        if (!needsBytes(chip)) continue;
        const key = id(sid, chip);
        keep.add(key);
        const source = chip.members ?? chip.file;
        if (!source || restoring.has(chip) || saved.get(key) === source) continue;
        if (chip.members?.some(member => !member.path && !member.file)) continue;
        const data = { file: chip.file, members: chip.members?.map(member => member.path ? undefined : member.file) };
        saved.set(key, source);
        pending.set(key, data);
        void storage.write(key, data).then(() => {
          if (pending.get(key) === data) pending.delete(key);
        }, warn);
      }
    }
    for (const key of saved.keys()) {
      if (keep.has(key)) continue;
      saved.delete(key);
      pending.delete(key);
      void storage.write(key).catch(warn);
    }
  }

  return { track, restore, sync, dispose() { disposed = true; } };
}
