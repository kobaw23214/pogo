// The optimistic bubble's upload card, keyed by the message's client id in
// the page's uploadStates record. A message is on the timeline the moment it
// is sent; its files go up behind it, and until they have landed the bubble
// shows them as cards with how far each has got (ui-details 21).
//
// "How far" takes the MAX of bytes and file counts: bytes drive it only when
// the network is the bottleneck — against a local proxy the request body is
// buffered instantly, xhr.upload.onprogress never fires mid-file, and file
// completions are the only measure that always ticks. phase flips to
// "sending" once every file has landed: everything is up but the message POST
// is still out, which is its own (short) wait and says so instead of looking
// stuck at 100%.
export interface UploadCardState {
  /** Sum of every pending file's byte size. */
  total: number;
  /** Bytes acknowledged in flight so far (per-file XHR progress, summed). */
  loaded: number;
  /** Files to upload. */
  count: number;
  /** Files fully uploaded. */
  done: number;
  phase: "uploading" | "sending";
  /** One entry per attachment, in the order they were attached. */
  files?: UploadCardFile[];
}

/** One attachment of a message being sent: a file, or a folder as one card. */
export interface UploadCardFile {
  /** The attachment's key in the composer it came from. */
  key: string;
  name: string;
  /** "image", "folder", or a file kind. */
  kind: string;
  /** Bytes of everything under it. */
  total: number;
  loaded: number;
  /** Files under it — 1, or a folder's members — and how many have landed. */
  count: number;
  done: number;
}

/** How far an upload has got, 0–100: the further of bytes sent and files landed. */
export function uploadPercent(part: Pick<UploadCardFile, "total" | "loaded" | "count" | "done">): number {
  const byBytes = part.total > 0 ? part.loaded / part.total : 1;
  const byFiles = part.count > 0 ? part.done / part.count : 1;
  return Math.max(0, Math.min(100, Math.round(Math.max(byBytes, byFiles) * 100)));
}

/** A card has landed when every file under it has. */
export const uploadLanded = (part: Pick<UploadCardFile, "count" | "done">) => part.done >= part.count;

/** A bubble shows this many cards; past that, the last one says how many more. */
export const UPLOAD_CARDS_SHOWN = 6;

/**
 * The cards a bubble shows while it uploads. A message with many loose files
 * keeps to one row or two: the first few, then a count of the rest.
 */
export function shownUploads(files: readonly UploadCardFile[]): { shown: UploadCardFile[]; more: number } {
  if (files.length <= UPLOAD_CARDS_SHOWN) return { shown: [...files], more: 0 };
  const shown = files.slice(0, UPLOAD_CARDS_SHOWN - 1);
  return { shown, more: files.length - shown.length };
}

/** A folder's count on its card: "2/5" while it goes up, "5" once it has. */
export function uploadCount(part: Pick<UploadCardFile, "kind" | "count" | "done">): string | undefined {
  if (part.kind !== "folder") return undefined;
  return uploadLanded(part) ? String(part.count) : `${part.done}/${part.count}`;
}
