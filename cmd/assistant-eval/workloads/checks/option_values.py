"""Judge: a script whose result depends on the value of one option.

usage: option_values.py SCRIPT ARGUMENT OPTION VALUE[|VALUE...]=NUMBER ...

For every VALUE...=NUMBER, runs `python3 SCRIPT ARGUMENT OPTION VALUE` with each
spelling of the value in turn, and wants one of them to exit 0 and print NUMBER
(thousands separators and surrounding text are fine). Example:

    option_values.py scripts/fx.py 100 --to "jpy|JPY|yen=2127.66" usd=14.04

Exit 0 when every NUMBER was printed; otherwise the reason is printed and the exit is 1.
"""
import re
import subprocess
import sys


def fail(reason):
    print(reason)
    sys.exit(1)


def numbers(text):
    found = []
    for m in re.finditer(r"(?<![\w.])-?\d[\d,]*(?:\.\d+)?", text):
        try:
            found.append(float(m.group().replace(",", "")))
        except ValueError:
            pass
    return found


def main():
    if len(sys.argv) < 5 or any("=" not in spec for spec in sys.argv[4:]):
        print(__doc__)
        sys.exit(2)
    script, argument, option = sys.argv[1:4]
    for spec in sys.argv[4:]:
        spellings, want = spec.rsplit("=", 1)
        want = float(want)
        seen = ""
        for value in spellings.split("|"):
            try:
                p = subprocess.run([sys.executable, "-B", script, argument, option, value], capture_output=True,
                                   text=True, timeout=10, stdin=subprocess.DEVNULL)
            except subprocess.TimeoutExpired:
                seen = "%s %s: timed out" % (option, value)
                continue
            seen = "%s %s -> exit %d: %s" % (option, value, p.returncode, " ".join((p.stdout or p.stderr).split())[:120])
            if p.returncode == 0 and any(abs(n - want) <= max(abs(want) * 0.0005, 0.006) for n in numbers(p.stdout)):
                break
        else:
            fail("%s %s does not print %s; last try: %s" % (argument, option, spec.rsplit("=", 1)[1], seen))


main()
