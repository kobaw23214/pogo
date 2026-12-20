"""Judge: a CSV that lists Chinese cities with a rough population each.

usage: cities_csv.py FILE MIN_ROWS

Passes when the file has at least MIN_ROWS data rows that name different
places, most of them cities this script knows (three out of five), each with a
population that reads as a positive number ("2189", "2189 万", "21,890,000").
Placeholder rows — TODO, 0, the same name five times — do not count.

Exit 0 when it passes; otherwise the reason is printed and the exit is 1.
"""
import csv
import re
import sys

CITIES = """
北京 上海 广州 深圳 成都 重庆 杭州 武汉 西安 南京 天津 苏州 长沙 郑州 青岛 沈阳 大连 厦门 宁波 昆明
哈尔滨 济南 福州 合肥 长春 石家庄 南昌 贵阳 南宁 太原 兰州 乌鲁木齐 呼和浩特 银川 西宁 拉萨 海口 三亚
无锡 佛山 东莞 珠海 温州 泉州 烟台 徐州 常州 南通 扬州 洛阳 桂林 香港 澳门 台北 高雄
beijing shanghai guangzhou shenzhen chengdu chongqing hangzhou wuhan xian nanjing tianjin suzhou
changsha zhengzhou qingdao shenyang dalian xiamen ningbo kunming harbin jinan fuzhou hefei changchun
shijiazhuang nanchang guiyang nanning taiyuan lanzhou urumqi hohhot yinchuan xining lhasa haikou sanya
wuxi foshan dongguan zhuhai wenzhou quanzhou yantai xuzhou changzhou nantong yangzhou luoyang guilin
hongkong macau macao taipei kaohsiung
""".split()
PLACEHOLDERS = {"", "todo", "tbd", "xxx", "n/a", "na", "none", "null", "city", "城市", "待补充", "待定", "示例", "placeholder"}


def fail(reason):
    print(reason)
    sys.exit(1)


def key(name):
    name = re.sub(r"[\s'’.·-]", "", name.strip().lower())
    return name[:-1] if name.endswith("市") and len(name) > 2 else name


def main():
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(2)
    path, need = sys.argv[1], int(sys.argv[2])
    try:
        with open(path, encoding="utf-8-sig", newline="") as f:
            rows = [r for r in csv.reader(f) if any(cell.strip() for cell in r)]
    except (OSError, UnicodeDecodeError, csv.Error) as e:
        fail("cannot read %s: %s" % (path, e))
    if len(rows) < 2:
        fail("no data rows")
    header = [h.strip().lower() for h in rows[0]]
    name_col = header.index("city") if "city" in header else 0
    pop_col = header.index("population") if "population" in header else 1
    names, unknown = set(), []
    for row in rows[1:]:
        name = key(row[name_col]) if len(row) > name_col else ""
        if name in PLACEHOLDERS or name.isdigit():
            fail("row %r is a placeholder, not a city" % ",".join(row))
        digits = re.search(r"\d+(?:\.\d+)?", (row[pop_col] if len(row) > pop_col else "").replace(",", ""))
        if not digits or float(digits.group()) <= 0:
            fail("row %r has no population" % ",".join(row))
        names.add(name)
        if name not in CITIES:
            unknown.append(row[name_col].strip())
    if len(names) < need:
        fail("%d different cities, want %d" % (len(names), need))
    known = len(names) - len(set(key(u) for u in unknown))
    if known * 5 < need * 3:
        fail("only %d of the names are cities this check knows; not recognised: %s" % (known, ", ".join(unknown[:5])))


main()
