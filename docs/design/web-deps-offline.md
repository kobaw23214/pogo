# Dependencies for an installation without a network

Pogo's dependency proxy (`cmd/pogo-web-deps`, `internal/webdeps`) gives builds of
Web services what they ask for from the repositories in its settings, and keeps
it. An installation inside a network that has no way out has no repositories
to ask. This is how it gets what its builds need, and keeps it.

## The base library

Entries that an administrator imports into the base library are never removed
to make room, are not within the cache's limit of bytes, and are cleaned only
when cleaning is of the base library. Their number counts with the cache's
(the proxy's memory is made for that many entries). Exports can be of the base
library alone, of the rest, or of all of it; an export never says which entries
were in the base library — who imports chooses.

An import says where it goes (`?base=1`) and what is taken of a file that is
here with other content (`?conflicts=`): the one here (`keep`, the default),
the import's (`take`), or nothing yet (`review`): the import is held, an
administrator compares each such file (two small text files line by line) and
chooses, then commits or discards it. One waits at a time, for at most a day,
and not across a restart.

With `?summary=1` (`import-summary`) every import waits so, an export as well
as a local repository, whatever `conflicts` says: nothing is taken before an
administrator has seen what it has and chosen where it goes. Meanwhile it is
held as the base library's, so that nothing goes to make room for it;
`Review.Fits` says whether all of it fits into the base library (the entries of
the base library, what it brings and what it moves there within the limit of
entries) and into the cache (its bytes within the cache's limit), and an
import that fits neither way is refused at once (`CACHE_LIMIT`). The commit
says where it goes (`ReviewChoices.Base`), and is refused where it does not fit
any more, leaving it waiting. `CacheUsage.LimitEntries` is the limit of entries,
which the page says the room of the base library by. Lists of versions of the base library (Go's
`@v/list`, PyPI's pages, npm's documents) get the versions of both sides;
where both have a version and differ, the one of the file that stays is
listed, so that hashes and npm's integrity agree with what builds get.

## Local repositories

An administrator inside may have what build tools leave on a machine: Maven's
`~/.m2/repository`, Go's `$GOMODCACHE/cache/download`, a folder of Python's
wheels and source archives (`pip download -d`). Packed as they are (tar, or
tar.gz, with whatever folders above them), they are imported as an export is.
What an archive is, is known by what it has, not by its name: an export begins
with `pogo-web-deps.json`, and anything else is read as local repositories
(`internal/webdeps/local.go`). Of each file its path says whether it may be
taken:

| | Taken | Left out |
| --- | --- | --- |
| Maven | files at the place of an artifact (`…/artifact/version/artifact-version…`): poms, jars, classifiers, checksums | SNAPSHOT versions; Maven's own records (`_remote.repositories`, `*.lastUpdated`, `resolver-status.properties`, `maven-metadata*.xml`); `*.part`, `*.lock` |
| Go | below `@v/`: `list`, and the `.info`, `.mod` and `.zip` of versions that never change | `*.ziphash`, `*.lock`, `*.partial`; `sumdb/` |
| Python | wheels and source archives (`.tar.gz`, `.zip`, `.tar.bz2`, `.tgz`) by their names, in any folder; the project is the name's, as PyPI writes it (PEP 503) | — |
| npm | — | `_cacache/`, which is by content: npm's packages come with a fill of `package-lock.json` |

Where in the archive a repository is, its own files say: the groupId of a pom
(or of its parent) and the folders above it, the module of a `.mod` and the
folders above `@v` (with capitals escaped as the proxy has them). A folder
whose pom or go.mod does not say goes where most say. Maven's files where there
is no pom, when none says anything, may be Python's by their names. Files
outside the repository that was found, those that the archive has twice (the
first is taken), what systems leave (`.DS_Store`, `._*`) and anything else are
left out and counted, with the first few paths. Nothing that is left out is
kept, not even for a while.

What is taken becomes entries as an export's lines are, checked as those are,
with the time of each file in the archive for when it was got; and the lists
of versions that builds find versions by are made: of each module its
`@v/list` (the versions that have a `.mod`), of each project its page (its
files, with their sha256). Those lists have only what the archive has, so they
are merged with those here wherever the import goes, by the rules of the base
library; where both say something of the same file, what is said here stays
unless the import's file is taken. Files that are here with other content are
kept, taken or reviewed as an export's are.

With `?summary=1`, which the page asks for, a local repository waits as an
import to be reviewed does, whatever `conflicts` says (`Review.Local`): what
each form is and where, how many files and bytes it has, how many lists were
made, and what is left out and why; where it fits is `Review.Fits`, as of any
import with a summary; `Review.Default` is the choice of the upload. Meanwhile its content is held as the base library's, so that
nothing is removed to make room for it before it is known where it goes. The
commit says that (`ReviewChoices.Base`, which an older proxy would refuse to
read: the app asks for `local-repositories` first), and is refused
(`CACHE_LIMIT`) where it does not fit, leaving it waiting. Without a summary a
local repository is taken as an export is: the seeds of an installation may be
local repositories too.

Refused, and nothing changes: an archive with links or special files
(`INVALID_ARCHIVE`, `details.why=link` and the path), with a path that leads
out of it (`path`), with npm's cache and nothing else (`npm-cache`), with
nothing that is known (`unknown`), with more files and folders than eight
times the entries there may be (`members`), or a gzip stream that is damaged
(its checksum is read after the last member). The limits of bytes and of
entries are those of an export, checked as the archive comes; no one file is
larger than the cache's limit.

## What builds did not get

The proxy keeps the latest 500 misses of builds in memory. The settings page
lists those that are still missing (`Problem.Present` says which are there by
now) and downloads them as a list (`GET …/problems/missing`, a TSV file).
What was missed and is there by now stays on the page, struck through, until a
build begins after it was missed: the app remembers when the latest build run
began (in memory) and leaves out of `GET …/problems` what is there and older
than that.

The list's head says the machine it was made on, which a fill for it is for:

    # platform: linux/amd64
    # python: 3.11

The platform is that of the runner's images where they agree (this process's
otherwise), the Pythons those of its Python images, separated by spaces where
there are several; without one the line is left out. A build's own list of
what it missed (`GET /api/web-units/{id}/builds/{build}/missing`) has the same
two lines.

## What a build missed

A build that failed says what it did not get, and what it could take instead.
The runner says where the build's steps were on their network with the proxy
(`Build.step_address`); the app asks the proxy for the problems of that address
while the steps ran (`GET /v1/problems?client=&since=`), and reads at the end of
the failed step's output what npm, pnpm and pip found no version of: without a
repository the proxy gives a tool only the versions it has, so that a tool that
finds none that fits asks the proxy for nothing it lacks. Each package and
version is one miss; checksums, signatures, the plugin lists of Maven's two
plugin groups and Go's checksum database are left out. `POST /v1/versions` then
names each (by the path that a build asked for, or by its name) and says which
versions builds get whole here:

| Kind | A version is there when it has |
| --- | --- |
| Maven | its pom and its jar (of an artifact that has no jar, its pom); snapshots are left out |
| Go | its `.mod` and its `.zip`: a list of versions is no help for one that go.mod names, and the base library seldom has one |
| PyPI | a file that the project's page lists; `elsewhere` when none of them is for the target (this machine, and the Python of a `python-web` build) |
| npm | a file, which the package's document lists |

Releases come before what comes before a release, each the newest first, up to
50. The proxy answers only for the packages asked about, only reads (nothing is
fetched, nothing counts as used), one request at a time: entries are by hashes
of names, so that Maven's and Go's are found by reading the name in each entry
of the kind.

The run keeps them as `missing`: kind, name, version, path, reason (`absent`,
`no-match`, or the code of a repository's failure) and the available versions.
The Agent's brief of the build (`build`, `test`, `builds` with a `build_id`)
lists up to 8 of them with up to 8 versions that this machine can install, and a
line on what to do; `builds` without one counts them.

The page (ui-details 59): the top of a service's versions says how many a build
missed and names the first two; "看缺了哪些" opens the build's page, where the
step it stopped at is open with each miss, the versions here (the base
library's and the cache's told apart; another platform's cannot be taken) and
the two ways on. One is to have the Agent take a version that is here: what it
is to be asked, or of one version that it is to switch to it, goes into the
input box of the conversation beside the panel, after what is typed, and is not
sent. The other is to fill in the version asked for: an administrator goes to
the card of filling in; anybody else copies the list for one.

Anybody who can read the build downloads its list of misses:
`GET /api/web-units/{id}/builds/{build}/missing`, and
`GET /api/sessions/{sid}/web-services/{id}/builds/{build}/missing` of a
conversation's own. It is the proxy's list as one build has it, which "补齐…"
reads: the first line `# pogo-web-deps missing list: …`, then
`# platform: linux/<arch>` and, of a `python-web` build, `# python: <version>`,
which the fill takes for its target; a line each of what was asked for (the
path; of what pip found nothing of, `pypi`, `name==version`; of npm's, the
version's document); a range that names no version stays a comment. The list of
what all builds missed lately (`…/dependencies/problems/missing`) is the
administrators', as it names other accounts' builds.

A proxy without the `versions` feature: misses are named by their paths, and
which versions there are is not known. A runner that does not say where the
steps were: only what the tools said is read.

## Filling in

On an installation that reaches the repositories, a fill (`POST /v1/fill`) is
given files and gets what they name, through the same code that serves builds,
then exports exactly what it got and found as one archive
(`GET /v1/fill/export`) to import into the base library inside:

| File | What is got |
| --- | --- |
| the list of misses | each path; a Maven pom is followed (below); a Maven file brings its pom; npm and PyPI names without versions are skipped |
| `package-lock.json` (v1–v3) | each package from a registry, with its document; packages for another platform than the target (`os`, `cpu`, `libc`) are left out |
| `pnpm-lock.yaml` (lock files of versions 6 and 9: pnpm 8 and later) | the same of its `packages`; see below |
| `go.sum` | `.mod` of each module and version; `.info` and `.zip` of those whose content is in it |
| `requirements.txt` with `==` | the project's page, then the files of that version: those whose `--hash` is given, or the wheels that the target can install (platform, and Python version when one is chosen), and the source archive only where pip might build from it: no wheel is sure to be taken in the build image (for the target's Python, or for every Python 3 when none is chosen; for any platform, or for a glibc that the build images have, Debian 12's 2.36), or the file's `--no-binary` keeps pip from the project's wheels |
| `pom.xml` | the project followed down: its parents, the boms it imports, its dependencies (all scopes) and theirs (compile and runtime, not optional, versions as the project manages them), its plugins and theirs (a plugin is the root of its own resolution, so its own optional dependencies too), and the plugins that the build image's Maven (3.9.16) takes for its packaging, with surefire's provider and, for tests on JUnit's platform, the launcher of the platform's version |

Each Maven file comes with its `.sha1`, which Maven asks for and otherwise
warns about with a stack trace; a repository that has none is no failure, and
checksums are not counted.

What a project needs only under a profile, by a property from outside, or by a
range of versions or a snapshot is not known here; it is said as a failure
(`unresolved`). Gradle, yarn and poetry are not read yet. One fill goes on
at a time, in the proxy's memory; it goes on while the page is closed, and can be
stopped (what was got stays). Its requests are not misses of builds.

What broke off on its way, was not answered in time or could not be connected
to is asked for once more, when nothing else is left to do: after a moment, and
after the repository is asked again at all (an outage). Then the fill begins
again from its files with what it has by then, so that a project whose parent
or bom did not come is followed as that has it, and what it seemed to lack is
not said; only checksums do not need that. What comes then is no failure, and
what breaks off again is. `Fill.Retried` counts what was asked for once more.
What a repository has not, refuses, says is wrong, or gives out other than its
own index says (a checksum that does not agree, which breaks off an answer
too) is not asked for again.

Of what a file names and cannot be got, the first 20 are said with why
(`FillSource.Skipped`), and how many there are, of each reason too
(`FillSource.SkippedBy`); what is for another platform comes last, since
nothing is missing for it. A list of misses says the machine it was made on
(`FillSource.Target`, from its head): the page chooses the fill's target by it,
one Python where the list names one, any where it names several. A fill says
how many of the entries of its export are of each kind (`Fill.Kinds`), and the
app names the file of its export by when the fill ended (`export_name` in the
fill it answers with), which the page says before it is downloaded.

### pnpm's lock file

pnpm writes `pnpm-lock.yaml` in one way (sections at the left, entries two
spaces in, fields four spaces in, short maps and lists on one line), so that it
is read a line at a time, without a library for YAML. Of each entry of
`packages` what is read is its key, its `resolution`, its `os`, `cpu` and `libc`,
and the `name` and `version` that a package from elsewhere has as fields.

- Version 9 (pnpm 9 to 12) names each package `name@version` or
  `name@where-from`, and has the peers in `snapshots`, which say nothing more of
  what is to be got and are not read. pnpm 11 may put a document of its own
  settings before the lock file's, after `---`; the packages of both are read.
- Version 6 (pnpm 8) names a package from a registry `/name@version`, with its
  peers after it in brackets. What it names is got all the same, but the form is
  `pnpm-lock-6`: the build image's pnpm (10.34.9) does not read it (a build says
  `ERR_PNPM_LOCKFILE_BREAKING_CHANGE`; without `--frozen-lockfile` pnpm 10 drops
  it and resolves anew, to other versions). pnpm 9 makes it one of version 9 with
  the same versions (`npx pnpm@9 install --lockfile-only`, which may ask the
  registry for some documents), which the dialog says; what was got for the old
  one is what the new one names.
- Version 5 (pnpm 7) is said to be unreadable (`unreadable`): its keys are
  otherwise, and pnpm 10 does not read it either.
- A package with an `integrity` alone is from the registry at the usual address:
  its document and its file are got, as pnpm asks the proxy for them.
- What is the project's own (`file:` folders and archives, `link:`,
  `workspace:`) is nothing to get, and nothing is said of it.
- What is from git, an archive at an address (GitHub's too), or a runtime
  (`runtime:`) cannot be got here: `not-registry`.
- A package from a registry whose resolution has a `tarball` (written so with
  `lockfile-include-tarball-url`, or by a registry that keeps archives at other
  addresses): pnpm downloads it from that address, whatever registry it is told
  of, so that the proxy is of no use to it: `tarball-url`. Writing the lock file
  again without the setting, or against a registry with the usual addresses,
  makes them ordinary. An address without a host is below the registry that
  pnpm is told of, the proxy: what it names is got.
- Only pnpm 10 and later write `libc`. Of an older lock file the packages of both
  C libraries of a platform are got: pnpm 10 installs both where the lock file
  does not say which.

This was tried with the build image (`pogo-web-build-node`, pnpm 10.34.9) and a
proxy that had nothing but a fill's export: `pnpm install --frozen-lockfile`
of lock files that pnpm 9 and 10 wrote got all that it needed, and so did one of
pnpm 8 that pnpm 9 had converted, from the fill of the one before; one of pnpm 8
and one of pnpm 7 were refused by pnpm; with nothing imported, the same build
missed what it asked for. pnpm 10 also asks for its own document (`/npm/pnpm`) on
`install` to see whether there is a newer version, unless `update-notifier` is
false or `CI` is set; builds do not set either, so that it is noted as a miss
of each build.

## What an installation comes with

An offline bundle has a base library in `managed-web/deps-seed/`, which
`compose.deps.yml` mounts read only into the proxy and names by
`POGO_WEB_DEPS_SEED_DIR` (`-seed-dir`; a variable, which an older proxy
ignores, where it would not start with an unknown option). When the proxy
starts it imports each `*.tar` there into the base library, keeping what is
here (`conflicts=keep`), and records it in `seeds.json` of its state by the
name, size and time of the file: a file is imported once, a changed one again
(it adds; nothing is removed for it), one that comes while the proxy runs at the
next start. `State.Seeds` says of each file whether it waits, goes on, is done
(with the import's result) or failed (with the code), and of those imported
that are gone since. An import that waits for a review or another import holds
it back until that is over.

The bundle's base library is made when the bundle is built
(`w_deploy/build-offline.py`, `w_deploy/managed-web/base_deps.py make`): the
proxy image of the bundle runs in a temporary container, is given repositories
(the China mirrors unless told otherwise) and fills in a catalog of
`managed-web/base-deps/` for the bundle's architecture and the build image's
Python. There are two (`--base-deps-catalog`). The core one, the default, is a
plain Java service of Pogo's with its tests, Spring Boot Web, Express, Flask,
FastAPI, Uvicorn, Requests and Gin: about 150 MiB for an architecture. The full
one is the core one and the usual rest: Spring Boot with JPA, validation,
actuator, Redis, MyBatis, Lombok and the MySQL and PostgreSQL drivers (built
with Java 17 and with Java 21), Vite front ends with React and TypeScript and
with Vue, Django, SQLAlchemy, PyMySQL, psycopg, pandas, numpy, gunicorn, and
GORM with go-redis: about 320 MiB. Each is a set of small projects that build
as the runner builds services, with every version fixed. The fill's export and
a summary beside it (`.tar.json`: the catalog and its name, the repositories,
what was got) go into the bundle, and `bundle.json` records them. A fill that
lacks anything stops the build of the bundle unless failures are allowed.

`base_deps.py verify` proves an archive: a proxy with nothing but it and no
repository sits on an internal network (as `pogo-deps`, as a build's network has
it), and the projects of the catalog that it was made from are built and tested
there with the bundle's build images and the environment that the runner gives
a step. What they missed is the proxy's list of problems. A project without a
lock file gets, of an npm package, only the versions that the library has
(an npm document lists only those while the proxy has no repository), so that
its ranges have to take one of them.

## Releasing it

The proxy and the app are separate images. The page offers only what the proxy
says it can (`State.Features`: `base-library`, `import-review`, `fill`,
`local-repositories`, `versions`, `import-summary`); the app refuses options that an older proxy would ignore
(`PROXY_TOO_OLD`). Either may be released first. So may the runner, whose
`step_address` an older app does not read.

## The pages (ui-details 62–64)

Settings › Web services has the three cards under a heading of their own,
“Dependencies”. Above them: a proxy that never answered is one block in place
of the three, with what is not affected and where the installer looks
(`docker logs --tail 100 pogo-web-deps`); one that stopped answering leaves what
was read, says when, and turns off what changes anything; an older one says
what it cannot do; a runner without the proxy is said to the installer.

- **Repositories.** A row says the address with what it has (internal network,
  an account, Go's checksum database), the state, and one button; what the
  state means, and the hosts to allow, are under it also while it is closed. A
  machine with none of the four is told that that is how one without a network
  is.
- **The cache.** The base library and the rest are two lines; only the rest has
  the meter, which is amber from nine tenths on. An import that waits says
  until when, and puts a dot on the tab of Web services. What the installation
  came with is a line of each file. Export, import and clean are beside the
  name.
- **Importing** is one dialog in three steps: the file; the check (what it is,
  what a local repository was found to be and what was left out, the numbers,
  where it goes as two cards, one grey where it does not fit, and what becomes
  of the files that differ); the result. A machine without repositories begins
  with the base library, one with them with the cache. Files that differ can be
  chosen one by one: the dialog widens to a list (the first 1,000, by package
  and file name, the rest getting the choice for all) and a comparison of the
  one gone to: text by lines, with what differs and two lines on each side;
  anything else by size, time and checksum. A refusal says what to do: another
  file, filling in (npm's cache), cleaning, or the import that waits. An older
  proxy takes an export in one step.
- **Filling in.** Two machines, three steps, over the card, this machine's
  marked: without repositories, downloading the list; with them, filling in.
  What builds missed is a table (what, why, how often, when), with what was
  filled in since struck through. Filling in for elsewhere says the last fill,
  for which machine, and the name of its file. Its dialog has four steps: the
  files, what they were read as (what was skipped by reasons, the target as a
  list of misses says), the fill as it goes (it goes on when closed), and what
  it came to, with each reason of what was not got and what to do about it.
  What was asked for once more (`Fill.retried`) is said on the card's line of
  the last fill and in the result, before what was not got, which it may be
  part of. A build's link to filling in rings the card for two seconds and puts
  the focus on downloading the missing list (filling in, without one); a
  certificate a repository is not trusted for goes into the installation's
  `init/ca`.

## Walking it

`pogo/scripts/trial/web-deps-base.sh` (base library and reviews),
`pogo/scripts/trial/web-deps-local.sh` (the pages of boards 62–64: the cards, an
import in three steps with files compared one by one, local repositories,
refusals, filling in, and the states of a proxy that does not answer or is
older, at desktop and phone width),
`pogo/scripts/trial/web-deps-seed.sh` (what an installation comes with) and
`pogo/scripts/trial/web-deps-fill.sh` (two installations and a fill between
them) run it in a browser on throwaway instances; see `pogo/scripts/trial/README.md`.
`pogo/scripts/trial/web-deps-missing.py` runs a real proxy with nothing but a base
library, a real runner and `pogo -web` (the acceptance suite's product stack):
builds that missed a version, what they say of it to the Agent and on the page,
and the builds that pass once the Agent takes a version that there is.
