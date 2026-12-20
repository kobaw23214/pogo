# pnpm lock files of one project

Each file is what a pnpm wrote for the same project, unchanged:

| File | pnpm | `lockfileVersion` |
| --- | --- | --- |
| `pnpm8.yaml` | 8.15.9 | `'6.0'` |
| `pnpm9.yaml` | 9.15.9 | `'9.0'` |
| `pnpm10.yaml` | 10.34.9 (the build image's) | `'9.0'` |
| `pnpm10-tarball-url.yaml` | 10.34.9 with `lockfile-include-tarball-url=true`, of `@types/ms` 0.7.34 and `debug` 4.3.4 | `'9.0'` |

pnpm 11.29.0 and 12.23.0 write the same as 10.34.9 (`'9.0'`); 11 adds the
integrity of an archive of GitHub's.

The project is a workspace (`pnpm-workspace.yaml` with `packages: ['packages/*']`,
and `packages/b` that needs `ms` 2.1.3), with folders `local-lib` (that needs
`is-odd` 3.0.1) and `linked`, the archive `vendor/local-tgz-1.0.0.tgz`, a git
repository and an archive served at `http://127.0.0.1:5741/`, and this
`package.json`:

```json
{
  "name": "pnpm-fixture",
  "version": "1.0.0",
  "private": true,
  "dependencies": {
    "@types/ms": "0.7.34",
    "b": "workspace:*",
    "debug": "4.3.4",
    "git-dep": "git+http://127.0.0.1:5741/git-dep.git#9125e9487a8cf7e7440a72f30d26b221b1aed991",
    "is-number": "https://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz",
    "is-positive": "github:kevva/is-positive#97edff6f525f192a3f83cea1944765f769ae2678",
    "linked": "link:./linked",
    "local-lib": "file:./local-lib",
    "local-tgz": "file:./vendor/local-tgz-1.0.0.tgz",
    "my-ms": "npm:ms@2.1.3",
    "react": "18.3.1",
    "react-dom": "18.3.1",
    "url-tgz": "http://127.0.0.1:5741/url-tgz-1.0.0.tgz"
  },
  "devDependencies": {
    "rollup": "4.30.1"
  }
}
```

Made with `pnpm install --lockfile-only --ignore-scripts` in the project, a
pnpm at a time.
