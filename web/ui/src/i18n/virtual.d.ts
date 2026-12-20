// The modules vite.config.ts builds out of messages/*.ts and locales/*.json
// (see localeCatalogs there).
declare module "virtual:pogo-locales" {
  interface Tree { [key: string]: string | Tree }
  /** Catalogs that are part of this module: all of them under vitest, none in a build. */
  export const preloaded: Record<string, Tree>;
  /** One per supported language; in a build each is a chunk of its own. */
  export const loaders: Record<string, () => Promise<Tree>>;
}
declare module "virtual:pogo-locale/*" {
  interface Tree { [key: string]: string | Tree }
  const catalog: Tree;
  export default catalog;
}
