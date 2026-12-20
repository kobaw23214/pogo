// The subset of the vscode-icons collection that vite.config.ts bundles
// (fileTypeIcons there): the icons fileIconTables.ts names, nothing else.
declare module "virtual:pogo-file-icons" {
  const data: {
    /** The collection's canvas; an icon states its own size only when it differs. */
    width: number;
    height: number;
    icons: Record<string, { body: string; width?: number; height?: number }>;
  };
  export default data;
}
