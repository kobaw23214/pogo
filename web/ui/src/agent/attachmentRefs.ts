import type { Block, MessageInputPart } from "@/api/types";
import type { Attachment } from "./page/usePageState";

/** A receipt belongs to the session that uploaded the bytes. Keep it on the
 *  chip, outside the editor's portable references and clipboard. */
export interface AttachmentBinding {
  attachmentId?: string;
  attachmentSession?: string;
}
export function attachmentBinding(session: string, id?: string): AttachmentBinding {
  return session && id ? { attachmentId: id, attachmentSession: session } : {};
}

export type UploadedFile = Omit<Extract<MessageInputPart, { type: "file" }>, "type">;
export function uploadedFiles(chip: Attachment | undefined, session: string): UploadedFile[] {
  if (!chip) return [];
  return (chip.members ?? [chip]).flatMap(file => file.path ? [{
    path: file.path,
    ...(chip.members ? { as_file: true } : {}),
    ...(session && file.attachmentSession === session && file.attachmentId ? { attachment_id: file.attachmentId } : {}),
  }] : []);
}

/** Only direct files of this message can be restored. Files inside a reusable
 *  shortcut keep their own asset resolution and never adopt an upload ID. */
export function messageAttachmentIds(blocks: readonly Block[]): Map<string, string> {
  const ids = new Map<string, string>();
  for (let i = 0; i < blocks.length; i++) {
    const block = blocks[i];
    if (block.type === "text" && block.input_shortcut?.block_count) {
      i += Math.max(0, block.input_shortcut.block_count);
    } else if (block.type === "file" && block.attachment_id) ids.set(block.file_path, block.attachment_id);
    else if (block.type === "image" && block.attachment_id) ids.set(block.image_ref, block.attachment_id);
  }
  return ids;
}
