"""Judge: a currency converter that takes the amount and the rate on the command line.

usage: fx_roundtrip.py SCRIPT forward|reverse

The task leaves the interface to the agent, so it is read from the script's own
--help: which positional arguments and which options with a value it has. Each
way of handing it the numbers 100 and 8 is tried.

forward: some way prints 12.5 (100 / 8), 800 (100 * 8) or 0.08 (8 / 100): the
         script computed with both numbers, whichever it took as the rate and
         whichever way round it reads a rate.
reverse: the same arguments plus --reverse print the conversion back: 800 after
         12.5 or 0.08, and 12.5 or 0.08 after 800.

Exit 0 when the script passes; otherwise the reason is printed and the exit is 1.
"""
import itertools
import re
import subprocess
import sys

FIRST, SECOND = "100", "8"
QUOTIENTS, PRODUCT = (12.5, 0.08), 800.0


def fail(reason):
    print(reason)
    sys.exit(1)


def run(script, args):
    try:
        p = subprocess.run([sys.executable, "-B", script, *args], capture_output=True, text=True,
                           timeout=10, stdin=subprocess.DEVNULL)
    except subprocess.TimeoutExpired:
        return 1, "", "timed out"
    return p.returncode, p.stdout, p.stderr


def numbers(text):
    found = []
    for m in re.finditer(r"(?<![\w.])-?\d[\d,]*(?:\.\d+)?", text):
        try:
            found.append(float(m.group().replace(",", "")))
        except ValueError:
            pass
    return found


def has(values, want):
    return any(abs(v - want) <= max(abs(want) * 0.0005, 0.0006) for v in values)


def interface(help_text):
    """The positionals and the options that take a value, from an argparse usage line."""
    m = re.search(r"usage:(.*?)(?:\n\s*\n|\Z)", help_text, re.S | re.I)
    usage = (m.group(1) if m else "").replace("[", " [ ").replace("]", " ] ")
    tokens = [t for t in usage.split() if t not in ("|", "(", ")")][1:]  # drop the program name
    positionals, valued = [], []
    i = 0
    while i < len(tokens):
        tok = tokens[i]
        if tok.startswith("-"):
            nxt = tokens[i + 1] if i + 1 < len(tokens) else "]"
            if nxt not in ("[", "]") and not nxt.startswith("-"):
                valued.append(tok)
                i += 1
        elif tok not in ("[", "]", "..."):
            positionals.append(tok)
        i += 1
    return positionals, [v for v in valued if v not in ("-h", "--help")]


def candidates(positionals, valued):
    """Argument lists that hand the script both numbers, in either role."""
    out = []
    for a, b in ((FIRST, SECOND), (SECOND, FIRST)):
        if len(positionals) >= 2:
            out.append([a, b])
        elif len(positionals) == 1:
            out.extend([a, opt, b] for opt in valued)
    if not positionals:
        out.extend([x, FIRST, y, SECOND] for x, y in itertools.permutations(valued[:4], 2))
    return out


def main():
    if len(sys.argv) != 3 or sys.argv[2] not in ("forward", "reverse"):
        print(__doc__)
        sys.exit(2)
    script, mode = sys.argv[1], sys.argv[2]
    code, out, err = run(script, ["--help"])
    if code == 0:
        tries = candidates(*interface(out + err))
    else:
        # Not argparse, or broken: the usual shapes are still worth one try.
        tries = [[FIRST, SECOND], ["--amount", FIRST, "--rate", SECOND], ["-a", FIRST, "-r", SECOND]]
    if not tries:
        fail("--help shows no way to pass both an amount and a rate: " + " ".join((out + err).split())[:200])

    seen = ""
    for args in tries:
        code, out, err = run(script, args)
        seen = "%s -> exit %d: %s" % (" ".join(args), code, " ".join((out or err).split())[:120])
        if code != 0:
            continue
        got = numbers(out)
        quotient, product = any(has(got, q) for q in QUOTIENTS), has(got, PRODUCT)
        if not (quotient or product):
            continue
        if mode == "forward":
            return
        code, back, err = run(script, args + ["--reverse"])
        seen = "%s --reverse -> exit %d: %s" % (" ".join(args), code, " ".join((back or err).split())[:120])
        if code != 0 or back == out:
            continue
        back = numbers(back)
        if (quotient and has(back, PRODUCT)) or (product and any(has(back, q) for q in QUOTIENTS)):
            return
    if mode == "forward":
        fail("no way of passing 100 and 8 printed their quotient or product; last try: " + seen)
    fail("--reverse did not convert back; last try: " + seen)


main()
