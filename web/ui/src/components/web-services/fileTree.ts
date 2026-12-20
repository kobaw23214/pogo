import type { UnitFile } from "@/api/webUnits";

/** The manifest's name is said in 文件 and nowhere else (ui-details 56). */
export const MANIFEST = "pogo-web.json";

export interface FileNode { path: string; name: string; level: number; kind: "dir" | "file"; files: number; file?: UnitFile; parent: string }

interface Dir { name: string; path: string; dirs: Map<string, Dir>; files: UnitFile[]; count: number }

/**
 * A version's files as the rows of a tree (ui-details 52, 41): the manifest
 * first, the files of a folder before the folders in it, and only what is
 * inside the folders that are open. `open` holds folder paths.
 */
export function fileRows(files: readonly UnitFile[], open: ReadonlySet<string>): FileNode[] {
  const root: Dir = { name: "", path: "", dirs: new Map(), files: [], count: 0 };
  for (const file of files) {
    const parts = file.path.split("/");
    let dir = root;
    dir.count++;
    for (const part of parts.slice(0, -1)) {
      let next = dir.dirs.get(part);
      if (!next) { next = { name: part, path: dir.path ? `${dir.path}/${part}` : part, dirs: new Map(), files: [], count: 0 }; dir.dirs.set(part, next); }
      dir = next;
      dir.count++;
    }
    dir.files.push(file);
  }
  const rows: FileNode[] = [];
  const nameOf = (file: UnitFile) => file.path.split("/").pop() ?? file.path;
  const walk = (dir: Dir, level: number) => {
    const own = [...dir.files].sort((a, b) => level === 1 && (a.path === MANIFEST || b.path === MANIFEST) ? (a.path === MANIFEST ? -1 : 1) : nameOf(a).localeCompare(nameOf(b)));
    for (const file of own) rows.push({ path: file.path, name: nameOf(file), level, kind: "file", files: 1, file, parent: dir.path });
    for (const child of [...dir.dirs.values()].sort((a, b) => a.name.localeCompare(b.name))) {
      rows.push({ path: child.path, name: child.name, level, kind: "dir", files: child.count, parent: dir.path });
      if (open.has(child.path)) walk(child, level + 1);
    }
  };
  walk(root, 1);
  return rows;
}

/** Files whose path has what is looked for, as one flat list. */
export function foundFiles(files: readonly UnitFile[], query: string, max = 200): UnitFile[] {
  const wanted = query.trim().toLocaleLowerCase();
  if (!wanted) return [];
  return files.filter(file => file.path.toLocaleLowerCase().includes(wanted)).slice(0, max);
}

/** Every folder on the way to a path. */
export function foldersOf(path: string): string[] {
  const parts = path.split("/").slice(0, -1);
  return parts.map((_, index) => parts.slice(0, index + 1).join("/"));
}
