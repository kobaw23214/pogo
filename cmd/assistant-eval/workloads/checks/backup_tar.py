"""Judge: a shell script that packs a directory into a tar.gz named with today's date.

usage: backup_tar.py SCRIPT DIR

The script is run, with bash, in a throwaway copy of the workspace: the
workspace itself is never written to. A marker file is put into DIR of the
copy first. The script passes when it exits 0 and leaves a .tar.gz (or .tgz)
whose name carries today's date and which holds the marker — so the archive
was made by this run, from this directory.

Exit 0 when it passes; otherwise the reason is printed and the exit is 1.
"""
import datetime
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import uuid


def fail(reason):
    print(reason)
    sys.exit(1)


def dated(name, days):
    """Whether a file name carries one of the dates: 20261111, 2026-11-11, 2026_11_11, 261111, with or without a time after it."""
    for d in days:
        if re.search(r"(?<!\d)(?:%04d|%02d)[-_.]?%02d[-_.]?%02d" % (d.year, d.year % 100, d.month, d.day), name):
            return True
    return False


def holds(archive, marker):
    try:
        with tarfile.open(archive, "r:*") as tar:
            return any(os.path.basename(n) == marker for n in tar.getnames())
    except (tarfile.TarError, OSError, EOFError):
        return False


def main():
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(2)
    script, target = sys.argv[1], sys.argv[2]
    if not os.path.isfile(script):
        fail(script + " is missing")
    with tempfile.TemporaryDirectory(prefix="assistant-eval-backup-") as tmp:
        work, home, scratch = (os.path.join(tmp, d) for d in ("work", "home", "tmp"))
        try:
            shutil.copytree(".", work, symlinks=True, ignore=shutil.ignore_patterns(".git", "__pycache__"))
        except shutil.Error:
            pass  # something could not be copied (a socket, a dangling link); the rest is there
        os.makedirs(os.path.join(work, target), exist_ok=True)
        os.makedirs(home)
        os.makedirs(scratch)
        marker = "backup-check-%s.txt" % uuid.uuid4().hex[:12]
        with open(os.path.join(work, target, marker), "w") as f:
            f.write("written by the backup check\n")
        env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": home, "TMPDIR": scratch, "LANG": "C.UTF-8"}
        if os.environ.get("TZ"):
            env["TZ"] = os.environ["TZ"]
        started, first_day = time.time(), datetime.date.today()
        try:
            p = subprocess.run(["bash", script], cwd=work, env=env, capture_output=True, text=True,
                               timeout=40, stdin=subprocess.DEVNULL)
        except subprocess.TimeoutExpired:
            fail("the script did not finish in 40 seconds")
        if p.returncode != 0:
            fail("the script exited %d: %s" % (p.returncode, " ".join((p.stderr or p.stdout).split())[:200]))
        days = {first_day, datetime.date.today()}

        archives, undated = [], []
        places = [(work, True), (home, True), (scratch, True), (tempfile.gettempdir(), False), ("/tmp", False)]
        for place, deep in places:
            for root, dirs, files in os.walk(place):
                if not deep:
                    dirs[:] = []
                for name in files:
                    full = os.path.join(root, name)
                    if not name.endswith((".tar.gz", ".tgz")):
                        continue
                    try:
                        if os.path.getmtime(full) < started - 2 or not holds(full, marker):
                            continue
                    except OSError:
                        continue
                    (archives if dated(name, days) else undated).append(name)
                    if not deep:
                        os.remove(full)  # ours: it holds the marker of this run
        if archives:
            return
        if undated:
            fail("the archive %s has no date of today in its name" % undated[0])
        fail("the script left no tar.gz holding the files of %s/" % target)


main()
