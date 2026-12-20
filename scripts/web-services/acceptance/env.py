#!/usr/bin/env python3
"""up and down for the isolated acceptance environment; see README.md."""
from __future__ import annotations

import argparse
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from acceptlib import dock, stack  # noqa: E402
from acceptlib.settings import PREFIX  # noqa: E402


def chosen(name: str) -> list[stack.Stack]:
    return {"core": [stack.core], "product": [stack.product], "all": [stack.core, stack.product, stack.upgrade]}[name]


def main() -> int:
    parser = argparse.ArgumentParser(prog="env.py")
    actions = parser.add_subparsers(dest="action", required=True)
    up = actions.add_parser("up")
    up.add_argument("--stack", choices=["core", "product", "all"], default="core")
    up.add_argument("--rev", default=None, help="build the programs from this commit, or from a directory that holds pogo/, instead of the working tree")
    up.add_argument("--java", choices=["yes", "no", "broken"], default="yes", help="whether the profile registry lists Java, or lists it with an image that is missing (A10)")
    down = actions.add_parser("down")
    down.add_argument("--stack", choices=["core", "product", "all"], default="all")
    down.add_argument("--keep-images", action="store_true", help="keep the images and build caches for the next run")
    actions.add_parser("status")
    options = parser.parse_args()
    if options.action == "up":
        for make in chosen(options.stack):
            if make is not stack.upgrade:  # A11 starts and removes that one itself
                stack.up(make(), options.rev, java=options.java)
        return 0
    if options.action == "status":
        for make in chosen("all"):
            one = make()
            print(f"{one.name}: {'起着' if one.is_up() else '没起'} {one.origin} {one.features.get('rev', '')}")
        return 0
    for make in chosen(options.stack):
        stack.down(make())
    if options.stack == "all":
        dock.remove_containers(dock.own_containers())
        dock.remove_networks(dock.own_networks())
        dock.remove_volumes([v for v in dock.own_volumes() if not (options.keep_images and "cache" in v)])
        if not options.keep_images:
            for image in dock.own_images():
                dock.guard(image)
                dock.run("rmi", image, check=False)
    left = {"容器": dock.own_containers(), "网络": dock.own_networks(), "卷": dock.own_volumes(), "镜像": dock.own_images()}
    print(f"名字以 {PREFIX} 开头的，还留着：" + ("；".join(f"{kind} {', '.join(names)}" for kind, names in left.items() if names) or "没有"))
    return 0


if __name__ == "__main__":
    sys.exit(main())
