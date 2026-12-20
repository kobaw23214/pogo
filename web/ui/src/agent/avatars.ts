import { reactive } from "vue";
import { api, avatarURL } from "@/api/client";

// Which accounts have an avatar (name → version), loaded once per page and
// updated when this account changes its own. A name without one is drawn as
// its first character (roomInitial) wherever a face is shown.
const versions = reactive(new Map<string, number>());
let loading: Promise<void> | null = null;

export function loadAvatars(force = false): Promise<void> {
  if (loading && !force) return loading;
  loading = api.avatars().then(
    (out) => {
      versions.clear();
      for (const [name, version] of Object.entries(out.avatars ?? {})) versions.set(name, version);
    },
    () => { /* the faces fall back to initials */ },
  );
  return loading;
}

/** The image URL for an account's avatar, or null when it has none. */
export function avatarSrc(name: string): string | null {
  const version = versions.get(name);
  return version ? avatarURL(name, version) : null;
}

/** After this account uploads or removes its avatar. */
export function noteAvatar(name: string, version: number | null) {
  if (version) versions.set(name, version);
  else versions.delete(name);
}

/** The square to cut from a w×h picture: its centre, as large as fits. */
export function centreSquare(width: number, height: number): { x: number; y: number; size: number } {
  const size = Math.max(0, Math.min(width, height));
  return { x: Math.floor((width - size) / 2), y: Math.floor((height - size) / 2), size };
}

/** A picked picture as the avatar to upload: its centre square, scaled to
 *  side×side, as PNG — small enough to send, square for the round face. */
export async function avatarImage(file: Blob, side = 256): Promise<Blob> {
  const url = URL.createObjectURL(file);
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const image = new Image();
      image.onload = () => resolve(image);
      image.onerror = () => reject(new Error("not an image"));
      image.src = url;
    });
    const { x, y, size } = centreSquare(img.naturalWidth, img.naturalHeight);
    if (!size) throw new Error("not an image");
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = side;
    const ctx = canvas.getContext("2d");
    if (!ctx) throw new Error("no canvas");
    ctx.drawImage(img, x, y, size, size, 0, 0, side, side);
    return await new Promise<Blob>((resolve, reject) =>
      canvas.toBlob((blob) => (blob ? resolve(blob) : reject(new Error("encode failed"))), "image/png"));
  } finally {
    URL.revokeObjectURL(url);
  }
}
