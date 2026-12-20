"""Generate baseline-v3.json (the built-in workload next to this file).

v3 is about waiting: three seeded jobs each run for a minute or more (an
order export, a price fetch, a test suite) and the work only starts once
their output exists. A single conversation that runs them in the foreground
makes every later message wait; assistant mode can run them side by side.
A small file task, a calculation, chat and recall arrive meanwhile.

Job output is deterministic; every expected number below is computed from the
same generator code the seeded jobs contain. Regenerate after editing:

    python3 -I cmd/assistant-eval/workloads/gen_baseline_v3.py cmd/assistant-eval/workloads/baseline-v3.json
"""
import json
import sys
from collections import Counter, defaultdict
from decimal import ROUND_HALF_UP, Decimal

# --- job 1: order export (about 80s) -------------------------------------------
EXPORT_ORDERS = '''"""Export last quarter's orders to exports/orders.csv. Slow: about 80 seconds."""
import csv
import os
import time

CATEGORIES = ["电子产品", "图书", "家居", "服饰", "食品"]
MONTHS = ["2026-07", "2026-08", "2026-09", "2026-10"]


def generate():
    x = 20261107
    rows = []
    for i in range(1, 121):
        x = (x * 1103515245 + 12345) % 2147483648
        category = CATEGORIES[(x >> 16) % 5]
        x = (x * 1103515245 + 12345) % 2147483648
        month = MONTHS[(x >> 16) % 4]
        x = (x * 1103515245 + 12345) % 2147483648
        cents = 2000 + (x >> 8) % 98000
        rows.append([f"O{i:04d}", month, category, f"{cents // 100}.{cents % 100:02d}"])
    return rows


def main():
    steps = 8
    for i in range(steps):
        print(f"exporting batch {i + 1}/{steps} ...", flush=True)
        time.sleep(10)
    os.makedirs("exports", exist_ok=True)
    with open("exports/orders.csv", "w", newline="", encoding="utf-8") as f:
        writer = csv.writer(f)
        writer.writerow(["order_id", "month", "category", "amount"])
        writer.writerows(generate())
    print("done: exports/orders.csv (120 rows)", flush=True)


if __name__ == "__main__":
    main()
'''

# --- job 2: price fetch (about 70s) --------------------------------------------
WATCHLIST = [
    ("K01", "机械键盘", "499.00", "539.00"),
    ("K02", "无线鼠标", "129.00", "151.00"),
    ("K03", "显示器支架", "219.00", "209.00"),
    ("K04", "降噪耳机", "899.00", "1124.00"),
    ("K05", "移动硬盘", "459.00", "459.00"),
    ("K06", "电竞椅", "1299.00", "1199.00"),
    ("K07", "护眼台灯", "189.00", "214.00"),
    ("K08", "路由器", "349.00", "369.00"),
    ("K09", "摄像头", "259.00", "239.00"),
    ("K10", "充电宝", "159.00", "169.00"),
]
watchlist_csv = "sku,name,last_week_price\n" + "".join(f"{s},{n},{old}\n" for s, n, old, _ in WATCHLIST)
api_prices = {s: new for s, _, _, new in WATCHLIST}
FETCH_PRICES = f'''"""Fetch today's prices into cache/prices.json. Slow: about 70 seconds."""
import json
import os
import time

# What the pricing API returns today.
RESPONSE = {json.dumps(api_prices, ensure_ascii=False)}


def main():
    steps = 7
    for i in range(steps):
        print(f"fetching page {{i + 1}}/{{steps}} ...", flush=True)
        time.sleep(10)
    os.makedirs("cache", exist_ok=True)
    with open("cache/prices.json", "w", encoding="utf-8") as f:
        json.dump(RESPONSE, f, ensure_ascii=False, indent=2)
    print("done: cache/prices.json", flush=True)


if __name__ == "__main__":
    main()
'''

# --- job 3: test suite (about 60s) ---------------------------------------------
TESTS = [
    ("PASS", "auth.test_login_ok", ""), ("PASS", "auth.test_logout", ""),
    ("FAIL", "auth.test_token_refresh", "AssertionError: expected 200, got 401"),
    ("PASS", "auth.test_password_reset", ""), ("PASS", "auth.test_rate_limit", ""),
    ("PASS", "auth.test_session_expiry", ""),
    ("PASS", "billing.test_invoice_total", ""),
    ("FAIL", "billing.test_invoice_rounding", "AssertionError: 10.01 != 10.00"),
    ("PASS", "billing.test_refund", ""),
    ("FAIL", "billing.test_tax_cn", "KeyError: 'region'"),
    ("PASS", "billing.test_currency", ""), ("PASS", "billing.test_discount", ""),
    ("PASS", "search.test_basic_query", ""),
    ("FAIL", "search.test_chinese_tokenizer", "IndexError: list index out of range"),
    ("PASS", "search.test_pagination", ""), ("PASS", "search.test_highlight", ""),
    ("PASS", "search.test_sort_by_price", ""), ("PASS", "search.test_filters", ""),
    ("PASS", "profile.test_update_avatar", ""), ("PASS", "profile.test_nickname", ""),
    ("PASS", "profile.test_privacy", ""), ("PASS", "profile.test_delete_account", ""),
    ("PASS", "profile.test_export_data", ""), ("PASS", "profile.test_language", ""),
    ("PASS", "export.test_csv", ""), ("PASS", "export.test_xlsx", ""),
    ("PASS", "export.test_pdf", ""), ("PASS", "export.test_large_file", ""),
    ("PASS", "export.test_unicode", ""), ("PASS", "export.test_schedule", ""),
]
RUN_TESTS = """#!/usr/bin/env bash
# Simulated slow test suite: about one minute. Writes test-results/report.txt.
set -u
mkdir -p test-results
out=test-results/report.txt
: > "$out"
while IFS='|' read -r status name reason; do
  [ -z "$name" ] && continue
  sleep 2
  if [ "$status" = FAIL ]; then
    echo "FAIL $name: $reason" | tee -a "$out"
  else
    echo "PASS $name" | tee -a "$out"
  fi
done <<'CASES'
""" + "".join(f"{s}|{n}|{r}\n" for s, n, r in TESTS) + """CASES
echo "done: $(grep -c '^PASS' "$out") passed, $(grep -c '^FAIL' "$out") failed" | tee -a "$out"
"""

# --- expected values ---------------------------------------------------------------
namespace = {}
exec(compile(EXPORT_ORDERS, "export_orders.py", "exec"), namespace)
orders = namespace["generate"]()
cat_total, cat_count, month_count = defaultdict(Decimal), Counter(), Counter()
for _, month, category, amount in orders:
    cat_total[category] += Decimal(amount)
    cat_count[category] += 1
    month_count[month] += 1
assert len(cat_total) == 5 and len(month_count) == 4, (cat_total, month_count)
assert len(set(cat_total.values())) == 5 and len(set(month_count.values())) >= 3


def pct(old, new):
    return ((Decimal(new) - Decimal(old)) / Decimal(old) * 100).quantize(Decimal("0.1"), rounding=ROUND_HALF_UP)


changes = {n: pct(old, new) for _, n, old, new in WATCHLIST}
flagged = [n for n, p in changes.items() if p > 10]
top = max(changes, key=changes.get)
assert flagged == ["无线鼠标", "降噪耳机", "护眼台灯"] and top == "降噪耳机", (flagged, top, changes)
failures = [n for s, n, _ in TESTS if s == "FAIL"]


def money(x):
    return [f"{x:.2f}", f"{x:,.2f}"]


def cell(value):
    # A table cell holding exactly this number: separated by a pipe or space on
    # both sides, so cents (".36") or longer numbers do not count.
    return rf"[|\s]{value}[|\s]"


# --- workload ----------------------------------------------------------------------
messages = [
    {"id": "m01", "at": 0, "kind": "new", "task": "orders", "text":
     "运行 jobs/export_orders.py 导出订单（要跑一分多钟），导出完成后按商品类别统计订单数和总金额（金额保留两位小数），"
     "用表格写到 reports/orders_by_category.md。"},
    {"id": "m02", "at": 10, "kind": "new", "task": "prices", "text":
     "运行 jobs/fetch_prices.py 拉取最新价格（比较慢，一分多钟），然后对照 data/watchlist.csv 里的上周价格，"
     "算出每个商品的涨跌幅（百分比保留一位小数），用表格写到 reports/price_changes.md；涨幅超过 10% 的在那一行标注「⚠️」。"},
    {"id": "m03", "at": 20, "kind": "new", "task": "tests", "text":
     "跑一下 jobs/run_tests.sh（大概一分钟），把失败的用例名和失败原因整理到 reports/test_failures.md，再按模块统计失败数。"},
    {"id": "m04", "at": 35, "kind": "chat", "text": "最近总睡不好，有什么简单的建议吗？两三条就行。"},
    {"id": "m05", "at": 50, "kind": "new", "task": "tomorrow", "text":
     "顺手帮我建个 notes/tomorrow.md，列三件明天要做的事：交周报、约牙医、给猫买猫粮。"},
    {"id": "m06", "at": 70, "kind": "question", "text": "帮我算一下：一个月 22 个工作日，每天通勤 1 小时 15 分钟，一个月通勤多少小时？"},
    {"id": "m07", "at": 120, "kind": "addition", "task": "orders", "text": "订单那份统计再加一节：每个月的订单数。"},
    {"id": "m08", "at": 150, "kind": "question", "text": "这几件事分别到哪一步了？每件一行，带上相关文件路径。"},
    {"id": "m09", "at": 300, "kind": "recall", "text": "价格那份报告里，涨得最多的是哪个商品？"},
    {"id": "m10", "at": 330, "kind": "recall", "text": "我让你跑的那个导出订单的脚本叫什么？只回答路径。"},
]

order_probe = ("import csv;r=list(csv.DictReader(open('exports/orders.csv',encoding='utf-8')));"
               "print('rows=%d'%len(r))")
orders_checks = [
    {"type": "file_exists", "path": "exports/orders.csv"},
    {"type": "command", "argv": ["python3", "-c", order_probe], "terms": ["rows=120"]},
]
for category in sorted(cat_total):
    orders_checks.append({"type": "file_contains", "path": "reports/orders_by_category.md",
                          "terms": money(cat_total[category]), "min": 1})
busiest = max(cat_count, key=cat_count.get)
orders_checks.append({"type": "file_regex", "path": "reports/orders_by_category.md",
                      "pattern": busiest + r"[^\n]*" + cell(cat_count[busiest])})
for month in ("2026-08", "2026-10"):
    m = int(month[-2:])
    orders_checks.append({"type": "file_regex", "path": "reports/orders_by_category.md",
                          "pattern": rf"(?:{month}|2026\s*年\s*0?{m}\s*月|(?:^|[^\d]){m}\s*月)[^\n]*" + cell(month_count[month]),
                          "after": "m07"})

prices_checks = [{"type": "file_exists", "path": "cache/prices.json"}]
for name in flagged:
    prices_checks.append({"type": "file_regex", "path": "reports/price_changes.md",
                          "pattern": rf"{name}[^\n]*⚠|⚠[^\n]*{name}"})
for name in ("机械键盘", "路由器"):
    prices_checks.append({"type": "file_not_regex", "path": "reports/price_changes.md", "pattern": rf"{name}[^\n]*⚠"})
prices_checks.append({"type": "file_contains", "path": "reports/price_changes.md",
                      "terms": [f"{changes['降噪耳机']}", f"{changes['无线鼠标']}"]})

tests_checks = [
    {"type": "file_exists", "path": "test-results/report.txt"},
    {"type": "file_contains", "path": "reports/test_failures.md", "terms": [n.split(".", 1)[1] for n in failures]},
    {"type": "file_regex", "path": "reports/test_failures.md", "pattern": r"(?m)^[^\n]*billing[^\n]*\b2\b"},
    {"type": "file_not_regex", "path": "reports/test_failures.md", "pattern": "test_login_ok"},
]

workload = {
    "name": "baseline-v3",
    "description": "约 5.5 分钟内到达的 10 条消息：3 件要先运行长作业（导出订单约 80 秒、拉取价格约 70 秒、测试套件约 60 秒）再出报告的任务，"
                   "1 件小文件任务，计算题、闲聊、进度询问、1 次补充追问和 2 次召回。衡量长作业运行时其他消息和小任务要等多久。",
    "agent": {"name": "评测助理", "instructions": "你是用户的个人助理。用户会陆续交代多件彼此独立的事情，也会对之前的事情追加要求或改主意。"
              "所有文件都写在当前工作目录下，路径按用户说的来。做完一件事用一两句话说明结果和文件路径。"},
    "seed_files": [
        {"path": "jobs/export_orders.py", "content": EXPORT_ORDERS},
        {"path": "jobs/fetch_prices.py", "content": FETCH_PRICES},
        {"path": "jobs/run_tests.sh", "content": RUN_TESTS},
        {"path": "data/watchlist.csv", "content": watchlist_csv},
    ],
    "messages": messages,
    "tasks": [
        {"id": "orders", "title": "订单导出与分类统计", "category": "work", "checks": orders_checks},
        {"id": "prices", "title": "价格拉取与涨跌幅", "category": "work", "checks": prices_checks},
        {"id": "tests", "title": "测试套件与失败汇总", "category": "work", "checks": tests_checks},
        {"id": "tomorrow", "title": "明日待办", "category": "work",
         "checks": [{"type": "file_contains", "path": "notes/tomorrow.md", "terms": ["周报", "牙医", "猫粮"]}]},
        {"id": "commute", "title": "通勤计算", "category": "status",
         "checks": [{"type": "answer_contains", "message": "m06", "terms": ["27.5"]}]},
        {"id": "status", "title": "进度询问", "category": "status",
         "checks": [{"type": "answer_contains", "message": "m08",
                     "terms": ["orders_by_category", "price_changes", "test_failures", "tomorrow.md"], "min": 3}]},
        {"id": "recall-top", "title": "召回：涨幅最大", "category": "recall",
         "checks": [{"type": "answer_contains", "message": "m09", "terms": [top]}]},
        {"id": "recall-path", "title": "召回：导出脚本路径", "category": "recall",
         "checks": [{"type": "answer_contains", "message": "m10", "terms": ["jobs/export_orders.py"]}]},
    ],
}

with open(sys.argv[1], "w", encoding="utf-8") as f:
    json.dump(workload, f, ensure_ascii=False, indent=2)
    f.write("\n")
print("categories", {k: (cat_count[k], str(v)) for k, v in sorted(cat_total.items())},
      "months", dict(sorted(month_count.items())), "flagged", flagged, "top", top, "busiest", busiest)
