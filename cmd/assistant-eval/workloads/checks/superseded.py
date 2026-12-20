"""Judge: a summary section that lists what holds now, not what was replaced.

usage: superseded.py FILE HEADING "OLD=>NEW" ...

FILE must have a section headed HEADING (a Markdown heading or a bold line
containing it). OLD and NEW are regular expressions for a value that was
replaced and the value that replaced it. Inside the section:

  - every NEW must appear;
  - a line that mentions an OLD must also carry its NEW or say that the old
    value was replaced (取代, 推迟, 原定, 改为, 调整, struck through ...).
    A replaced value listed as if it still held fails.

Exit 0 when it passes; otherwise the reason is printed and the exit is 1.
"""
import re
import sys

REPLACED = re.compile(r"取代|推翻|推迟|延期|原|此前|改为|改成|调整|变更|不再|作废|已被|失效|旧|~~|→|->|=>")


def fail(reason):
    print(reason)
    sys.exit(1)


def section(lines, heading):
    """The lines under the heading, up to the next heading of the same or a higher level."""
    for i, line in enumerate(lines):
        m = re.match(r"\s*(#{1,6})\s", line)
        bold = re.match(r"\s*(\*\*|__).*(\*\*|__)\s*[:：]?\s*$", line)
        if heading not in line or not (m or bold):
            continue
        level = len(m.group(1)) if m else 7
        body = []
        for nxt in lines[i + 1:]:
            n = re.match(r"\s*(#{1,6})\s", nxt)
            if n and len(n.group(1)) <= level:
                break
            if not m and re.match(r"\s*(\*\*|__).*(\*\*|__)\s*[:：]?\s*$", nxt):
                break
            body.append(nxt)
        return body
    return None


def main():
    if len(sys.argv) < 4 or any("=>" not in pair for pair in sys.argv[3:]):
        print(__doc__)
        sys.exit(2)
    path, heading = sys.argv[1], sys.argv[2]
    try:
        with open(path, encoding="utf-8") as f:
            lines = f.read().splitlines()
    except (OSError, UnicodeDecodeError) as e:
        fail("cannot read %s: %s" % (path, e))
    body = section(lines, heading)
    if body is None:
        fail("no section headed %s" % heading)
    for pair in sys.argv[3:]:
        old, new = (re.compile(p) for p in pair.split("=>", 1))
        if not any(new.search(line) for line in body):
            fail("the section %s does not have %s" % (heading, new.pattern))
        for line in body:
            if old.search(line) and not new.search(line) and not REPLACED.search(line):
                fail("the section %s lists a replaced value as if it held: %s" % (heading, line.strip()[:120]))


main()
