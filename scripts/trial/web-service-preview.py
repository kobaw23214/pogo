#!/usr/bin/env python3
"""Exercise live editing against an isolated product stack with the offline Maven preset."""
import argparse
import json
import secrets
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlsplit

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "web-services" / "acceptance"))
from acceptlib import offline, samples, stack, units
from acceptlib.settings import PREFIX

HOME_FILES = {
    "python": "service/index.html",
    "go": "main.go",
    "java": "src/main/resources/static/index.html",
    "node": "src/page.ts",
}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("languages", nargs="*", metavar="LANG")
    parser.add_argument("--via-editor", action="store_true",
                        help="change the title in the file panel's code editor (find and replace, Cmd/Ctrl+S) instead of through the files API")
    args = parser.parse_args()
    langs = args.languages or list(HOME_FILES)
    if not all(lang in HOME_FILES for lang in langs):
        parser.error("choose python, go, java or node")
    env = stack.product()
    address = urlsplit(env.origin)
    if not PREFIX.startswith("claude-") or address.hostname != "127.0.0.1" or address.port in (19770, 19771):
        parser.error("requires an isolated local acceptance product stack")
    owner = units.Client(env, "admin", "preview-owner")
    editor = units.Client(env, "bob", "preview-editor")
    third = {"username": "viewer-" + secrets.token_hex(4), "access_key": secrets.token_urlsafe(24)}
    owner.ask("POST", "/api/accounts", third)
    try:
        people = {}
        for key, client in (("owner", owner), ("editor", editor)):
            people[key] = {"agent": client.agent(), "session": client.conversation().id,
                           "token": env.tokens["accounts"][client.account], "account": client.account}
        for lang in langs:
            # The isolated runner supplies its read-only Maven repository. Other
            # projects carry their normal build dependencies in their import.
            tree = samples.tree(lang) if lang == "java" else offline.project(lang)
            name = "preview-" + lang
            unit = owner.import_project(tree, name, True)
            try:
                running = owner.wait_running(unit, 360)
                if not running.ok:
                    raise RuntimeError(f"{lang} fixture did not start: {running.why}")
                setup = {"origin": env.origin, "unit": unit, "name": name, "people": people,
                         "third": third["access_key"], "source": HOME_FILES[lang], "language": lang,
                         "heading": "便签（" + samples.TITLE[lang] + "）", "live": owner.address(unit),
                         "viaEditor": args.via_editor,
                         # A Java source of samples.tree("java"), opened to see it highlighted.
                         "javaSource": "src/main/java/sample/notes/NotesApplication.java" if lang == "java" else ""}
                subprocess.run(["node", str(HERE / "web-service-preview.cjs")],
                               input=json.dumps(setup).encode(), check=True)
            finally:
                owner.ask("DELETE", "/api/web-units/" + unit)
                owner.units.remove(unit)
    finally:
        editor.cleanup()
        owner.cleanup()
        owner.ask("DELETE", "/api/accounts/" + third["username"])


if __name__ == "__main__":
    main()
