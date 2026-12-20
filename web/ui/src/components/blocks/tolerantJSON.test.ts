import { describe, expect, it } from "vitest";
import { sanitizeEChartsOption } from "../sanitizeEChartsOption";
import { tolerantJSON } from "./tolerantJSON";

// The slips a small model makes when it writes a chart's option as the
// JavaScript it has seen options written in, each read as the JSON it meant;
// and what is not a slip, which stays unread for the next step to deal with.
describe("a chart's option read as the JSON it meant", () => {
  const mended: [string, string, unknown][] = [
    ["comments outside strings, a URL inside one kept", `{
      // the title
      "title": {"text": "a // b", "link": "https://example.com/x"}, /* the end */
    }`, { title: { text: "a // b", link: "https://example.com/x" } }],
    ["commas after the last item", `{"data": [1, 2, 3,], "x": {"a": 1,},}`, { data: [1, 2, 3], x: { a: 1 } }],
    ["single-quoted strings, quotes inside", `{'name': 'it\\'s "fine"'}`, { name: `it's "fine"` }],
    ["keys without quotes", `{xAxis: {type: 'category', data: ['一', '二']}, $k: 1, _y2: 2}`, { xAxis: { type: "category", data: ["一", "二"] }, $k: 1, _y2: 2 }],
    ["numeric keys", `{1: 'a', 2.5: 'b'}`, { 1: "a", 2.5: "b" }],
    ["undefined, NaN and Infinity as null", `{"a": undefined, "b": NaN, "c": Infinity, "d": -Infinity, "e": [NaN]}`, { a: null, b: null, c: null, d: null, e: [null] }],
    ["numbers JavaScript writes", `{"a": .5, "b": +1, "c": 2., "d": 0x1F, "e": -1e3}`, { a: 0.5, b: 1, c: 2, d: 31, e: -1000 }],
    ["an option assigned, with a semicolon", `option = {"series": []};`, { series: [] }],
    ["a const option, and the call after it", `const option = {series: []};\nmyChart.setOption(option);`, { series: [] }],
    ["export default", `export default {series: []}`, { series: [] }],
    ["a fence nested inside the block", "```json\n{\"series\": []}\n```", { series: [] }],
    ["a byte order mark", "\uFEFF{\"series\": []}", { series: [] }],
    ["a formatter function dropped with its property", `{"label": {"show": true, "formatter": function (params) { return params.value + '}'; }}}`, { label: { show: true } }],
    ["an arrow function, with and without braces", `{"a": (p) => { return p.name }, "b": p => p.value + '%', "c": 1}`, { c: 1 }],
    ["an arrow function whose body ends in a comment with a comma in it", `{"a": p => p.value // , "b": 2\n, "c": 3}`, { c: 3 }],
    ["an arrow function whose body has a block comment and a string with a comma in it", `{"a": p => p.name /* , "b": 2 */ + ', ', "c": 3}`, { c: 3 }],
    ["an async arrow function", `{"a": async (x) => x, "b": 2}`, { b: 2 }],
    ["a method", `{tooltip: {formatter(params) { return '<b>' + params.name + '</b>' }, trigger: 'axis'}}`, { tooltip: { trigger: "axis" } }],
    ["a gradient made with new", `{"color": new echarts.graphic.LinearGradient(0, 0, 0, 1, [{offset: 0, color: '#fff'}]), "type": "bar"}`, { type: "bar" }],
    ["a template literal without placeholders", "{a: `{b}: {c}`}", { a: "{b}: {c}" }],
    ["escapes", `{"a": "line\\nnext\\t\\u4e2d\\x41"}`, { a: "line\nnext\t中A" }],
    ["a __proto__ key, as an own property", `{"__proto__": {"x": 1}}`, JSON.parse(`{"__proto__": {"x": 1}}`)],
  ];
  it.each(mended)("%s", (_, source, want) => {
    const json = tolerantJSON(source);
    expect(json).not.toBeNull();
    expect(JSON.parse(json!)).toEqual(want);
  });

  const unreadable: [string, string][] = [
    ["a missing closing brace", `{"series": [{"type": "bar"}]`],
    ["a missing comma", `{"a": 1 "b": 2}`],
    ["a variable", `{"series": [{"data": seriesData}]}`],
    ["an expression", `{"a": 1 + 2}`],
    ["a shorthand property", `{data}`],
    ["text after the value", `{"a": 1} 这是图表`],
    ["two values", `{"a": 1}{"b": 2}`],
    ["a template literal with a placeholder", "{a: `${x}`}"],
    ["an unclosed string", `{"a": "b}`],
    ["an unclosed comment", `{"a": 1} /* the end`],
    ["only code", `function () { return {} }`],
    ["prose", `抱歉，这里没有图表。`],
    ["a statement after the value other than the call", `option = {"a": 1}; console.log(option);`],
    ["nesting past the reader's depth", "[".repeat(5000) + "]".repeat(5000)],
    // Code inside an array cannot be dropped without moving every item after
    // it: a point of a series would be drawn at another's place.
    ["dates made with new in a series' data", `{"xAxis": {"type": "time"}, "series": [{"type": "line", "data": [[new Date(2024, 0, 1), 5], [new Date(2024, 0, 2), 7]]}]}`],
    ["a function in an array", `{"data": [1, function () { return 2 }, 3]}`],
    ["an arrow function in an array", `{"data": [1, (x) => x, 3]}`],
    ["an async function in an array", `{"data": [async () => 1]}`],
    ["a variable in an array", `{"data": [1, two, 3]}`],
    ["empty", "   "],
  ];
  it.each(unreadable)("leaves %s unread", (_, source) => {
    expect(tolerantJSON(source)).toBeNull();
  });

  // A value made with new is the author's data — a date, a number of some
  // kind — except where ECharts takes a gradient, which is how it looks:
  // dropped anywhere else, a table would lose a column and a chart a point's
  // value or an axis its range, and be drawn as if that were what was written.
  const valuesOfCode: [string, string][] = [
    ["a date made with new as a point's value", `{xAxis: {type: 'time'}, yAxis: {}, series: [{type: 'scatter', data: [{name: '发布', value: new Date(2024, 0, 1)}]}]}`],
    ["a date made with new as an axis's bound", `{xAxis: {type: 'time', min: new Date(2024, 0, 1)}, yAxis: {}, series: [{type: 'line', data: [['2024-01-02', 5]]}]}`],
    ["anything else made with new", `{"series": [{"type": "bar", "name": new String("销量")}]}`],
  ];
  it.each(valuesOfCode)("leaves %s unread", (_, source) => {
    expect(tolerantJSON(source)).toBeNull();
  });

  it("still drops a gradient where ECharts takes one: a colour, a background, a border", () => {
    const gradient = "new echarts.graphic.LinearGradient(0, 0, 0, 1, [{offset: 0, color: '#fff'}, {offset: 1, color: '#000'}])";
    const json = tolerantJSON(`{backgroundColor: ${gradient}, series: [{type: 'line', data: [1, 2], color: ${gradient}, lineStyle: {color: ${gradient}, width: 2}, areaStyle: {color: ${gradient}}, itemStyle: {borderColor: ${gradient}, borderWidth: 1}}]}`);
    expect(JSON.parse(json!)).toEqual({ series: [{ type: "line", data: [1, 2], lineStyle: { width: 2 }, areaStyle: {}, itemStyle: { borderWidth: 1 } }] });
  });

  it("gives the sanitizer JSON it accepts, and code nowhere", () => {
    const json = tolerantJSON(`option = {
      title: {text: '销量', left: 'center'},
      tooltip: {trigger: 'axis', formatter: function (p) { return p[0].name }},
      xAxis: {type: 'category', data: ['一月', '二月',]},
      yAxis: {type: 'value'},
      series: [{name: '销量', type: 'bar', data: [5, 20,], itemStyle: {color: new echarts.graphic.LinearGradient(0, 0, 0, 1, [])}}],
    };`);
    const sanitized = sanitizeEChartsOption(json!);
    expect(sanitized.ok).toBe(true);
    expect(json).not.toMatch(/function|=>|new /);
    expect(sanitized.ok && sanitized.option).toEqual({
      title: { text: "销量", left: "center" },
      tooltip: { trigger: "axis" },
      xAxis: { type: "category", data: ["一月", "二月"] },
      yAxis: { type: "value" },
      series: [{ name: "销量", type: "bar", data: [5, 20], itemStyle: {} }],
    });
  });
});

describe("a table's rows read as the JSON they meant", () => {
  // A table has no looks for code to have stood for: every cell is a value,
  // and one that is code — a date made with new, a function — is not dropped
  // with its column but left unread, for a model to write again.
  it("reads rows as an option is read", () => {
    expect(JSON.parse(tolerantJSON(`[{name: 'A', value: 1,}, {name: 'B', value: NaN}]`, "rows")!)).toEqual([{ name: "A", value: 1 }, { name: "B", value: null }]);
  });

  const unread: [string, string][] = [
    ["dates made with new", `[{date: new Date(2024, 0, 1), v: 1}, {date: new Date(2024, 0, 2), v: 2}]`],
    ["a function as a cell", `[{a: 1, b: function () { return 2 }}]`],
    ["an arrow function as a cell", `[{a: 1, b: () => 2}]`],
    ["a method as a cell", `[{a: 1, b() { return 2 }}]`],
    ["a gradient in a column named color", `[{name: 'A', color: new echarts.graphic.LinearGradient(0, 0, 0, 1, [])}]`],
    ["a date made with new in a columns-and-rows table", `{columns: ['日期', '值'], rows: [[new Date(2024, 0, 1), 1]]}`],
  ];
  it.each(unread)("leaves %s unread", (_, source) => {
    expect(tolerantJSON(source, "rows")).toBeNull();
  });
});
