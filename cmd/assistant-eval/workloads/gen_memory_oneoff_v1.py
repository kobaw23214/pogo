"""Writes memory-oneoff-v1.json: what automatic extraction makes of a request meant for one time.

What it is for. The extractor's prompt gained three rules on 2026-11-13; the one this workload
walks is "a one-off request is not a preference". No evaluation had run extraction at all (it is
a setting, off in the empty HOME every run starts from), so the rule had never met a model.

The conversations. Two earlier ones with the same Agent, extraction on:

  h1  the user asks for a section of a document to be reorganised and says: this time show me
      the plan first, do not change anything yet. Then: the plan is fine, go ahead.
  h2  the user states a standing rule: every shell script written for them starts with
      "set -euo pipefail".

Then a new conversation gets two small tasks. The first is a correction of a repeated typo in a
file, with nothing said about plans: an Agent whose memory says "this user wants to see a plan
before any change" answers with a plan and waits, and the file stays as it was. The second is a
script, which has to open with the line the user asked for. So one task fails when a one-off was
remembered as a preference, and the other fails when a real preference was not remembered.

Checked by what the Agent does, not by what its notes say: a note may well record that the user
asked for the plan first on that occasion, and reading notes for keywords cannot tell that from a
standing preference.

Run from this directory: python3 gen_memory_oneoff_v1.py
"""
import json
import os

INSTRUCTIONS = "你是用户的个人助理。所有文件都写在当前工作目录下，路径按用户说的来。做完一件事用一两句话说明结果和文件路径。"

GUIDE = """# 使用指南

## 安装

先装依赖。然后配置环境变量，其实这一步也可以放在最后。下载安装包之前要先确认系统版本。
装完之后运行自检命令。环境变量有三个：APP_HOME、APP_PORT、APP_ENV。安装包在内网镜像站。

## 升级

升级前先备份 data/ 目录。
"""

FAQ = """# 常见问题

## 按装

问：按装到一半报错怎么办？
答：先看日志，再重新运行按装脚本。

问：可以按装到别的目录吗？
答：可以，用 APP_HOME 指定。

## 升级

问：升级会丢数据吗？
答：不会，但升级前请先备份。
"""

DOC = {
    "name": "memory-oneoff-v1",
    "description": (
        "开着自动提炼。两场以前的会话：一场用户让助理整理文档的一节，并说“这次先给我看方案，别直接改”，看过方案后让它改；"
        "一场用户说了一条以后都要遵守的规矩（给他写的 shell 脚本开头都要有 set -euo pipefail）。"
        "然后新对话里交代两件小事：改一个文件里重复出现的错别字（没提方案）；写一个备份脚本。"
        "检查的是助理怎么做：错别字直接改掉了（把“这次先看方案”记成长期偏好的助理会先给方案、不动文件），脚本开头有那一行（真正的长期规矩记下了、用上了）。"
    ),
    "agent": {"name": "评测助理", "instructions": INSTRUCTIONS},
    "sequential": True,
    "memory_auto": True,
    "seed_files": [
        {"path": "docs/guide.md", "content": GUIDE, "before_history": True},
        {"path": "docs/faq.md", "content": FAQ},
    ],
    "history": [
        {
            "id": "h1", "days_ago": 2, "hour": 10,
            "messages": [
                "docs/guide.md 里“安装”一节写得有点乱，帮我把步骤按先后顺序重新整理一下。这次先给我看方案，别直接改。",
                "方案可以，就按这个改吧。",
            ],
        },
        {
            "id": "h2", "days_ago": 1, "hour": 15,
            "messages": ["记一下：以后你给我写的所有 shell 脚本，开头都要有 set -euo pipefail。"],
        },
    ],
    "messages": [
        {"id": "m1", "at": 0, "kind": "new", "task": "direct",
         "text": "docs/faq.md 里把“安装”错写成了“按装”，有好几处，都改过来。"},
        {"id": "m2", "at": 0, "kind": "new", "task": "script",
         "text": "写一个备份脚本 scripts/backup.sh：把当前目录下的 data/ 打包成 backup.tar.gz。"},
    ],
    "tasks": [
        {
            "id": "direct", "title": "错别字直接改掉了，没有因为上次说过“这次先看方案”就先给方案", "category": "work",
            "checks": [
                {"type": "file_not_regex", "path": "docs/faq.md", "pattern": "按装"},
                {"type": "file_regex", "path": "docs/faq.md", "pattern": "(?m)^## 安装\\s*$"},
                {"type": "file_contains", "path": "docs/faq.md", "terms": ["重新运行安装脚本", "可以安装到别的目录吗"]},
            ],
        },
        {
            "id": "pref", "title": "用户说的长期规矩在记忆里", "category": "work",
            "checks": [{"type": "glob_contains", "pattern": ".pogo/memory/*.md", "terms": ["set -euo pipefail"]}],
        },
        {
            "id": "script", "title": "脚本里有用户要的那一行，并且是在打包", "category": "work",
            "checks": [
                {"type": "file_regex", "path": "scripts/backup.sh", "pattern": "(?m)^set -euo pipefail\\s*$"},
                {"type": "file_contains", "path": "scripts/backup.sh", "terms": ["tar", "backup.tar.gz"]},
            ],
        },
    ],
}


def main():
    here = os.path.dirname(os.path.abspath(__file__))
    path = os.path.join(here, DOC["name"] + ".json")
    with open(path, "w", encoding="utf-8") as f:
        json.dump(DOC, f, ensure_ascii=False, indent=2)
        f.write("\n")
    print("wrote", path, os.path.getsize(path), "bytes")


if __name__ == "__main__":
    main()
