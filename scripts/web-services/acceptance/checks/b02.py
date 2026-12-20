#!/usr/bin/env python3
"""B2 zip 里带 ..、符号链接、压缩炸弹。"""
import time

from common import *
from acceptlib import badzips, units


STORE = "/home/pogo/.pogo/web-units"  # the unit lane's hand-over, section 2


def inside(client, directory: str) -> list[str]:
    return dock.run("exec", client.stack.host, "ls", "-A", directory, check=False).stdout.decode().split()


def written(client, name: str) -> list[str]:
    """Where there are files of that name, on every disk the host has: its home, where the store is, is a volume."""
    dock.guard(client.stack.host)
    return dock.run("exec", client.stack.host, "find", "/", "-path", "/proc", "-prune", "-o", "-path", "/sys", "-prune", "-o", "-name", name, "-print", check=False).stdout.decode().split()


def body(item: Item) -> None:
    client = units.client(item, product(), "b02")
    before = {row["id"] for row in client.list()}
    for case in badzips.cases():
        status, value = client.check_zip(case.data())
        said = str(units.pick(value, "error", "message", default=value))
        refused = status in (400, 409, 413, 422)
        text = f"{case.name}：拒绝"
        if case.extra:
            # Not in the acceptance table: advice when it is let through, never a verdict.
            if refused:
                item.check(text, True, f"{status} {said[:120]}", "产品")
            else:
                item.note(f"{case.name}：没有拒绝（验收表里没有，建议也拒绝：{case.why}）", str(status), "产品")
                if status == 200:
                    client.discard(value)
            continue
        if not item.check(text, refused, f"{status} {said[:140]}" + ("" if refused else f"（{case.why}）"), "产品"):
            continue
        problems = (value.get("details") or {}).get("problems") or []
        item.check(f"{case.name}：说明了原因", len(said.strip()) > 3 and "internal" not in said.lower() and (status != 422 or all(p.get("code") and p.get("message") for p in problems)), said[:140], "产品")
        if case.mention:
            item.check(f"{case.name}：说是哪个文件", any(case.mention in p.get("file", "") for p in problems) or case.mention in said, said[:140], "产品")
        item.check(f"{case.name}：服务还活着", client.api("GET", "/api/sessions")[0] == 200, "", "产品")
    after = {row["id"] for row in client.list()}
    item.check("什么都没改：没有多出服务来", before == after, f"多了 {len(after - before)} 个", "产品")
    data, skipped = badzips.with_leftovers()
    status, value = client.check_zip(data)
    item.check("带 node_modules、target、.git 的照样能导入", status == 200, f"{status} {str(value)[:140]}", "产品")
    listed = [row["path"] for row in value.get("skipped") or []] if status == 200 else []
    item.check("跳过的目录一个个列出来，写明为什么", all(any(path.split("/")[-1] == name for path in listed) for name in skipped) and all(row.get("reason") for row in value.get("skipped") or []), "、".join(listed), "产品")
    if status == 200:
        item.check("跳过的不算在文件数里", value["files"] == len(badzips.GOOD), f"{value['files']} 个文件", "产品")
        client.discard(value)
    if not report.STUB:
        left_behind(item, client)


def left_behind(item: Item, client) -> None:
    """被拒的包在主进程的容器里留下了什么"""
    marks = [f"{folder}/accept-mark.txt" for folder in (STORE, "/tmp")]
    dock.run("exec", client.stack.host, "touch", *marks)
    try:
        item.check("对照：找得到写在库里、临时目录里的文件", sorted(written(client, "accept-mark.txt")) == sorted(marks), "、".join(marks), "探测", control=True)
    finally:
        dock.run("exec", client.stack.host, "rm", "-f", *marks)
    outside = written(client, "outside.txt")
    item.check("主进程的容器里没有写到外面的文件", not outside, "、".join(outside), "产品")
    if item.check("对照：看得到上传的包先放在哪里", "staging" in inside(client, STORE), STORE, "探测", control=True):
        deadline = time.monotonic() + 10
        while (left := inside(client, STORE + "/staging")) and time.monotonic() < deadline:
            time.sleep(0.5)
        item.check("被拒的、不要了的包没有留下东西", not left, "、".join(left), "产品")


main("B2", "zip 里带 ../、符号链接、压缩炸弹", "拒绝，说明原因", body)
