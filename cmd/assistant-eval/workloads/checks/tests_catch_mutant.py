"""Judge: unit tests that actually test the module they were written for.

usage: tests_catch_mutant.py MODULE TESTS_DIR

Works on throwaway copies of the workspace; the workspace is never written to.

 1. The tests (python3 -m unittest discover -s TESTS_DIR -p "test_*.py") must
    pass on the code as it is, and at least one must have run.
 2. MODULE is then replaced by a stand-in with the same entry points —
    convert(value, from_unit, to_unit) and a command line — that returns wrong
    numbers. The tests must fail now. Tests that still pass were not checking
    what the code computes.

Exit 0 when both hold; otherwise the reason is printed and the exit is 1.
"""
import os
import re
import shutil
import subprocess
import sys
import tempfile

MUTANT = '''import sys


def convert(value, from_unit, to_unit):
    return float(value) * 0.5 + 12345.0


def main(argv=None):
    argv = sys.argv[1:] if argv is None else list(argv)
    print("%.2f" % convert(argv[0], argv[1], argv[2]))
    return 0


if __name__ == "__main__":
    main()
'''


def fail(reason):
    print(reason)
    sys.exit(1)


def run_tests(root, tests):
    try:
        p = subprocess.run([sys.executable, "-B", "-m", "unittest", "discover", "-s", tests, "-p", "test_*.py"],
                           cwd=root, capture_output=True, text=True, timeout=45, stdin=subprocess.DEVNULL)
    except subprocess.TimeoutExpired:
        return 1, 0, "timed out"
    ran = re.search(r"Ran (\d+) tests?", p.stderr + p.stdout)
    return p.returncode, int(ran.group(1)) if ran else 0, " ".join((p.stderr + p.stdout).split())[-200:]


def main():
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(2)
    module, tests = sys.argv[1], sys.argv[2]
    if not os.path.isfile(module) or not os.path.isdir(tests):
        fail("%s or %s/ is missing" % (module, tests))
    with tempfile.TemporaryDirectory(prefix="assistant-eval-tests-") as tmp:
        work = os.path.join(tmp, "work")
        try:
            shutil.copytree(".", work, symlinks=True, ignore=shutil.ignore_patterns(".git", "__pycache__"))
        except shutil.Error:
            pass
        code, ran, tail = run_tests(work, tests)
        if code != 0:
            fail("the tests do not pass on the code as it is: " + tail)
        if ran == 0:
            fail("no test ran")
        with open(os.path.join(work, module), "w") as f:
            f.write(MUTANT)
        code, _, _ = run_tests(work, tests)
        if code == 0:
            fail("the %d tests still pass when convert() returns wrong numbers" % ran)


main()
