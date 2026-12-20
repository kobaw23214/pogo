// What a file of the dependency cache is called on the page (ui-details 63):
// its file name, and the folder it is in as its kind names it, instead of the
// proxy's key ("maven/com/acme/a/1.0/a-1.0.pom", "pypi/files/six/six-1.0.tar.gz").
import type { RepositoryKind } from "@/api/webDependencies";

export interface FileNames {
  /** "billing-core-2.3.1.pom" */
  name: string;
  /** "com/acme/billing-core/2.3.1/", or "" */
  folder: string;
}

/** Go's module paths have their capitals as "!" and the letter. */
const unescapeGo = (path: string) => path.replace(/!([a-z])/g, (_, letter: string) => letter.toUpperCase());

export function fileNames(kind: RepositoryKind, key: string): FileNames {
  let rest = key.startsWith(`${kind}/`) ? key.slice(kind.length + 1) : key;
  // The proxy's own parts of a key: where PyPI's and npm's files are.
  if (kind === "pypi") rest = rest.replace(/^files\//, "");
  if (kind === "npm") rest = rest.replace(/^file\//, "").replace(/\/-\//, "/");
  if (kind === "go") rest = unescapeGo(rest).replace(/\/@v\//, "/");
  const cut = rest.lastIndexOf("/", rest.length - 2);
  return cut < 0 ? { name: rest, folder: "" } : { name: rest.slice(cut + 1), folder: rest.slice(0, cut + 1) };
}
