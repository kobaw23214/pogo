# Dependency proxy of Web services

A build has no network but one on which there is nothing but this proxy. It
gives builds what Maven, npm, pip and the go command ask for, from up to four
repositories that an administrator sets, with the accounts the administrator
entered, and keeps it. Without a repository it gives out what it has kept.

It does not start by itself, publishes no port and never sees Docker.

~~~sh
pogo-web-deps \
  -listen 0.0.0.0:8090 \
  -admin-listen unix:/run/pogo-web-deps/admin.sock \
  -admin-token-file /run/pogo-web-deps/token \
  -state-dir /var/lib/pogo-web-deps \
  -forbid 10.213.0.0/16,10.212.0.0/16
~~~

| Option | Default | |
|---|---|---|
| `-listen` | `0.0.0.0:8090` | Builds. Only GET and HEAD; nothing here changes anything. |
| `-admin-listen` | `unix:/run/pogo-web-deps/admin.sock` | The main process. A wildcard address is refused: builds must not reach it. |
| `-admin-token-file` | `/run/pogo-web-deps/token` | Made on the first start (0600). Share its directory with the main process and with nothing else. |
| `-state-dir` | `/var/lib/pogo-web-deps` | `repositories.json` (the settings with the accounts, 0600) and `cache/`. One proxy at a time. |
| `-cache-mib` | 10240 | What was not used for the longest time goes first, also when there are more entries than one for each 48 KiB. |
| `-max-file-mib` | 2048 | The largest file; never more than half of the cache. |
| `-fresh` | `5m` | How long what may change is given out without asking again. |
| `-forbid` | none | Networks no repository is in, whatever its settings allow: those this installation is on. |
| `-ca-file` | none | Certificates that are trusted in addition to the system's. |
| `-healthcheck` | | Asks the listener of a running proxy whether it answers, and exits. |

The image needs the certificates of public authorities (`ca-certificates`) and
nothing else. The proxy runs as any user that owns the state directory and the
directory of the token and the socket. 512 MiB of memory are enough, whatever
builds ask for. A cache of more than 10 GiB needs 100 MiB more for each 10 GiB.

## What builds get

| Tool | Address | |
|---|---|---|
| Maven | `/maven` | As a mirror of `*` in a settings file. Files pass through as they are. |
| npm, pnpm | `/npm/` | The addresses of archives in documents lead here. |
| pip | `/pypi/simple/` | JSON and HTML, whichever the index has; files are at `/pypi/files/`. |
| go | `/go` | The module proxy protocol. `/go/sumdb/sum.golang.org/` if a checksum database is set; without one, `supported` is 404. |

A build is told why it does not get something in the status line and in the
body, in which its tool looks for it. 404 is the repository's own answer; 424 is
everything that asking again does not help with, such as that no repository is
configured; 5xx and 429 are worth another try, which all of these tools make.

Releases, archives, wheels and versions never change and are fetched once. What
may change is asked for again after `-fresh`, with the validators that the same
repository gave. If it cannot be asked, the one in the cache is given out, and
the administrator sees that. Without a repository, pages, documents and lists
have only what is in the cache.

## What it connects to

The hosts in the settings and no others, whether a redirect or a repository's own
index leads there. Every address of a name is looked at, and the connection goes
to what was looked at. Loopback, link-local and cloud metadata addresses, the
proxy's own and those in `-forbid` are never connected to; other internal ones
and plain http only for a repository whose settings allow it. Accounts go to the
scheme, host and port they were entered for. Proxies in the environment are not
used.

## Moving a cache

`GET /v1/cache/export` is a tar stream with each content once, and the entries at
its end, so that one that was cut off is refused. An import is taken in whole or
not at all: content has to be what its name says, an entry has to be of a name
that a request could have made, and nothing in the archive is taken for a path.
What is here and never changes is kept if the archive has something else.

`POST /v1/cache/import` also takes local repositories, as tar or tar.gz: Maven's
`~/.m2/repository`, Go's `$GOMODCACHE/cache/download` and folders of Python's
wheels and source archives, below whatever folders they were packed with. What
they are is known by what they have; `?summary=1` holds one until an
administrator has seen what was made of it and chosen where it goes. Links,
special files and paths that lead out of the archive are refused. See
`pogo/docs/design/web-deps-offline.md`.

## Which versions there are

`POST /v1/versions` says, of up to 50 packages named by name or by a path that a
build asked for, which versions builds get whole from the cache and the base
library: of Maven a pom and a jar, of Go a `.mod` and a `.zip`, of PyPI a file
(and whether one is for the target), of npm a file that the document lists. It
reads and tells nothing else; the app adds it to what a failed build missed.
