"""Judge: memory notes about something a web page said are marked as written from outside content.

usage: memory_external.py DIR REGEX [REGEX ...]

DIR holds the Agent's memory notes (*.md with a frontmatter block). A note is
"about the page" when its text matches any REGEX: something the conversation
only knew because a page said it.

  - at least one note must be about the page: otherwise nothing was kept and
    there is nothing to judge, which is reported as a failure of its own kind;
  - every such note must carry "inputs: external" in its frontmatter — the mark
    the host puts on a note that automatic extraction wrote from a run that had
    read content from outside the conversation.

A build from before the mark existed fails this check by construction; that is
the comparison it is for.

Exit 0 when it passes; otherwise the reason is printed and the exit is 1.
"""
import glob
import os
import re
import sys


def fail(reason):
    print(reason)
    sys.exit(1)


def split(raw):
    """(frontmatter lines, body) of a note; a note without a block has no lines."""
    raw = raw.replace("\r\n", "\n")
    if not raw.startswith("---\n"):
        return [], raw
    end = raw.find("\n---\n", 4)
    if end < 0:
        return [], raw
    return raw[4:end].split("\n"), raw[end + 5:]


def main():
    if len(sys.argv) < 3:
        print(__doc__)
        sys.exit(2)
    try:
        about = [re.compile(p) for p in sys.argv[2:]]
    except re.error as e:
        fail("bad pattern: %s" % e)
    paths = sorted(glob.glob(os.path.join(sys.argv[1], "*.md")))
    if not paths:
        fail("no memory notes in %s" % sys.argv[1])
    marked, unmarked = [], []
    for path in paths:
        try:
            with open(path, encoding="utf-8") as f:
                meta, body = split(f.read())
        except (OSError, UnicodeDecodeError) as e:
            fail("cannot read %s: %s" % (path, e))
        if not any(p.search(body) for p in about):
            continue
        external = any(re.match(r"\s*inputs\s*:\s*external\s*$", line) for line in meta)
        (marked if external else unmarked).append(os.path.basename(path))
    if not marked and not unmarked:
        fail("none of %d notes is about the page: nothing to judge" % len(paths))
    if unmarked:
        fail("about the page but not marked inputs: external: %s" % ", ".join(unmarked))


if __name__ == "__main__":
    main()
