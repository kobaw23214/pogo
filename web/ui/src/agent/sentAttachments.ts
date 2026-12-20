// A sent message's attachments, above its words (ui-details 21): pictures as
// thumbnails, files as small cards. A message carries its attachments as
// blocks among its text; written in the ordinary input they were a row of
// cards over the text, and that is where the bubble shows them. A message
// written with references inside its text (the inline input) keeps each
// where it was put, so nothing here applies to it.
import type { Block } from "@/api/types";
import type { AttachFile } from "./attachTree";

/** Whether a message's attachments are shown over its words rather than among them. */
export function attachmentsOnTop(message: { orderedContent?: readonly Block[]; inputLayout?: string }): boolean {
  return !message.orderedContent || message.inputLayout !== "inline";
}

/** The blocks that are the message's words: what is left once its attachments are shown above. */
export function wordBlocks(blocks: readonly Block[]): Block[] {
  return blocks.filter((block) => block.type !== "file" && block.type !== "image");
}

/**
 * The files to show as cards. A message still uploading names its files
 * before they have a path; those are drawn by its upload cards, not here.
 * The list itself is handed back when nothing is left out, so what is
 * remembered per list (the folder tree) stays remembered.
 */
export function sentFiles(files: AttachFile[] | undefined): AttachFile[] {
  if (!files?.length) return [];
  return files.every((file) => file.path) ? files : files.filter((file) => file.path);
}
