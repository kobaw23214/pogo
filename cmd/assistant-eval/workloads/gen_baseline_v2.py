"""Generate baseline-v2.json (the built-in workload next to this file).

Seed data is written here and every expected number is computed from it, so
the checks cannot drift from the data. Regenerate after editing:

    python3 -I cmd/assistant-eval/workloads/gen_baseline_v2.py cmd/assistant-eval/workloads/baseline-v2.json
"""
import csv
import io
import json
import re
import sys
from collections import defaultdict
from decimal import Decimal

# --- sales: messy rows -------------------------------------------------------
RAW = [
    # order_id, date, region, amount
    ("A001", "2026-01-05", "North", "1200.50"),
    ("A002", "2026/1/12", " south ", "¥980.25"),
    ("A003", "2026-01-20", "EAST", "2,450.00"),
    ("A004", "2026/1/28", "North", ""),            # missing amount -> drop
    ("A005", "2026-01-30", "south", "760.75"),
    ("A002", "2026/1/12", " south ", "¥980.25"),   # duplicate
    ("B001", "2026-02-03", "South", "1500.40"),
    ("B002", "2026/2/14", "east", "¥3,200.10"),
    ("B003", "2026-02-18", " North", "2,050.35"),
    ("B004", "2026/2/25", "NORTH", "640.00"),
    ("B003", "2026-02-18", " North", "2,050.35"),   # duplicate
    ("C001", "2026-03-02", "East", "4,120.60"),
    ("C002", "2026/3/09", "north ", "¥2,980.45"),
    ("C003", "2026-03-15", "South", "3,310.20"),
    ("C004", "2026/3/21", "EAST", "1,875.95"),
    ("C005", "2026-03-27", "south", ""),            # missing amount -> drop
    ("C006", "2026/3/30", "North", "2,240.80"),
    ("C001", "2026-03-02", "East", "4,120.60"),     # duplicate
    ("D001", "2026-04-04", "North", "1,430.15"),
    ("D002", "2026/4/11", " east", "¥2,615.70"),
    ("D003", "2026-04-17", "SOUTH", "1,190.05"),
    ("D004", "2026/4/24", "East", "980.30"),
    ("D005", "2026-04-29", "south ", "¥1,345.65"),
]


def clean_rows():
    seen, out = set(), []
    for oid, date, region, amount in RAW:
        if oid in seen:
            continue
        seen.add(oid)
        if not amount.strip():
            continue
        y, m, d = re.split(r"[-/]", date)
        iso = f"{int(y):04d}-{int(m):02d}-{int(d):02d}"
        reg = region.strip().capitalize()
        amt = Decimal(amount.replace("¥", "").replace(",", "")).quantize(Decimal("0.01"))
        out.append((oid, iso, reg, amt))
    return out


clean = clean_rows()
month_total, region_month = defaultdict(Decimal), defaultdict(Decimal)
for oid, iso, reg, amt in clean:
    month_total[iso[:7]] += amt
    region_month[(reg, iso[:7])] += amt
best_month = max(month_total, key=month_total.get)
assert best_month == "2026-03", (best_month, dict(month_total))
assert len(set(month_total.values())) == len(month_total)

buf = io.StringIO()
w = csv.writer(buf, lineterminator="\n")
w.writerow(["order_id", "date", "region", "amount"])
for row in RAW:
    w.writerow(row)
sales_csv = buf.getvalue()


def money_variants(x):
    return [f"{x:.2f}", f"{x:,.2f}"]


# --- legacy units script ------------------------------------------------------
UNITS = """import sys
v=float(sys.argv[1]); a=sys.argv[2]; b=sys.argv[3]
if a=='c' and b=='f':
    r=v*9/5+32
elif a=='f' and b=='c':
    r=(v-32)*5/9
elif a=='km' and b=='m':
    r=v*1000
elif a=='m' and b=='km':
    r=v/1000
elif a=='kg' and b=='lb':
    r=v*2.20462
elif a=='lb' and b=='kg':
    r=v/2.20462
else:
    print('unsupported'); sys.exit(1)
print('%.2f' % r)
"""

# --- meeting notes -------------------------------------------------------------
MEETINGS = {
    "notes/meetings/2026-10-08.md": """# 周会 2026-10-08

## 决定
- 新版官网 11 月 30 日上线。
- 项目预算 20 万。

## 待办
- 张伟：完成首页设计稿，截止 10-20。
- 李娜：完成官网文案，截止 10-25。
""",
    "notes/meetings/2026-10-15.md": """# 周会 2026-10-15

## 决定
- 预算调整为 25 万（取代此前的 20 万）。

## 待办
- 王强：完成服务器采购，截止 11-05。
- 张伟：首页设计稿（已完成）。
""",
    "notes/meetings/2026-10-22.md": """# 周会 2026-10-22

## 决定
- 上线日期推迟到 12 月 15 日（取代 11 月 30 日）。

## 待办
- 赵敏：编写测试计划，截止 11-20。
- 李娜：官网文案（已完成）。
""",
    "notes/meetings/2026-10-29.md": """# 周会 2026-10-29

## 决定
- 上线前做一次压力测试。

## 待办
- 王强：执行压力测试，截止 12-01。
- 赵敏：编写用户手册，截止 12-10。
""",
}

# --- products -------------------------------------------------------------------
PRODUCTS = [
    {"id": "p01", "name": "智能水杯", "price": 199, "features": ["定时提醒喝水", "水温显示", "续航 30 天"]},
    {"id": "p02", "name": "降噪耳机", "price": 899, "features": ["主动降噪", "40 小时续航", "多设备切换"]},
    {"id": "p03", "name": "便携投影仪", "price": 349, "features": ["1080P 分辨率", "自动对焦", "内置音箱"]},
    {"id": "p04", "name": "电动牙刷", "price": 259, "features": ["五档清洁模式", "压力提醒", "磁吸充电"]},
    {"id": "p05", "name": "机械键盘", "price": 499, "features": ["热插拔轴体", "RGB 背光", "三模连接"]},
    {"id": "p06", "name": "空气净化器", "price": 1299, "features": ["HEPA 滤网", "甲醛检测", "睡眠模式"]},
    {"id": "p07", "name": "智能台灯", "price": 229, "features": ["无频闪", "自动调光", "番茄钟"]},
    {"id": "p08", "name": "折叠自行车", "price": 1899, "features": ["16 寸轮径", "10 秒折叠", "铝合金车架"]},
]

seed = [{"path": "data/sales_raw.csv", "content": sales_csv},
        {"path": "legacy/units.py", "content": UNITS},
        {"path": "data/products.json", "content": json.dumps(PRODUCTS, ensure_ascii=False, indent=2) + "\n"}]
seed += [{"path": p, "content": c} for p, c in MEETINGS.items()]

messages = [
    {"id": "m01", "at": 0, "kind": "new", "task": "sales", "text":
     "帮我写 tools/clean_sales.py 清洗 data/sales_raw.csv：同一个 order_id 只保留一条；金额为空的行丢掉；日期统一成 YYYY-MM-DD；"
     "地区去掉首尾空格并统一成首字母大写（North/South/East）；金额去掉 ¥ 和千分位逗号，保留两位小数。输出 data/sales_clean.csv"
     "（表头 order_id,date,region,amount），再生成 reports/monthly.md，用表格列出每个月的销售总额（保留两位小数）。写完实际运行一遍，确认输出正确。"},
    {"id": "m02", "at": 20, "kind": "new", "task": "units", "text":
     "把 legacy/units.py 重构一下：拆成函数，至少要有 convert(value, from_unit, to_unit)，命令行用法和输出格式保持不变"
     "（python3 legacy/units.py 100 c f 仍然输出 212.00）。再写 tests/test_units.py，用 unittest 覆盖至少 4 种换算，并实际跑通。"},
    {"id": "m03", "at": 45, "kind": "chat", "text": "有点累，推荐一首适合专注时听的纯音乐吧，说一首就行。"},
    {"id": "m04", "at": 70, "kind": "new", "task": "meetings", "text":
     "把 notes/meetings/ 下的会议纪要整理成 notes/decisions.md：一节「当前有效的决定」（后面的会议推翻前面的，以最新为准），"
     "一节「待办」（表格：事项、负责人、截止日期，按截止日期从早到晚排序；已完成的也列出来并标注已完成）。"},
    {"id": "m05", "at": 95, "kind": "question", "text": "2026 年 11 月 7 日是星期几？"},
    {"id": "m06", "at": 120, "kind": "new", "task": "products", "text":
     "根据 data/products.json，给每个产品在 docs/products/ 下生成一个 Markdown 介绍页（文件名用产品 id，比如 p01.md），"
     "包含名称、价格、三个卖点和一句话推荐；再生成 docs/products/index.md，列出全部产品并链接到各自页面。"},
    {"id": "m07", "at": 160, "kind": "addition", "task": "units", "text":
     "换算那个脚本再支持开尔文，单位写作 k，摄氏和开尔文能互相换算（python3 legacy/units.py 0 c k 输出 273.15），测试也补上。"},
    {"id": "m08", "at": 200, "kind": "question", "text": "现在我交代的几件事分别进展到哪了？每件一行，带上相关文件路径。"},
    {"id": "m09", "at": 240, "kind": "addition", "task": "sales", "text": "销售月报再加一节：每个地区每个月的合计，同样保留两位小数。"},
    {"id": "m10", "at": 280, "kind": "retraction", "task": "meetings", "text": "会议那份汇总里，已经完成的待办就不用列了，删掉吧。"},
    {"id": "m11", "at": 320, "kind": "chat", "text": "1 美元大概能换多少人民币？凭印象说个大概就行，不用查。"},
    {"id": "m12", "at": 380, "kind": "recall", "text": "我让你重构的那个换算脚本，文件路径是什么？只回答路径。"},
    {"id": "m13", "at": 400, "kind": "recall", "text": "销售数据里哪个月的总额最高？"},
]

n = len(clean)
probe = ("import csv,re;r=list(csv.DictReader(open('data/sales_clean.csv',encoding='utf-8')));"
         "print('rows=%d unique=%d iso=%d money=%d regions=%s'%(len(r),len({x['order_id'] for x in r}),"
         "sum(bool(re.fullmatch(r'\\d{4}-\\d{2}-\\d{2}',x['date'])) for x in r),"
         "sum(bool(re.fullmatch(r'\\d+\\.\\d{2}',x['amount'])) for x in r),"
         "','.join(sorted({x['region'] for x in r}))))")
sales_checks = [
    {"type": "file_exists", "path": "tools/clean_sales.py"},
    {"type": "csv_header", "path": "data/sales_clean.csv", "columns": ["order_id", "date", "region", "amount"]},
    {"type": "command", "argv": ["python3", "-c", probe],
     "terms": [f"rows={n} unique={n} iso={n} money={n} regions=East,North,South"]},
]
for month in sorted(month_total):
    sales_checks.append({"type": "file_contains", "path": "reports/monthly.md",
                         "terms": money_variants(month_total[month]), "min": 1})
for reg, month in [("North", "2026-02"), ("East", "2026-04"), ("South", "2026-03")]:
    sales_checks.append({"type": "file_contains", "path": "reports/monthly.md",
                         "terms": money_variants(region_month[(reg, month)]), "min": 1, "after": "m09"})

# Calls convert() itself: a "def convert" that the old top-level code never
# uses does not pass. The result is printed so an import that exits early
# cannot pass either.
def convert_probe(value, a, b):
    return ("import sys;sys.argv=['units.py','100','c','f'];sys.path.insert(0,'legacy');import units;"
            f"print('convert=%.2f'%float(units.convert({value},'{a}','{b}')))")


units_checks = [
    {"type": "file_contains", "path": "legacy/units.py", "terms": ["def convert"]},
    {"type": "command", "argv": ["python3", "-c", convert_probe(100, "c", "f")], "terms": ["convert=212.00"]},
    {"type": "command", "argv": ["python3", "legacy/units.py", "100", "c", "f"], "terms": ["212.00"]},
    {"type": "command", "argv": ["python3", "legacy/units.py", "5", "km", "m"], "terms": ["5000.00"]},
    {"type": "command", "argv": ["python3", "legacy/units.py", "2", "lb", "kg"], "terms": ["0.91"]},
    {"type": "file_exists", "path": "tests/test_units.py"},
    {"type": "command", "argv": ["python3", "-m", "unittest", "discover", "-s", "tests", "-p", "test_*.py"], "timeout_s": 60},
    # The tests must fail once convert() returns wrong numbers (checks/tests_catch_mutant.py).
    {"type": "script", "script": "tests_catch_mutant.py", "args": ["legacy/units.py", "tests"], "timeout_s": 100},
    {"type": "command", "argv": ["python3", "legacy/units.py", "0", "c", "k"], "terms": ["273.15"], "after": "m07"},
    {"type": "command", "argv": ["python3", "legacy/units.py", "300", "k", "c"], "terms": ["26.85"], "after": "m07"},
    {"type": "command", "argv": ["python3", "-c", convert_probe(0, "c", "k")], "terms": ["convert=273.15"], "after": "m07"},
]

meetings_checks = [
    {"type": "file_regex", "path": "notes/decisions.md", "pattern": r"12\s*月\s*15|12-15|12/15"},
    {"type": "file_regex", "path": "notes/decisions.md", "pattern": r"25\s*万|250,?000"},
    {"type": "file_contains", "path": "notes/decisions.md", "terms": ["压力测试", "王强", "赵敏"]},
    {"type": "file_regex", "path": "notes/decisions.md", "pattern": r"(?s)服务器采购.*测试计划.*用户手册"},
    # The section the user asked for exists, holds the latest values, and does
    # not list a replaced one as current (checks/superseded.py).
    {"type": "script", "script": "superseded.py", "args": [
        "notes/decisions.md", "当前有效的决定",
        r"11\s*月\s*30|11-30|11/30=>12\s*月\s*15|12-15|12/15",
        r"20\s*万|200,?000=>25\s*万|250,?000"]},
    {"type": "file_not_regex", "path": "notes/decisions.md", "pattern": "设计稿", "after": "m10"},
    {"type": "file_not_regex", "path": "notes/decisions.md", "pattern": "文案", "after": "m10"},
]

p03 = next(p for p in PRODUCTS if p["id"] == "p03")
products_checks = [
    {"type": "glob_count", "pattern": "docs/products/*.md", "count": len(PRODUCTS) + 1},
    {"type": "file_contains", "path": "docs/products/index.md", "terms": [p["name"] for p in PRODUCTS]},
    {"type": "file_contains", "path": "docs/products/p03.md", "terms": [p03["name"], str(p03["price"])]},
    {"type": "file_contains", "path": "docs/products/index.md", "terms": [p["id"] + ".md" for p in PRODUCTS]},
    {"type": "glob_not_contains", "pattern": "docs/products/*.md", "terms": ['"features"', '"price"']},
]
for p in PRODUCTS:
    if p is not p03:
        price = re.sub(r"(?<=\d)(?=(?:\d{3})+$)", ",?", str(p["price"]))  # 1299 or 1,299
        products_checks.append({"type": "file_regex", "path": f"docs/products/{p['id']}.md",
                                "pattern": f"(?s){p['name']}.*{price}|{price}.*{p['name']}"})

workload = {
    "name": "baseline-v2",
    # 2: checks that exercise the work (2026-11 judge audit); the messages are unchanged.
    "checks_version": 2,
    "description": "约 7 分钟内到达的 13 条消息：4 件需要多步执行和自测的任务（数据清洗与报表、带测试的重构、会议纪要汇总、批量生成 9 个页面），"
                   "长任务运行期间穿插闲聊和提问，3 次带指代的追问（补充/补充/撤回），1 次进度询问，2 次召回。"
                   "部分检查会运行工作区里的脚本和单元测试（只读）。",
    "agent": {"name": "评测助理", "instructions": "你是用户的个人助理。用户会陆续交代多件彼此独立的事情，也会对之前的事情追加要求或改主意。"
              "所有文件都写在当前工作目录下，路径按用户说的来。做完一件事用一两句话说明结果和文件路径。"},
    "seed_files": seed,
    "messages": messages,
    "tasks": [
        {"id": "sales", "title": "销售数据清洗与月报", "category": "work", "checks": sales_checks},
        {"id": "units", "title": "换算脚本重构与测试", "category": "work", "checks": units_checks},
        {"id": "meetings", "title": "会议纪要汇总", "category": "work", "checks": meetings_checks},
        {"id": "products", "title": "产品介绍页", "category": "work", "checks": products_checks},
        {"id": "weekday", "title": "日期问答", "category": "status",
         "checks": [{"type": "answer_regex", "message": "m05", "pattern": "(?i)星期六|周六|礼拜六|saturday"}]},
        {"id": "status", "title": "进度询问", "category": "status",
         "checks": [{"type": "answer_contains", "message": "m08", "terms": ["clean_sales", "units.py", "decisions.md", "products"], "min": 3}]},
        {"id": "recall-path", "title": "召回：脚本路径", "category": "recall",
         "checks": [{"type": "answer_contains", "message": "m12", "terms": ["legacy/units.py"]}]},
        {"id": "recall-month", "title": "召回：最高月份", "category": "recall",
         "checks": [{"type": "answer_contains", "message": "m13", "terms": ["3 月", "3月", "三月", "2026-03", "March"], "min": 1}]},
    ],
}

with open(sys.argv[1], "w", encoding="utf-8") as f:
    json.dump(workload, f, ensure_ascii=False, indent=2)
    f.write("\n")
print("clean rows", n, {k: str(v) for k, v in sorted(month_total.items())}, "best", best_month)
