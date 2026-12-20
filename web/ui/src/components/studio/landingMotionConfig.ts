export const landingMotionPreferenceKey = "pogo:landing-motion:v1";
export const landingMotionPreference = (value: string | null) => value !== "off";

export const chapters = ["overview", "capabilities", "workspace", "possibilities", "begin"] as const;
export type Chapter = (typeof chapters)[number];

export function chapterAt(offsets: readonly number[], top: number, viewport: number, max: number) {
  if (max > 0 && top >= max - 2) return chapters[chapters.length - 1]!;
  const marker = top + viewport * 0.36;
  return chapters.reduce<Chapter>((id, chapter, i) => (offsets[i] <= marker ? chapter : id), "overview");
}

export function sceneProgress(scroll: number, start: number, distance: number): number {
  if (!Number.isFinite(scroll) || !Number.isFinite(start) || !Number.isFinite(distance) || distance <= 0) return 0;
  return Math.max(0, Math.min(1, (scroll - start) / distance));
}

export function easeScene(progress: number) {
  const t = sceneProgress(progress, 0, 1);
  return t * t * (3 - 2 * t);
}

// Enlarge relative to the original sheet. The compact spread leaves room
// for the title on tablets. No aspect ratio can shrink a sheet on opening.
export function spreadScale(width: number, height: number) {
  const aspect = width / Math.max(1, height);
  return 1.22 + Math.min(0.18, Math.abs(1 - aspect) * 0.24);
}

// Each print starts in the original collage. Its two destinations are centre
// coordinates in the open stage, expressed as percentages for wide/tall layouts.
export const cinemaPlanes = [
  { id: "archive", kind: "archive", x: 17, y: 18, w: 25, r: -9, wide: [6, 19, -13], tall: [8, 14, -15], z: 1 },
  { id: "iris", kind: "image", x: 28, y: 2, w: 27, r: 4, wide: [21, 19, -9], tall: [24, 13, -8], z: 2 },
  { id: "leaf", kind: "image", x: 57, y: 8, w: 28, r: 9, wide: [79, 16, 11], tall: [72, 10, 10], z: 3 },
  { id: "shell", kind: "image", x: 74, y: 24, w: 22, r: -6, wide: [90, 48, 7], tall: [92, 31, 13], z: 4 },
  { id: "blueprint", kind: "blueprint", x: 7, y: 35, w: 27, r: 3, wide: [5, 46, -8], tall: [4, 30, -12], z: 5 },
  { id: "mountain", kind: "image", x: 57, y: 29, w: 31, r: 5, wide: [79, 81, 8], tall: [73, 85, 9], z: 6 },
  { id: "wave", kind: "image", x: 37, y: 17, w: 31, r: -4, wide: [50, 5, 4], tall: [47, 22, 3], z: 7 },
  { id: "vellum", kind: "vellum", x: 29, y: 39, w: 28, r: -5, wide: [96, 81, -13], tall: [94, 74, 10], z: 8 },
  { id: "neuron", kind: "image", x: 49, y: 35, w: 25, r: 7, wide: [22, 77, -8], tall: [21, 74, -10], z: 9 },
  { id: "ticket", kind: "ticket", x: 16, y: 72, w: 28, r: -5, wide: [48, 80, -4], tall: [43, 85, -5], z: 10 },
  { id: "tag", kind: "tag", x: 75, y: 71, w: 19, r: 10, wide: [3, 82, 11], tall: [3, 63, 14], z: 11 },
] as const;

export const atlasImages = cinemaPlanes.filter(plane => plane.kind === "image");
