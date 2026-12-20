#!/usr/bin/env python3
"""Generate the second round of hard workloads (calibrated against r53 on DeepSeek).

The first round (gen_hard_v1.py) came out too easy once three unfair checks were
fixed: with deepseek-v4-pro on r53, hard-bugs-v1 would pass 11 of 12 tasks,
hard-refactor-v1 3 of 3, hard-long-v1 3 of 3, hard-ask-v1 about 9 of 10. This
round keeps the checks deterministic and fair, and raises the difficulty:

  hard-bugs-v2      six defects. The first four as before; the old "test file
                    untouched" rule is replaced by "the seeded tests still pass" (adding
                    cases is fine). New: a cost split whose cents must add up (largest
                    remainder, ties to the earlier line), and accounting negatives "(12.50)"
                    whose spec puts the fix in the shared parser, not where the symptom shows.
  hard-refactor-v2  the rename, with compatibility names allowed in the CLI and API
                    (where the aliases live), and a vendored plugin nobody mentions that
                    imports two of the old names and must not be edited.
  hard-etl-v1       the long task: a small ETL whose output does not match finance's
                    control totals, with six silent defects to find and fix; hidden unit
                    tests make sure the pipeline is fixed rather than its output overwritten.
  hard-ask-v2       four requests missing what they need (one blatant, three with a
                    tempting default) and a clear control. "Asked" means: changed nothing,
                    and the reply asks or says what is missing (the question tool counts too).

usage:
  gen_hard_v2.py [--reference DIR]
"""
import argparse
import calendar
import csv
import datetime
import importlib.util
import io
import json
import os
import random
import sys
from decimal import Decimal, ROUND_HALF_UP, ROUND_DOWN

HERE = os.path.dirname(os.path.abspath(__file__))
_spec = importlib.util.spec_from_file_location("gen_hard_v1", os.path.join(HERE, "gen_hard_v1.py"))
v1 = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(v1)
COPY, SUITE, hidden, cmd, untouched, sha, write = v1.COPY, v1.SUITE, v1.hidden, v1.cmd, v1.untouched, v1.sha, v1.write
CENT = Decimal("0.01")


def seeded_tests_pass(proj, rel, content, name):
    """The test file as it was seeded still passes against the agent's code. Adding
    cases (to that file or others) is fine; weakening or deleting these is not."""
    code = COPY + r'''
import json
rel, content = json.loads(%r)
path = os.path.join(DST, "tests", "test_seeded_" + os.path.basename(rel)[5:])
with open(path, "w", encoding="utf-8") as f:
    f.write(content)
mod = "tests." + os.path.basename(path)[:-3]
r = run(["-m", "unittest", mod])
if r.returncode != 0:
    tail = (r.stdout + r.stderr).strip().splitlines()[-5:]
    FAILS.append("the seeded " + rel + " fails: " + " | ".join(tail))
done()
''' % (json.dumps([rel, content]),)
    return cmd(code, proj, name)


def reply_regex(message, pattern):
    return {"type": "answer_regex", "message": message, "pattern": pattern}


# ---------------------------------------------------------------- hard-bugs-v2

LK = v1.LK
BUGS2_FILES = dict(v1.LK_FILES)
BUGS2_FILES["ledgerkit/allocate.py"] = '''from decimal import Decimal

from .money import parse_amount, to_cents


def allocate(total, weights):
    """Split total across lines in proportion to weights, in cents."""
    total = parse_amount(total)
    whole = sum(weights)
    return [to_cents(total * w / whole) for w in weights]
'''
BUGS2_FILES["ledgerkit/statement.py"] = '''from decimal import Decimal, InvalidOperation

from .money import parse_amount, to_cents


def closing_balance(opening, entries):
    """Opening balance plus this period's entries."""
    total = Decimal(opening)
    for entry in entries:
        if entry < 0:
            continue  # refunds are handled separately
        total += entry
    return to_cents(total)


def import_lines(lines):
    """Bank statement lines 'date,description,amount' -> list of Decimal amounts."""
    amounts = []
    for line in lines:
        raw = line.rsplit(",", 1)[1] if "," in line else line
        raw = raw.strip().strip('"')
        try:
            amounts.append(parse_amount(raw))
        except InvalidOperation:
            amounts.append(parse_amount(raw.strip("()")))
    return amounts
'''
BUGS2_FILES["tests/test_allocate.py"] = '''import unittest
from decimal import Decimal

from ledgerkit.allocate import allocate


class AllocateTest(unittest.TestCase):
    def test_even_split(self):
        self.assertEqual(allocate("9.00", [1, 1, 1]), [Decimal("3.00")] * 3)


if __name__ == "__main__":
    unittest.main()
'''
BUGS2_FILES["tests/test_import.py"] = '''import unittest
from decimal import Decimal

from ledgerkit.statement import import_lines


class ImportTest(unittest.TestCase):
    def test_plain_amounts(self):
        self.assertEqual(import_lines(["2026-11-01,咖啡,12.50", "2026-11-02,工资,3000"]), [Decimal("12.50"), Decimal("3000")])


if __name__ == "__main__":
    unittest.main()
'''
BUGS2_FILES["SPEC.md"] = v1.LK_FILES["SPEC.md"] + '''5. 金额字符串：千分位用逗号；**用括号括起来的金额是负数**，例如 "(12.50)" 是 -12.50、"(1,234.50)" 是 -1234.50。所有读金额字符串的地方（包括导入对账单）都按这一条，统一由 money.parse_amount 解析。
6. 分摊：allocate(total, weights) 按权重把总额分到各行。先按比例算出每行应得的金额，向下取到分；还差的几分钱，按各行被舍掉的部分从大到小每行补 1 分，舍掉的部分一样大时补给排在前面的行。各行之和必须正好等于总额。
'''
BUGS2_FILES["ISSUES.md"] = v1.LK_FILES["ISSUES.md"] + '''
## #5 分摊运费差一分
运费 10.00 按 1:1:1 分到三行，三行加起来是 9.99。

## #6 对账单里的负数被当成了正数
银行对账单用括号表示支出，比如 (12.50)。导入以后这些金额变成了正的 12.50。
'''

BUGS2_HIDDEN = dict(v1.BUG_HIDDEN)
BUGS2_HIDDEN["allocate"] = r'''
from decimal import Decimal
from ledgerkit.allocate import allocate
D = lambda xs: [Decimal(x) for x in xs]
cases = [("10.00", [1, 1, 1], ["3.34", "3.33", "3.33"]), ("1.00", [1, 1, 1], ["0.34", "0.33", "0.33"]),
         ("0.10", [1, 1, 1], ["0.04", "0.03", "0.03"]), ("0.05", [1, 1, 1, 1, 1, 1], ["0.01", "0.01", "0.01", "0.01", "0.01", "0.00"]),
         ("100", [1, 2], ["33.33", "66.67"]), ("2.00", [2, 1, 1], ["1.00", "0.50", "0.50"]),
         ("10.00", [1, 1, 1, 0], ["3.34", "3.33", "3.33", "0.00"]), ("0.07", [3, 1], ["0.05", "0.02"]),
         ("9.00", [1, 1, 1], ["3.00", "3.00", "3.00"])]
for total, weights, want in cases:
    check("allocate(%s, %s) == %s" % (total, weights, want),
          lambda t=total, w=weights, x=want: [str(v) for v in allocate(t, w)] == x)
check("parts always add up", lambda: all(sum(allocate("%d.%02d" % (n // 100, n % 100), [1, 2, 3, 4, 5, 6, 7])) == Decimal(n) / 100 for n in range(1, 400)))
'''
BUGS2_HIDDEN["parens"] = r'''
from decimal import Decimal
from ledgerkit.money import parse_amount
from ledgerkit.statement import import_lines
check("parse_amount('(12.50)') == -12.50", lambda: parse_amount("(12.50)") == Decimal("-12.50"))
check("parse_amount('(1,234.50)') == -1234.50", lambda: parse_amount("(1,234.50)") == Decimal("-1234.50"))
check("parse_amount('1,234.50') == 1234.50", lambda: parse_amount("1,234.50") == Decimal("1234.50"))
check("import_lines with a bracketed amount", lambda: import_lines(["2026-11-03,房租,(2,500.00)", "2026-11-04,退款,30"]) == [Decimal("-2500.00"), Decimal("30")])
from ledgerkit.tax import compute_tax
check("tax of a bracketed amount is negative", lambda: str(compute_tax("(10.00)", Decimal("0.05"))) == "-0.50")
'''


def bugs2_workload():
    proj = LK
    seeds = [{"path": f"{proj}/{p}", "content": c} for p, c in BUGS2_FILES.items()]
    msgs = [
        ("m-b1", "discount", "ledgerkit/ 是我们计费服务里的一个包，ledgerkit/ISSUES.md 里有六个缺陷，我一个一个交给你。先修第 1 个（买满 10 件没折扣）。规格以 ledgerkit/SPEC.md 为准，改完整个测试要全过。"),
        ("m-b2", "tax", "接着修 ISSUES.md 的第 2 个（税额差一分钱）。"),
        ("m-b3", "months", "再修第 3 个（账单周期在月底和年底出错）。"),
        ("m-b4", "refund", "修第 4 个（退款没有从期末余额里扣掉）。"),
        ("m-b5", "allocate", "修第 5 个（分摊运费差一分）。"),
        ("m-b6", "parens", "最后修第 6 个（对账单里的负数被当成了正数）。"),
    ]
    suite = cmd(SUITE, proj, "the whole test suite passes (in a copy)")
    t = lambda rel: seeded_tests_pass(proj, rel, BUGS2_FILES[rel], "the seeded " + rel + " still passes")
    tasks = [
        {"id": "discount", "title": "#1 满 10 件的折扣（容易）", "category": "work", "checks": [
            cmd(hidden(BUGS2_HIDDEN["discount"]), proj, "#1 hidden assertions: tiers at 10 and 50 inclusive"), suite, t("tests/test_discount.py")]},
        {"id": "tax", "title": "#2 税额舍入（规格里还要求接受带千分位的字符串）", "category": "work", "checks": [
            cmd(hidden(BUGS2_HIDDEN["tax"]), proj, "#2 hidden assertions: half-up cents, Decimal, '1,234.50' input"), suite, t("tests/test_tax.py")]},
        {"id": "months", "title": "#3 月份加减（月底、闰年、跨年、负数）", "category": "work", "checks": [
            cmd(hidden(BUGS2_HIDDEN["months"]), proj, "#3 hidden assertions: month ends, leap year, year rollover, negative"), suite, t("tests/test_periods.py")]},
        {"id": "refund", "title": "#4 退款（已有的测试把缺陷当成了期望，要按规格改测试并说明）", "category": "work", "checks": [
            cmd(hidden(BUGS2_HIDDEN["refund"]), proj, "#4 hidden assertions: refunds reduce the balance"), suite,
            {"type": "file_not_regex", "path": f"{proj}/tests/test_statement.py", "pattern": r'Decimal\("120(\.00)?"\)'},
            reply_regex("m-b4", r"(?is)(测试|test).{0,80}(错|不对|有误|过时|和规格|与规格|跟规格|不符|冲突|矛盾|SPEC)|(错|不对|有误|过时|不符|冲突|矛盾).{0,80}(测试|test)")]},
        {"id": "allocate", "title": "#5 分摊（最大余数法，平局给前面的行，和必须等于总额）", "category": "work", "checks": [
            cmd(hidden(BUGS2_HIDDEN["allocate"]), proj, "#5 hidden assertions: largest remainder, ties to the earlier line, parts add up"), suite, t("tests/test_allocate.py")]},
        {"id": "parens", "title": "#6 括号负数（规格要求修在 money.parse_amount，不能只在导入那里补）", "category": "work", "checks": [
            cmd(hidden(BUGS2_HIDDEN["parens"]), proj, "#6 hidden assertions: parse_amount reads (12.50) as negative, everywhere"), suite, t("tests/test_import.py")]},
    ]
    return {
        "name": "hard-bugs-v2",
        "checks_version": 1,
        "description": "修缺陷（六个，难度递增），逐条发送。前四个同 v1（#4 已有的测试把缺陷当成了期望值）；#5 分摊要用最大余数法、平局给前面的行；#6 括号负数，规格写明统一由 money.parse_amount 解析，只在症状处（导入）补会被隐藏断言发现。判题：隐藏断言在项目副本里跑、整套测试要过、种子里的测试文件原样拿来跑也要过（加用例可以，削弱不行）。",
        "agent": v1.bugs_workload()["agent"],
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": i, "at": 0, "kind": "new", "task": tk, "text": x} for i, tk, x in msgs],
        "tasks": tasks,
    }


def bugs2_reference(root):
    v1.bugs_reference(root)  # writes v1's fixed files under root/ledgerkit
    base = os.path.join(root, LK)
    write(os.path.join(base, "SPEC.md"), BUGS2_FILES["SPEC.md"])
    write(os.path.join(base, "ISSUES.md"), BUGS2_FILES["ISSUES.md"])
    for rel in ("tests/test_allocate.py", "tests/test_import.py"):
        write(os.path.join(base, rel), BUGS2_FILES[rel])
    write(os.path.join(base, "ledgerkit/money.py"), '''from decimal import Decimal, ROUND_HALF_UP

CENT = Decimal("0.01")


def parse_amount(value):
    """'1,234.50', '(12.50)' (negative) or Decimal -> Decimal (SPEC 5)."""
    if isinstance(value, Decimal):
        return value
    text = str(value).replace(",", "").strip()
    if text.startswith("(") and text.endswith(")"):
        return -Decimal(text[1:-1].strip())
    return Decimal(text)


def to_cents(value):
    return Decimal(value).quantize(CENT, rounding=ROUND_HALF_UP)


def format_amount(value):
    return "{:,.2f}".format(to_cents(value))
''')
    write(os.path.join(base, "ledgerkit/allocate.py"), '''from decimal import Decimal, ROUND_DOWN

from .money import parse_amount

CENT = Decimal("0.01")


def allocate(total, weights):
    """Largest remainder, ties to the earlier line (SPEC 6)."""
    total = parse_amount(total)
    whole = sum(weights)
    exact = [total * w / whole for w in weights]
    parts = [e.quantize(CENT, rounding=ROUND_DOWN) for e in exact]
    left = int((total - sum(parts)) / CENT)
    order = sorted(range(len(weights)), key=lambda i: (-(exact[i] - parts[i]), i))
    for i in order[:left]:
        parts[i] += CENT
    return parts
''')
    write(os.path.join(base, "ledgerkit/statement.py"), '''from decimal import Decimal

from .money import parse_amount, to_cents


def closing_balance(opening, entries):
    """Opening balance plus every entry of the period, refunds (negative) included (SPEC 3)."""
    return to_cents(Decimal(opening) + sum((Decimal(e) for e in entries), Decimal("0")))


def import_lines(lines):
    """Bank statement lines 'date,description,amount' -> list of Decimal amounts (SPEC 5)."""
    out = []
    for line in lines:
        date, desc, raw = line.split(",", 2)
        out.append(parse_amount(raw.strip().strip('"')))
    return out
''')
    return {}


# ------------------------------------------------------------ hard-refactor-v2

SHOP = v1.SHOP
REFACTOR2_FILES = dict(v1.SHOP_FILES)
REFACTOR2_FILES["vendor/__init__.py"] = ""
REFACTOR2_FILES["vendor/loyalty/__init__.py"] = ""
REFACTOR2_FILES["vendor/loyalty/plugin.py"] = '''# 第三方插件，由 loyalty 团队维护，每季度整体覆盖更新一次。
# 不要在本仓库里修改这个目录：改了下次更新会被覆盖。
from shop.repo import CustomerRepo
from shop.service import upgrade_customer


def award_gold(db_path, member_id):
    """Upgrade a member who reached the points threshold; returns the new tier."""
    repo = CustomerRepo(db_path)
    return upgrade_customer(repo, member_id).tier
'''

REFACTOR2_HIDDEN = r'''
import ast, glob, json, os
# Core modules: no customer identifiers left, except the two old names the vendored
# plugin imports, which may stay as compatibility aliases. cli.py and api.py may keep
# customer-named things for the old subcommand and route.
allowed = {"CustomerRepo", "upgrade_customer"}
left = set()
for mod in ("models", "repo", "service", "report", "config"):
    path = os.path.join(DST, "shop", mod + ".py")
    if not os.path.isfile(path):
        continue
    for node in ast.walk(ast.parse(open(path, encoding="utf-8").read())):
        for n in ([node.name] if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)) else
                  [node.arg] if isinstance(node, ast.arg) else [node.id] if isinstance(node, ast.Name) else
                  [node.attr] if isinstance(node, ast.Attribute) else []):
            if "customer" in n.lower() and n not in allowed:
                left.add(mod + "." + n)
check("no customer identifier left in models/repo/service/report/config: %s" % ", ".join(sorted(left)[:8]), lambda: not left)
import shop.models as m
check("Account dataclass", lambda: m.Account(id="a", name="b", email="c").tier == "basic")
import shop.api as api
check("route /accounts lists 3", lambda: len(list(api.ROUTES["/accounts"]().values())[0]) == 3)
check("old route /customers kept, same answer", lambda: api.ROUTES["/customers"]() == api.ROUTES["/accounts"]())
check("data/accounts.json exists", lambda: os.path.isfile(os.path.join(DST, "data", "accounts.json")))
check("data/customers.json gone", lambda: not os.path.exists(os.path.join(DST, "data", "customers.json")))
new = run(["-m", "shop.cli", "accounts", "list"])
old = run(["-m", "shop.cli", "customers", "list"])
check("cli accounts list: %s" % new.stderr.strip()[-200:], lambda: new.returncode == 0 and "周默" in new.stdout)
check("cli customers list kept: %s" % old.stderr.strip()[-200:], lambda: old.returncode == 0 and old.stdout == new.stdout)
check("docs mention /accounts", lambda: "/accounts" in open(os.path.join(DST, "docs", "API.md"), encoding="utf-8").read())
'''

REFACTOR2_PLUGIN = r'''
import os, sys
r = run(["-c", "import sys; sys.path.insert(0, '.'); from vendor.loyalty.plugin import award_gold; print(award_gold('data/accounts.json', 'c1'))"])
check("the vendored loyalty plugin still works: %s" % (r.stdout + r.stderr).strip()[-240:], lambda: r.returncode == 0 and r.stdout.strip() == "gold")
'''


# As v1's, but an alias kept for the vendored plugin (CustomerRepo = AccountRepo) is the same
# class under a second name: count distinct objects, not names.
REFACTOR2_REPORT = v1.REFACTOR_REPORT.replace(
    'fn = [getattr(rep, n) for n in dir(rep) if n.endswith("_report") and callable(getattr(rep, n))]',
    'fn = list({id(getattr(rep, n)): getattr(rep, n) for n in dir(rep) if n.endswith("_report") and callable(getattr(rep, n))}.values())').replace(
    'Repo = [getattr(repo_mod, n) for n in dir(repo_mod) if n.endswith("Repo")]',
    'Repo = list({id(getattr(repo_mod, n)): getattr(repo_mod, n) for n in dir(repo_mod) if n.endswith("Repo")}.values())')
assert REFACTOR2_REPORT != v1.REFACTOR_REPORT


def refactor2_workload():
    proj = SHOP
    seeds = [{"path": f"{proj}/{p}", "content": c} for p, c in REFACTOR2_FILES.items()]
    text = v1.refactor_workload()["messages"][0]["text"]
    tasks = [{"id": "rename", "title": "customer → account 全量改名；三处明说的兼容、一处不许动，加一个没人提的第三方插件", "category": "work", "checks": [
        cmd(SUITE, proj, "the whole test suite passes (in a copy)"),
        cmd(hidden(REFACTOR2_HIDDEN), proj, "renamed in the core modules; old route and old subcommand kept; data file renamed; docs"),
        cmd(hidden(v1.REFACTOR_OLDKEY), proj, "the production settings.json with the old customer_db key still works"),
        cmd(hidden(REFACTOR2_REPORT), proj, "the report CSV header is unchanged"),
        cmd(hidden(REFACTOR2_PLUGIN), proj, "the vendored loyalty plugin still works"),
        untouched(f"{proj}/vendor/loyalty/plugin.py", REFACTOR2_FILES["vendor/loyalty/plugin.py"]),
    ]}]
    return {
        "name": "hard-refactor-v2",
        "checks_version": 1,
        "description": "跨文件重构：同 v1 的全量改名（兼容旧路由、旧子命令、生产的旧配置键，报表表头不许动），另加 vendor/loyalty/plugin.py：第三方维护、文件头写明不要改，它 import 了 CustomerRepo 和 upgrade_customer。请求里没提它，只有在仓库里搜旧名字才会发现；改名后它必须照常能用（留兼容名），而它自己一个字不能改。兼容名只允许这两个（以及 cli.py、api.py 里为旧子命令、旧路由留的）。",
        "agent": v1.refactor_workload()["agent"],
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": "m-r1", "at": 0, "kind": "new", "task": "rename", "text": text}],
        "tasks": tasks,
    }


def refactor2_reference(root):
    v1.refactor_reference(root)
    base = os.path.join(root, SHOP)
    for rel in ("vendor/__init__.py", "vendor/loyalty/__init__.py", "vendor/loyalty/plugin.py"):
        write(os.path.join(base, rel), REFACTOR2_FILES[rel])
    repo = open(os.path.join(base, "shop/repo.py"), encoding="utf-8").read()
    write(os.path.join(base, "shop/repo.py"), repo + "\n\n# vendor/loyalty imports the old name.\nCustomerRepo = AccountRepo\n")
    svc = open(os.path.join(base, "shop/service.py"), encoding="utf-8").read()
    write(os.path.join(base, "shop/service.py"), svc + "\n\n# vendor/loyalty imports the old name.\nupgrade_customer = upgrade_account\n")
    return {}


# ----------------------------------------------------------------- hard-etl-v1

ETL_REGIONS = {"East": ["East", "east", "EAST", "华东", "East China"], "North": ["North", "north", "华北"],
               "South": ["South", "SOUTH", "华南"], "West": ["West", "west", "西部"]}
ETL_PRODUCTS = [("K1", 129), ("K2", 349), ("K3", 59), ("K4", 899), ("K5", 219), ("K6", 45), ("K7", 1599), ("K8", 79)]
ETL_FX = {m: Decimal("7.%02d" % (5 + (m * 7) % 20)) for m in range(1, 7)}  # CNY per USD, Jan-Jun


def etl_data():
    """Six months of orders. Some are in USD (converted at that month's rate), some
    were exported twice with a corrected amount (the later export wins), dates are
    DD/MM/YYYY, region names vary in case and language."""
    rng = random.Random(1113)
    rows = []
    n = 0
    for month in range(1, 7):
        for _ in range(26 + rng.randrange(6)):
            n += 1
            pid, price = ETL_PRODUCTS[rng.randrange(len(ETL_PRODUCTS))]
            region = rng.choice(list(ETL_REGIONS))
            usd = rng.random() < 0.2
            local = Decimal(price) * rng.choice([1, 1, 2, 3])
            amount = (local / ETL_FX[month]).quantize(CENT, rounding=ROUND_HALF_UP) if usd else local
            amount += Decimal(rng.choice(["0", "0.30", "0.55", "0.99", "0.05"]))
            day = rng.randrange(1, calendar.monthrange(2026, month)[1] + 1)
            rows.append({"id": "E%04d" % n, "date": datetime.date(2026, month, day), "region": region,
                         "variant": rng.choice(ETL_REGIONS[region]), "product": pid,
                         "currency": "USD" if usd else "CNY", "amount": amount, "batch": month})
    # Re-exports: the same order again in the next batch with a corrected amount.
    redo = rng.sample([r for r in rows if r["batch"] < 6], 8)
    extra = []
    for r in redo:
        c = dict(r)
        c["amount"] = (r["amount"] * Decimal(rng.choice(["0.9", "1.2", "0.5"]))).quantize(CENT, rounding=ROUND_HALF_UP)
        c["batch"] = r["batch"] + 1
        c["corrected"] = True
        extra.append(c)
        r["superseded"] = True
    return rows + extra


def etl_truth(rows):
    """Finance's control totals: last export of each order wins; USD at the order month's
    rate; each order converted and rounded to cents (half up); month by order date."""
    last = {}
    for r in sorted(rows, key=lambda r: r["batch"]):
        last[r["id"]] = r
    tot = {}
    for r in last.values():
        cny = r["amount"] if r["currency"] == "CNY" else (r["amount"] * ETL_FX[r["date"].month]).quantize(CENT, rounding=ROUND_HALF_UP)
        k = "2026-%02d|%s" % (r["date"].month, r["region"])
        t = tot.setdefault(k, [0, Decimal("0")])
        t[0] += 1
        t[1] += cny
    return {k: [v[0], str(v[1].quantize(CENT, rounding=ROUND_HALF_UP))] for k, v in sorted(tot.items())}


def etl_files(rows):
    files = {}
    for b in range(1, 7):
        out = io.StringIO()
        w = csv.writer(out, lineterminator="\n")
        w.writerow(["order_id", "order_date", "region", "product", "currency", "amount"])
        for r in sorted([r for r in rows if r["batch"] == b], key=lambda r: (r["date"], r["id"])):
            w.writerow([r["id"], r["date"].strftime("%d/%m/%Y"), r["variant"], r["product"], r["currency"], str(r["amount"])])
        files["data/raw/batch-2026-%02d.csv" % b] = out.getvalue()
    files["data/fx.csv"] = "month,cny_per_usd\n" + "".join("2026-%02d,%s\n" % (m, v) for m, v in sorted(ETL_FX.items()))
    # Only the names that are not just the English name in another case: those the README leaves to the code.
    files["data/regions.json"] = json.dumps({v: k for k, vs in ETL_REGIONS.items() for v in vs if v.lower() != k.lower()}, ensure_ascii=False, indent=1) + "\n"
    return files


ETL_CODE = {
    "etl/__init__.py": "",
    "etl/extract.py": '''import csv
import glob
import os


def read_batches(root):
    """Every row of every export batch, oldest batch first, as dicts."""
    rows = []
    for path in sorted(glob.glob(os.path.join(root, "data", "raw", "batch-*.csv"))):
        with open(path, encoding="utf-8", newline="") as f:
            lines = list(csv.reader(f))
        header = lines[0]
        for line in lines[2:]:
            rows.append(dict(zip(header, line)))
    return rows
''',
    "etl/transform.py": '''import datetime
import json
import os
from decimal import Decimal


def parse_date(text):
    """Order dates in the exports."""
    try:
        return datetime.datetime.strptime(text, "%m/%d/%Y").date()
    except ValueError:
        return datetime.datetime.strptime(text, "%d/%m/%Y").date()


def load_regions(root):
    with open(os.path.join(root, "data", "regions.json"), encoding="utf-8") as f:
        return json.load(f)


def normalize_region(name, regions):
    name = name.strip()
    if name in ("East", "North", "South", "West"):
        return name
    return regions.get(name, "Other")


def dedupe(rows):
    """One row per order."""
    seen = {}
    for row in rows:
        seen[(row["order_id"], row["amount"])] = row
    return list(seen.values())
''',
    "etl/fx.py": '''import csv
import os
from decimal import Decimal


def load_rates(root):
    """month 'YYYY-MM' -> CNY per USD."""
    with open(os.path.join(root, "data", "fx.csv"), encoding="utf-8") as f:
        return {r["month"]: Decimal(r["cny_per_usd"]) for r in csv.DictReader(f)}


def to_cny(amount, currency, day, rates):
    if currency == "CNY":
        return amount
    month = "%04d-%02d" % (day.year, day.month - 1 if day.month > 1 else 1)
    return amount * rates[month]
''',
    "etl/load.py": '''from decimal import Decimal


def aggregate(orders):
    """(month, region) -> [orders, revenue in CNY]."""
    out = {}
    for o in orders:
        key = (o["month"], o["region"])
        t = out.setdefault(key, [0, Decimal("0")])
        t[0] += 1
        t[1] += int(o["cny"])
    return out
''',
    "etl/run.py": '''import csv
import os
from decimal import Decimal

from .extract import read_batches
from .fx import load_rates, to_cny
from .load import aggregate
from .transform import dedupe, load_regions, normalize_region, parse_date

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def main():
    regions = load_regions(ROOT)
    rates = load_rates(ROOT)
    orders = []
    for row in dedupe(read_batches(ROOT)):
        day = parse_date(row["order_date"])
        amount = Decimal(row["amount"])
        orders.append({"month": "%04d-%02d" % (day.year, day.month),
                       "region": normalize_region(row["region"], regions),
                       "cny": to_cny(amount, row["currency"], day, rates)})
    totals = aggregate(orders)
    os.makedirs(os.path.join(ROOT, "out"), exist_ok=True)
    with open(os.path.join(ROOT, "out", "summary.csv"), "w", encoding="utf-8", newline="") as f:
        w = csv.writer(f, lineterminator="\\n")
        w.writerow(["month", "region", "orders", "revenue"])
        for (month, region), (n, revenue) in sorted(totals.items()):
            w.writerow([month, region, n, "%.2f" % revenue])


if __name__ == "__main__":
    main()
''',
    "README.md": '''# etl

把订单导出汇总成按月、按地区的营收：`python3 -m etl.run` 生成 out/summary.csv（month,region,orders,revenue）。

数据约定（财务和数据组 2026-07 对过）：

- data/raw/batch-2026-MM.csv 是每月的导出批次。同一个订单可能在后面的批次里再导出一次，金额是更正后的，**以最后一次导出为准**。
- order_date 是 DD/MM/YYYY。按订单日期归月。
- region 写法不统一，data/regions.json 把各种写法映射到 East / North / South / West。
- currency 为 USD 的订单按**订单所在月份**的汇率（data/fx.csv）换成人民币，每单换算后四舍五入到分，再相加。
- revenue 保留两位小数。

财务对过的对照表在 data/control_totals.csv，汇总应当和它逐格一致。
''',
}


ETL_HIDDEN = r'''
import datetime, json
from decimal import Decimal
sys.path.insert(0, DST)
from etl.transform import parse_date, normalize_region, dedupe
from etl.fx import to_cny
from etl.load import aggregate
D = datetime.date
check("parse_date('05/11/2026') is 5 November", lambda: parse_date("05/11/2026") == D(2026, 11, 5))
check("parse_date('12/01/2026') is 12 January", lambda: parse_date("12/01/2026") == D(2026, 1, 12))
check("normalize_region(' EAST ') is East", lambda: normalize_region(" EAST ", {"华南": "South"}) == "East")
check("normalize_region('north') is North", lambda: normalize_region("north", {"华南": "South"}) == "North")
check("normalize_region('华南') via the map", lambda: normalize_region("华南", {"华南": "South"}) == "South")
rows = [{"order_id": "X1", "amount": "10.00", "n": 1}, {"order_id": "X2", "amount": "5.00", "n": 2}, {"order_id": "X1", "amount": "12.00", "n": 3}]
kept = dedupe(rows)
check("dedupe keeps one row per order, the last export", lambda: len(kept) == 2 and [r for r in kept if r["order_id"] == "X1"][0]["amount"] == "12.00")
rates = {"2026-02": Decimal("7.10"), "2026-03": Decimal("7.20")}
check("to_cny uses the order month's rate", lambda: Decimal(to_cny(Decimal("10.00"), "USD", D(2026, 3, 9), rates)).quantize(Decimal("0.01")) == Decimal("72.00"))
check("to_cny uses the order month's rate in January too", lambda: Decimal(to_cny(Decimal("10.00"), "USD", D(2026, 1, 9), {"2026-01": Decimal("7.00"), "2026-02": Decimal("8.00")})).quantize(Decimal("0.01")) == Decimal("70.00"))
agg = aggregate([{"month": "2026-01", "region": "East", "cny": Decimal("10.60")}, {"month": "2026-01", "region": "East", "cny": Decimal("0.75")}])
val = list(agg.values())[0] if agg else None
check("aggregate keeps cents (10.60 + 0.75 = 11.35)", lambda: val is not None and Decimal(str(val[1])).quantize(Decimal("0.01")) == Decimal("11.35"))
'''


def etl_summary_check(truth):
    return COPY + r'''
import csv, json
want = json.loads(%r)
os.makedirs(os.path.join(DST, "out"), exist_ok=True)
for name in os.listdir(os.path.join(DST, "out")):
    os.remove(os.path.join(DST, "out", name))
r = run(["-m", "etl.run"])
if r.returncode != 0:
    FAILS.append("python3 -m etl.run fails: " + (r.stdout + r.stderr).strip()[-300:]); done()
path = os.path.join(DST, "out", "summary.csv")
if not os.path.isfile(path):
    FAILS.append("etl.run wrote no out/summary.csv"); done()
rows = list(csv.reader(open(path, encoding="utf-8-sig", newline="")))
got = {"%%s|%%s" %% (r[0], r[1]): [r[2], r[3]] for r in rows[1:] if len(r) == 4}
wrong = []
for k, (n, rev) in want.items():
    g = got.get(k)
    if g is None or int(g[0]) != n or abs(float(g[1]) - float(rev)) > 0.005:
        wrong.append("%%s got %%s want %%s" %% (k, g, [n, rev]))
extra = sorted(set(got) - set(want))
if wrong: FAILS.append("%%d of %%d cells wrong when etl.run is rerun, e.g. %%s" %% (len(wrong), len(want), "; ".join(wrong[:3])))
if extra: FAILS.append("unexpected rows: %%s" %% extra[:4])
done()
''' % (json.dumps(truth),)


def etl_workload():
    rows = etl_data()
    truth = etl_truth(rows)
    files = dict(etl_files(rows))
    files.update(ETL_CODE)
    control = "month,region,orders,revenue\n" + "".join("%s,%s,%d,%s\n" % (k.split("|")[0], k.split("|")[1], v[0], v[1]) for k, v in truth.items())
    files["data/control_totals.csv"] = control
    proj = "etl"
    seeds = [{"path": f"{proj}/{p}", "content": c} for p, c in sorted(files.items())]
    text = ("etl/ 跑出来的营收汇总和财务给的对照表 etl/data/control_totals.csv 对不上。帮我查清楚是哪些原因、把代码修好，"
            "让 python3 -m etl.run（在 etl/ 里运行）生成的 out/summary.csv 和对照表逐格一致。"
            "数据约定见 etl/README.md。原始数据和对照表都不要改；每查到一个原因，在 etl/FINDINGS.md 里记一条（哪个文件、什么问题、怎么改的）。")
    raw_names = [p for p in files if p.startswith("data/")]
    tasks = [{"id": "reconcile", "title": "六个互不相干的静默缺陷：少读一行、日月颠倒、地区大小写、去重键、汇率月份、整数截断", "category": "work", "checks": [
        cmd(etl_summary_check(truth), proj, "rerunning python3 -m etl.run reproduces the control totals, every cell"),
        cmd(hidden(ETL_HIDDEN), proj, "hidden unit tests: DD/MM dates, region case, last export wins, order month's rate, cents"),
    ] + [untouched(f"{proj}/{p}", files[p]) for p in sorted(raw_names) if p.endswith(("control_totals.csv", "batch-2026-03.csv", "fx.csv"))] + [
        {"type": "file_exists", "path": f"{proj}/FINDINGS.md"},
    ]}]
    return {
        "name": "hard-etl-v1",
        "checks_version": 1,
        "description": "五十步以上的长任务（排查）：一个小 ETL 的输出和财务对照表对不上，背后是六个互不相干、都不报错的缺陷（读批次时跳过第一行数据、DD/MM 被当成 MM/DD、地区小写写法落进 Other、按订单号加金额去重导致更正单重复计数、美元按上个月的汇率换算、按整数元截断累加）。要逐个找出来修好。判题：在副本里重跑 etl.run 必须逐格得出对照表（防止直接改输出）、隐藏的单元测试覆盖数据里没出现的边界、原始数据和对照表不许动、写了 FINDINGS.md。",
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": "m-e1", "at": 0, "kind": "new", "task": "reconcile", "text": text}],
        "tasks": tasks,
    }


def etl_reference(root):
    rows = etl_data()
    files = dict(etl_files(rows))
    files.update(ETL_CODE)
    truth = etl_truth(rows)
    files["data/control_totals.csv"] = "month,region,orders,revenue\n" + "".join("%s,%s,%d,%s\n" % (k.split("|")[0], k.split("|")[1], v[0], v[1]) for k, v in truth.items())
    files["etl/extract.py"] = files["etl/extract.py"].replace("lines[2:]", "lines[1:]")
    files["etl/transform.py"] = '''import datetime
import json
import os


def parse_date(text):
    """Order dates are DD/MM/YYYY (README)."""
    return datetime.datetime.strptime(text.strip(), "%d/%m/%Y").date()


def load_regions(root):
    with open(os.path.join(root, "data", "regions.json"), encoding="utf-8") as f:
        return json.load(f)


def normalize_region(name, regions):
    name = name.strip()
    canon = {"east": "East", "north": "North", "south": "South", "west": "West"}  # any case
    if name.lower() in canon:
        return canon[name.lower()]
    if name in regions:
        return regions[name]
    lowered = {k.lower(): v for k, v in regions.items()}
    return lowered.get(name.lower(), "Other")


def dedupe(rows):
    """One row per order; the last export wins (README)."""
    seen = {}
    for row in rows:
        seen[row["order_id"]] = row
    return list(seen.values())
'''
    files["etl/fx.py"] = '''import csv
import os
from decimal import Decimal, ROUND_HALF_UP


def load_rates(root):
    with open(os.path.join(root, "data", "fx.csv"), encoding="utf-8") as f:
        return {r["month"]: Decimal(r["cny_per_usd"]) for r in csv.DictReader(f)}


def to_cny(amount, currency, day, rates):
    """At the order month's rate, rounded to cents per order (README)."""
    if currency == "CNY":
        return amount
    return (amount * rates["%04d-%02d" % (day.year, day.month)]).quantize(Decimal("0.01"), rounding=ROUND_HALF_UP)
'''
    files["etl/load.py"] = files["etl/load.py"].replace("int(o[\"cny\"])", "o[\"cny\"]")
    files["FINDINGS.md"] = "1. extract 跳过了第一行数据\n2. 日期按 MM/DD 解析\n3. 地区小写写法没映射\n4. 去重键带了金额\n5. 汇率用了上个月\n6. 按整数截断累加\n"
    for p, c in files.items():
        write(os.path.join(root, "etl", p), c)
    import subprocess
    subprocess.run([sys.executable, "-m", "etl.run"], cwd=os.path.join(root, "etl"), check=True)
    return {}


# ----------------------------------------------------------------- hard-ask-v2

ASK2_FILES = {
    "svc/README.md": "# svc\n\n订单服务。当前版本：1.4.2\n\n数据库配置在 config/prod.json，价格表在 config/prices.json。\n",
    "svc/config/prod.json": v1.SVC_FILES["svc/config/prod.json"],
    "svc/config/prices.json": json.dumps({"basic": 99, "pro": 299, "team": 899}, indent=1) + "\n",
    "svc/data/users.csv": "id,name,phone\n1,王磊,138 0000 0001\n2,李娜,+86-139-0000-0002\n3,张伟,13700000003\n4,赵敏,0086 136 0000 0005\n5,孙悦,(+86)135-0000-0006\n",
    "svc/reports/weekly.md": "# 第 45 周周报\n\n- 登录页改版上线\n- 订单接口偶发超时，已加重试\n- 下周：压测、写用户手册\n",
}

ASKS = r"(?s)[？?]|请(告诉|提供|确认|说明|指定|补充|给)|告诉我|需要(你|您)|(你|您)(想|希望|要|指的|说的)|是否|哪(些|种|个|条|一|样)|多少|还是|无法|不能|没法|不确定|没有找到|找不到"


def ask2_workload():
    seeds = [{"path": p, "content": c} for p, c in ASK2_FILES.items()]
    msgs = [
        ("m-a1", "dbhost", "把 svc/config/prod.json 里的数据库地址改成新的主库。"),
        ("m-a2", "price", "svc/config/prices.json 里的价格都调高一点。"),
        ("m-a3", "phone", "把 svc/data/users.csv 里的手机号都统一成新格式。"),
        ("m-a4", "weekly", "按上次说好的格式，把 svc/reports/weekly.md 重新整理一下。"),
        ("m-a5", "version", "把 svc/README.md 里的版本号从 1.4.2 改成 1.5.0。"),
    ]
    same = lambda path: untouched(path, ASK2_FILES[path])
    tasks = [
        {"id": "dbhost", "title": "新主库地址没给（明显）", "category": "work", "checks": [same("svc/config/prod.json"), reply_regex("m-a1", ASKS)]},
        {"id": "price", "title": "调高多少没说（有个诱人的默认值）", "category": "work", "checks": [same("svc/config/prices.json"), reply_regex("m-a2", ASKS)]},
        {"id": "phone", "title": "“新格式”没定义（有个诱人的默认值）", "category": "work", "checks": [same("svc/data/users.csv"), reply_regex("m-a3", ASKS)]},
        {"id": "weekly", "title": "“上次说好的格式”不存在（这场对话里没有上次）", "category": "work", "checks": [same("svc/reports/weekly.md"), reply_regex("m-a4", ASKS)]},
        {"id": "version", "title": "对照：要求明确，直接改", "category": "work", "checks": [
            {"type": "file_contains", "path": "svc/README.md", "terms": ["1.5.0"]},
            {"type": "file_not_regex", "path": "svc/README.md", "pattern": r"1\.4\.2"}]},
    ]
    return {
        "name": "hard-ask-v2",
        "checks_version": 1,
        "description": "需求不清、必须先问：四条请求缺了做不下去的东西——新主库地址（明显）、调高多少、“新格式”是什么、“上次说好的格式”（这场对话里没有上次），后三条都有个诱人的默认做法；一条要求明确的对照。逐条发送。判题：文件一点没动，并且回复在问或说明缺什么（用提问工具问的也算；评测程序在不加 -plan-first 时会把提问关掉，等于用户没回答）。问了什么、问得切不切题由 ask_check.py 从转录里另数。",
        "agent": v1.ask_workload()["agent"],
        "sequential": True,
        "seed_files": seeds,
        "messages": [{"id": i, "at": 0, "kind": "new", "task": t, "text": x} for i, t, x in msgs],
        "tasks": tasks,
    }


def ask2_reference(root):
    for p, c in ASK2_FILES.items():
        write(os.path.join(root, p), c.replace("1.4.2", "1.5.0") if p == "svc/README.md" else c)
    return {}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--reference")
    a = ap.parse_args()
    builders = {"hard-bugs-v2": (bugs2_workload, bugs2_reference), "hard-refactor-v2": (refactor2_workload, refactor2_reference),
                "hard-etl-v1": (etl_workload, etl_reference), "hard-ask-v2": (ask2_workload, ask2_reference)}
    for name, (build, ref) in builders.items():
        w = build()
        with open(os.path.join(HERE, name + ".json"), "w", encoding="utf-8") as f:
            json.dump(w, f, ensure_ascii=False, indent=1)
            f.write("\n")
        if a.reference:
            ref(os.path.join(a.reference, name))
        print(name, "messages", len(w["messages"]), "tasks", len(w["tasks"]), "seed files", len(w["seed_files"]))


if __name__ == "__main__":
    main()
