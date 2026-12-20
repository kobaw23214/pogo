// Which file gets which type icon. Data only, no imports: the build reads this
// module to decide which icons of the vscode-icons set to bundle (fileTypeIcons
// in vite.config.ts), and fileIcons.ts reads it to pick one at run time.
//
// The set has 1,171 file-type icons and weighs 3.7 MB; the app ships the ones
// named here — about 120 of them, 155 KB — and every other file type shows the
// generic file icon. So a name in these tables costs bytes: most icons are
// under 2 KB, a few are ten times that (license 25 KB, postcss 22 KB, babel
// 16 KB, cert 13 KB), which is why LICENSE reads as a text document and those
// tools' config files fall back to their extension. Check an icon's size
// before adding it:
//
//   node -e 'const i=require("@iconify-json/vscode-icons/icons.json").icons["file-type-NAME"];console.log(JSON.stringify(i).length)'

// Exact lowercase filenames that the extension alone can't identify.
export const SPECIAL_NAMES: Record<string, string> = {
  dockerfile: "docker",
  containerfile: "docker",
  ".dockerignore": "docker",
  "docker-compose.yml": "docker",
  "docker-compose.yaml": "docker",
  "compose.yml": "docker",
  "compose.yaml": "docker",
  "go.mod": "go-package",
  "go.sum": "go-package",
  "go.work": "go-work",
  "go.work.sum": "go-work",
  "package.json": "npm",
  "package-lock.json": "npm",
  "npm-shrinkwrap.json": "npm",
  "yarn.lock": "yarn",
  ".yarnrc": "yarn",
  ".yarnrc.yml": "yarn",
  "pnpm-lock.yaml": "pnpm",
  "pnpm-workspace.yaml": "pnpm",
  "bun.lock": "bun",
  "bun.lockb": "bun",
  "deno.json": "deno",
  "deno.jsonc": "deno",
  "deno.lock": "deno",
  "cmakelists.txt": "cmake",
  ".gitignore": "git",
  ".gitattributes": "git",
  ".gitmodules": "git",
  ".gitkeep": "git",
  ".mailmap": "git",
  license: "text",
  "license.md": "text",
  "license.txt": "text",
  licence: "text",
  "licence.md": "text",
  copying: "text",
  notice: "text",
  "claude.md": "claude",
  ".browserslistrc": "browserslist",
  browserslist: "browserslist",
  "schema.prisma": "prisma",
};

// Substring rules for config files with many spelling variants.
export const NAME_CONTAINS: Array<[string, string]> = [
  ["prettier", "prettier"],
  ["eslint", "eslint"],
  ["tailwind", "tailwind"],
  ["jest.config", "jest"],
  ["vitest.config", "vitest"],
  ["vitest.workspace", "vitest"],
  ["vite.config", "vite"],
  ["rollup.config", "rollup"],
  ["webpack.config", "webpack"],
];

// Extensions whose icon name differs from the extension itself.
export const EXT_ALIAS: Record<string, string> = {
  ts: "typescript",
  mts: "typescript",
  cts: "typescript",
  tsx: "reactts",
  mjs: "js",
  cjs: "js",
  jsx: "reactjs",
  py: "python",
  pyi: "python",
  pyw: "python",
  md: "markdown",
  markdown: "markdown",
  yml: "yaml",
  sh: "shell",
  bash: "shell",
  zsh: "shell",
  fish: "shell",
  ksh: "shell",
  ps1: "powershell",
  psm1: "powershell",
  pdf: "pdf2",
  dart: "dartlang",
  // Office documents take the modern flat ("*2") marks — same design language
  // as pdf2 — so every spreadsheet (csv included) shares one Excel icon.
  csv: "excel2",
  tsv: "excel2",
  xls: "excel2",
  xlsx: "excel2",
  xlsm: "excel2",
  xlsb: "excel2",
  doc: "word2",
  docx: "word2",
  rtf: "word2",
  ppt: "powerpoint2",
  pptx: "powerpoint2",
  ipynb: "jupyter",
  cs: "csharp",
  csx: "csharp",
  fs: "fsharp",
  fsx: "fsharp",
  kt: "kotlin",
  kts: "kotlin",
  rb: "ruby",
  rs: "rust",
  ex: "elixir",
  exs: "elixir",
  erl: "erlang",
  hrl: "erlang",
  hs: "haskell",
  lhs: "haskell",
  clj: "clojure",
  cljs: "clojure",
  cljc: "clojure",
  pl: "perl",
  pm: "perl",
  r: "r",
  jl: "julia",
  cc: "cpp",
  cxx: "cpp",
  hpp: "cpp",
  hh: "cpp",
  hxx: "cpp",
  h: "c",
  gql: "graphql",
  proto: "protobuf",
  tf: "terraform",
  tfvars: "terraform",
  mmd: "mermaid",
  txt: "text",
  log: "text",
};

// Category fallbacks: one icon covers a whole family of extensions.
export const EXT_GROUPS: Array<[string, string[]]> = [
  ["image", ["png", "jpg", "jpeg", "gif", "webp", "ico", "icns", "bmp", "avif", "tif", "tiff", "heic", "heif"]],
  ["audio", ["mp3", "wav", "ogg", "flac", "m4a", "aac", "opus", "mid", "midi"]],
  ["video", ["mp4", "mov", "mkv", "avi", "webm", "flv", "wmv", "m4v"]],
  ["zip", ["zip", "tar", "gz", "tgz", "bz2", "xz", "7z", "rar", "zst", "lz4", "jar", "war"]],
  ["font", ["ttf", "otf", "woff", "woff2", "eot"]],
  ["binary", ["exe", "dll", "so", "dylib", "bin", "o", "a", "lib", "class", "apk", "dmg", "iso", "img", "msi", "com"]],
];

// Extensions whose icon carries the same name (main.go → file-type-go). Before
// the set was cut down every one of its names worked this way; these are the
// ones worth their bytes.
export const DIRECT_EXTENSIONS: readonly string[] = [
  // languages
  "go", "java", "php", "swift", "lua", "scala", "zig", "nim", "vb", "elm", "solidity",
  // web
  "html", "css", "scss", "sass", "less", "vue", "svelte", "astro", "ejs", "twig", "liquid", "erb", "jsp", "aspx", "xaml", "qml",
  // data and configuration
  "json", "json5", "jsonld", "geojson", "xml", "xsl", "rss", "toml", "ini", "config", "sql", "sqlite", "db", "nix", "gradle", "sln", "csproj", "nginx",
  // documents, graphics and the rest
  "svg", "mdx", "rmd", "tex", "epub", "ai", "sketch", "drawio", "glsl", "wgsl", "wasm", "bat", "diff", "map", "bak",
];

/** Rules that are code in fileIcons.ts rather than rows above. */
export const DOTENV_ICON = "dotenv";
export const TSCONFIG_ICON = "tsconfig";
export const DECLARATION_ICON = "typescript";
export const DEFAULT_ICON = "default-file";

/** Every icon of the set that some rule can resolve to: what the build has to bundle. */
export function bundledIconNames(): string[] {
  const types = new Set<string>([
    ...Object.values(SPECIAL_NAMES),
    ...NAME_CONTAINS.map(([, icon]) => icon),
    ...Object.values(EXT_ALIAS),
    ...EXT_GROUPS.map(([icon]) => icon),
    ...DIRECT_EXTENSIONS,
    DOTENV_ICON, TSCONFIG_ICON, DECLARATION_ICON,
  ]);
  return [DEFAULT_ICON, ...[...types].sort().map(type => `file-type-${type}`)];
}
