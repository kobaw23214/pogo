# Scripts

| Path | What it is for |
| --- | --- |
| `test-linux.sh` | Go tests on Linux, in a throwaway container made from an image already on this machine. Below. |
| `ci/` | The full Linux validation (UI, Go with the race detector, Chromium, reference tasks). It builds its own images and needs registry access; see [ci/README.md](ci/README.md). |
| `trial/` | A trial instance with a scripted fake model, for looking at the interface; see [trial/README.md](trial/README.md). |

## test-linux.sh

macOS has no per-conversation command boundary, so some behaviour (and some
failures) only shows on Linux. This script runs `go test` there without
building or pulling anything: it uses the newest local `pogo:local-*` image,
the one the deployment runs.

From `pogo/`:

```bash
scripts/test-linux.sh                         # every package (./...)
scripts/test-linux.sh ./web ./tools           # some packages
scripts/test-linux.sh -run 'Gate|Policy' -v ./web
scripts/test-linux.sh --rev HEAD ./web        # a commit's tree instead of the working tree
```

Flags, with the meaning they have for `go test`: `-run`, `-skip`, `-v`,
`-count`, `-timeout` (default 40m), `-short`, `-failfast`. Its own:

| Flag | Meaning |
| --- | --- |
| `--image IMAGE` | The local image to run in. Default: `$POGO_TEST_IMAGE`, else the newest `pogo:local-*`. It is never pulled; a missing image is an error. |
| `--env NAME=VALUE` | A variable inside the container, repeatable. For the tests that only run when asked: `POGO_ESCAPE_EXPERIMENT=1` (the cross-account experiment, [docs/sandbox-escape-experiment.md](../docs/sandbox-escape-experiment.md)) and `POGO_READONLY_DIFF=1` (the read-only list's differential check; it also runs on macOS, without this script: `POGO_READONLY_DIFF=1 TMPDIR=/private/tmp go test -run TestReadOnlyTableDifferential -v ./tools`). |
| `--rev COMMIT` | Test that commit's `pogo/` tree (`git archive`) instead of the working tree with its uncommitted changes. |

**Output and exit status** are those of `go test`: one line per package
(`ok`, `FAIL`, or `?` with `[no test files]`), a failing package's output in
full, `-v` output when asked for, and a final `FAIL` line with status 1 when
any package failed, including one that did not build. Status 2 means the run
could not be set up (no Docker, no Go, no image); nothing was tested.

**What it does.** It copies the tree under `pogo/` (without `node_modules`
and `.git`) to a temporary directory, cross-compiles each package's test
binary there for the image's architecture, and runs the binaries one after
another in a single container, each from its own package directory as
`go test` does, so tests that read files next to them (`testdata/`,
`../cmd/...`) find them. The image has no Go toolchain, so for the `tools`
tests that drive the real program as a child process it also builds `pogo`
itself and hands it to them (`POGO_SUBAGENT_TEST_BINARY`). The test cache is
not used: every run runs.

**The container** is built like the deployment's app container: the same
seccomp profile (`pogo/seccomp-bwrap.json`), no capabilities,
`no-new-privileges`, a read-only root, `systempaths=unconfined` so bubblewrap
can mount its own `/proc`, and `SCOPE_REQUIRE_SANDBOX=1`, so the boundary
tests fail rather than skip when bubblewrap cannot run. It has no network,
runs as the image's user, and mounts only the temporary copy, read-only.
It is named `pogo-sota-exp-test-linux-…`, started with `--rm`, and removed
when the run ends however it ends (Ctrl-C included); the temporary copy is
deleted too. Nothing else in Docker is touched: no pull, no build, no
Compose, no other container, image, network or volume. Running it twice at
once is fine. These are the rules of [docs/sota-program.md](../docs/sota-program.md),
section 2, rule 13. It never reads `w_deploy/` or any account or key file.

**What it does not cover**: the race detector (needs cgo), the UI, Chromium,
and anything that needs the network; for those, `ci/run-linux.sh`. Tests that
skip themselves on Linux without bubblewrap or the network are reported as
passing, as `go test` would; run with `-v` to see the skips.
