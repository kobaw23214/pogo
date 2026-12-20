# 皮肤系统调研与设计

pogo Web UI 的多皮肤能力：8 套皮肤（2026-12-03 起，原为 15 套）、一个切换器、一层派生式 token。本文是调研结论 + 落地方案 + 取舍记录。

> **2026-12-03 修订：从 15 套到 8 套。** 下面“零”这一节是现状；第一到三节里关于 13 套借来的编辑器色板的内容是历史记录，保留是为了说明当时为什么那样做、后来为什么改。

## 零、现状：四个家族、八套皮肤（2026-12-03）

### 0.1 为什么改

15 套里有 13 套是借来的编辑器色板。在这个界面里量出来，它们彼此分不开：

- 9 套暗色里有 7 套，底色的色相挤在 258°–291°（都是偏紫的蓝灰）；
- 这些皮肤的强调色离自己的底色只有 1°–45°（同类色）：蓝灰上一点蓝；
- 编辑器色板的个性在语法高亮上，而这个界面大部分是正文，强调色又只在“进行中”的状态上出现。

对照口碑上以配色见长的色板，底色与招牌强调色的色相差（OKLCH）都在互补一带：

| 色板 | 底色 | 招牌强调色 | 色相差 |
|---|---|---|---|
| Cobalt2 | `#193549` | `#ffc600` | 154° |
| Shades of Purple | `#2d2b55` | `#fad000` | 171° |
| Ayu Mirage / Dark | `#1f2430` / `#0d1017` | `#ffcc66` / `#e6b450` | 176° / 175° |
| Kanagawa Wave / Lotus | `#1f1f28` / `#f2ecbc` | `#e6c384` / `#4d699b` | 157° / 160° |
| Solarized Light / Dark | `#fdf6e3` / `#002b36` | `#268bd2` / `#cb4b16` | 155° / 180° |
| Flexoki Light | `#fffcf0` | `#205ea6` | 160° |

### 0.2 现在的八套

| 家族 | 白天 | 夜里 | 底色 ↔ 强调色 |
|---|---|---|---|
| 自家（默认） | `paper` Paper：暖白 · 陶土 | `graphite` Graphite：暖黑 · 陶土 | 暖中性色，同类色，刻意安静；设计稿照它画 |
| 蓝 ↔ 金 | `porcelain` Porcelain：奶油白 · 钴蓝（172°） | `lantern` Lantern：深蓝 · 金（174°） | 白天纸是暖的一半、钴蓝是冷的一半；夜里对调 |
| 绿 ↔ 粉 | `lotus` Lotus：薄荷绿 · 莓红（161°） | `camellia` Camellia：松绿 · 粉（170°） | |
| 紫 ↔ 绿 | `wisteria` Wisteria：丁香紫 · 翠绿（136°） | `fig` Fig：茄紫 · 青柠（167°） | 紫的正对面是黄绿，在浅色纸上做不了按钮（够亮的青柠对纸只有 1.3:1），白天取旁边的翠绿 |

同一模式里，任何两套的底色色相至少差 60°、强调色至少差 40°（`theme.test.ts` 守着）。

### 0.3 让一对反差色好看而不吵的五条

1. **面积悬殊。** 底色只带一点点颜色（OKLCH 彩度 0.01–0.04）但占满窗口；强调色饱和但只占很小的面积：实心按钮、焦点环、链接、进行中的状态。
2. **明度错开。** 两个饱和的互补色在同一亮度上并排会“发颤”。白天强调色比纸暗将近 50 个明度点，夜里比底色亮 60 个左右。
3. **夜里不把强调色掺进底色。** 互补色一掺就发灰：金色掺两成进深蓝是暗橄榄色。夜间三套各有一个 `wash`（底色自己色相的亮色），当前行、选中文字、@Agent 药丸这些浅底从它调出，强调色做上面的字。白天纸占的比重太小，不存在这个问题（钴蓝掺进奶油白是干净的浅蓝）。
4. **状态色给强调色让路。** 强调色是金，警告就挪到橙（Lantern）；是粉，危险就挪到朱红（Lotus、Camellia）；是青柠，成功就挪到蓝绿、警告挪到琥珀（Fig）。危险和警告离强调色至少 30°。
5. **字也站在一对里。** 夜间皮肤的正文偏向强调色那一侧（深蓝上是象牙白），白天皮肤的正文是底色那一侧的深色（奶油纸上是蓝黑）。

### 0.4 跟着改的三处机制

- **实心按钮。** 自家两套照设计稿的规矩：实心按钮是墨色，强调色只给“进行中”。成对的六套把强调色用在实心按钮上（`themes.ts` 的 `pair()`，即 `ThemeSeed.solid = accent`）——强调色是这套皮肤的一半，得在没有东西在跑的时候也看得见。按钮上的字由 `readable()` 选：白字够 4.5:1 就用白字，否则用近黑。
- **浅底的来源。** `ThemeSeed.wash`（可选），见上面第 3 条。
- **旧选择的去向。** 浏览器里存着已下线皮肤名的，读成接替它的那一套（`themes.ts` 的 `RETIRED_SKINS`，按底色最接近、同一模式来配），不会掉回默认、也不会开始跟随系统。

切换器第二行原来写出处（“Catppuccin”），现在写这套皮肤的两种颜色（“深蓝 · 金”），八种语言各有一份（`theme.pair.<id>`）。

取舍：不再有“在 Nord 里干活的人，agent 也是 Nord”这层照顾。要加回某一套，得同时满足 0.2 末尾那两条距离，并在八种语言里写出它的两种颜色。

代码位置：

| 文件 | 作用 |
|---|---|
| `web/ui/src/theme/color.ts` | 颜色运算（parse / mix / alpha / luminance / readable） |
| `web/ui/src/theme/build.ts` | `ThemeSeed` → 完整 token 集（约 101 个变量，2026-08 快照） |
| `web/ui/src/theme/themes.ts` | 8 套皮肤的种子色板 + 默认皮肤 + 四个家族（`THEME_FAMILY_SEEDS`）+ 已下线皮肤的去向 |
| `web/ui/src/theme/index.ts` | 应用 / 持久化 / 跟随系统或固定一侧 / 家族 / 不保存的预览 / `themeVersion` |
| `web/ui/src/components/ThemePicker.vue` | 切换器（语言按钮旁）：先选外观，再选家族 |
| `web/ui/src/styles.scss` | 结构性 token + 首帧兜底（Paper） |

---

### 0.5 怎么选：先选外观，再选家族（2026-12-03 晚）

原来的切换器是八个专有名词排成两组，而且选过一次就再也回不到“跟随系统”。现在是两个小决定：

1. **外观**：跟随系统、亮色、暗色。没选过的浏览器跟随系统；选了亮色或暗色就固定在那一侧。
2. **配色**：四个家族之一。每个家族是一套白天的皮肤和它夜里的那一套，所以跟随系统时穿的是一对，各在各的时候出现；固定在一侧时换家族，换的是那一侧的那一套。

每个家族画成一张小预览（侧栏、内容区、一条请求、两行回答、强调色、实心按钮），跟随系统时一左一右画出白天和夜里。下面是名字（专有名词，不翻译）和这套皮肤的两种颜色（跟着界面语言）。鼠标或键盘焦点停在一个家族上，整页先换成它看看，移开就换回来；点一下或按回车才算选定。

浏览器里记两样东西：

| 键 | 什么时候有 | 意思 |
|---|---|---|
| `pogo:theme` | 固定在一侧时 | 固定的那套皮肤的 id；和以前的意思一样，所以旧记录照常生效 |
| `pogo:theme-family` | 选过家族之后 | 跟随系统时穿哪个家族；没有就是第一个（Paper / Graphite） |

家族单独用一个键，是为了退回旧版本时不出错：旧版本只认 `pogo:theme`，没有它就按默认的一对跟随系统。命令面板里的“切换皮肤”多了一项“跟随系统”；在那里点名一套皮肤，就是固定到它。

状态和记录的规矩由 `theme/appearance.test.ts` 管着。

## 一、调研：主流开发工具皮肤在做什么

### 1.1 两类不同的“主题”

调研中最关键的一条区分，直接决定了后面的方案形态：

| | 编辑器主题（Nord / Gruvbox / Catppuccin…） | 产品主题（ChatGPT / Claude / Linear） |
|---|---|---|
| 目标 | 让**代码语法**可读、久看不累 | 让**界面层级**清晰、品牌可识别 |
| 色板规模 | 15～26 色（含 ANSI 16 色语义槽） | 2～3 个中性面 + 1 个强调色 |
| 中性色 | 3～6 阶背景 + 3 阶前景 | 依赖阴影与留白，而非多阶灰 |
| 强调色 | 多个（每种语法一个） | 一个，且只用于“活着的状态” |

pogo 的界面既有大段对话正文（产品形态），又有代码块、diff、终端输出（编辑器形态）。所以方案必须两者兼顾：**界面层级按产品主题的规矩来（少色、靠面区分），语法/终端按编辑器主题的规矩来（色板槽位齐全）**。

### 1.2 被广泛采用的色板（本次全部实地取值）

以下 hex 均取自上游官方来源，非二手整理：

| 家族 | 作者 | 取值来源 | 特征 |
|---|---|---|---|
| Catppuccin (Latte/Mocha) | 社区 | `catppuccin.com/palette` | 4 flavour × 26 色，语义命名规范（base/mantle/crust、text/subtext/overlay/surface），是当下最工程化的色板 |
| Rosé Pine (Base/Moon/Dawn) | Rosé Pine | `rosepinetheme.com/palette` | 15 色，无绿色；命名走意象（love/gold/rose/pine/foam/iris） |
| Everforest (Light/Dark) | sainnhe | `sainnhe/everforest` `palette.md` | 绿系护眼，背景分 hard/medium/soft 三档对比度 |
| Nord | Arctic Ice Studio | `nordtheme.com` | 16 色四组（Polar Night / Snow Storm / Frost / Aurora），冷蓝 |
| Tokyo Night | enkia / folke | `folke/tokyonight.nvim` | 深靛底 + 电蓝/紫霓虹 |
| Gruvbox | morhetz | `morhetz/gruvbox` | 复古暖棕 + 高饱和黄橙，soft/bright 双 ramp |
| Dracula | Dracula | draculatheme.com | 紫粉高饱和，辨识度最高 |
| Solarized | Ethan Schoonover | 官方定义 | 唯一按 CIELAB 精算的色板，base03…base3 亮度等距 |
| One Dark | Atom | Atom / One Dark Pro | 事实上的“默认深色” |
| Primer | GitHub | `primer/primitives` | canvas/fg/border/accent 语义分层，最中性 |

### 1.3 三个共同规律（方案直接采纳）

1. **背景至少两层。** 每个家族都区分“编辑区”和“侧栏/面板”（base/mantle、bg0/bg_dim、canvas.default/canvas.subtle）。层级不靠边框，靠面。
2. **强调色与语义色分离。** 语法高亮的红 ≠ 报错的红。Rosé Pine 没有绿，就不硬造一个绿。
3. **亮色版不是暗色版取反。** Solarized 和 Everforest 的亮/暗两版各自独立调过；机械反色一定翻车（对比度与色相偏移都不守恒）。

---

## 二、设计：为什么是“12 色种子 + 派生”

### 2.1 问题规模

界面真正消费的 token 约 101 个（2026-08 快照，按 `build.ts` 返回键计数）：6 阶 fill、7 阶 border、5 阶文字、6 组语义色（primary / success / warning / danger / error / info）× 7 阶 ramp、阴影、focus ring、终端面、6 个语法色、4 个图表色。

15 套皮肤 × 101 = **约 1500 个色值**。手写的后果不是累，是**漂移**：某套皮肤的 hover 面与静息面差 4%，另一套差 9%，于是界面在部分皮肤里显得“有点坏”，而没人能指出坏在哪。

### 2.2 方案

每套皮肤只声明 12 个颜色 + 2 个面：

```ts
{ id, name, mode, origin,
  page, canvas,          // 外壳面 / 内容面
  ink, muted,            // 主文字 / 次文字
  accent, success, warning, danger, violet,
  solid?, term }         // 主操作实色 / 终端面
```

其余全部由 `buildTokens()` 用统一比例派生：

```
fill      canvas → ink   2 / 4 / 6 / 9 / 13 / 18 %
border    canvas → ink   9 / 14 / 20 / 28 / 34 / 42 / 50 %
text      ink · ink→canvas 15% · muted · muted→canvas 30% · 50%
ramp      color → canvas 30 / 50 / 70 / 80 / 90 %   (Element 的 light-3…light-9；暗色皮肤的 light-9 实为 86%)
```

**关键一点：派生默认朝 `canvas` 混，不朝白色混。** 这是一条公式同时服务亮/暗皮肤的原因——在暗底上，同样的 4% 混合得到的是“抬升一层的面”，而不是被冲淡的灰。Element Plus 的 `light-N` 官方语义是“向白色靠 N/10”，在亮色皮肤下二者等价，在暗色皮肤下只有朝 canvas 混才讲得通。

例外只有四处，各自有理由（`build.ts:96,107,181-198`）：ramp 的 `dark-2` 朝白（暗色皮肤）/黑（亮色皮肤）压 14%——Element 的 `dark-2` 语义本来就是“加深”；`solidHover` 恒朝白混 16%——hover 的通用隐喻是提亮，与底无关；tooltip 是浮在未知表面上的 chip，亮色皮肤下反转为近黑底（朝黑混）而不是共享任何一个面；语法色在亮色皮肤下朝 `ink` 压 12%——原色板的强调色常按自家暗色版调过，落在纸上偏浅。

单元测试 `theme.test.ts` 钉住了这套派生的三条不变量：每套皮肤 token 集合完全一致（不可能漏 token）、主文字比次文字离 canvas 更远、`mode` 与 canvas 实测亮度一致。

### 2.3 沿用 sRGB 而非 OKLCH

OKLCH 混得更均匀，但这 13 套借来的色板全部是作者在 sRGB 里手调的。用感知空间插值会把派生台阶推离家族自身的 ramp——目标是“像 Nord”，不是“像 Nord 的正确插值”。唯一需要客观判断的地方（实色按钮上放什么颜色的字）用 WCAG 相对亮度算，那本来就是 sRGB 定义。

---

## 三、15 套皮肤（历史：2026-12-03 之前）

亮色 6 套：

| id | 名称 | 来源 | 取值要点 |
|---|---|---|---|
| `paper` | Paper | pogo | 暖纸 + 陶土强调色，默认皮肤 |
| `primer-light` | Primer Light | GitHub Primer | 最中性；截图不想带风格时用它 |
| `latte` | Catppuccin Latte | Catppuccin | base 作内容面、mantle 作外壳；text/subtext0 |
| `rose-pine-dawn` | Rosé Pine Dawn | Rosé Pine | Iris 作强调色（Love 必须留给“危险”） |
| `everforest-light` | Everforest Light | sainnhe | medium 档；绿色是家族签名，占强调位 |
| `solarized-light` | Solarized Light | Schoonover | base3/base2/base01/base1 原样 |

暗色 9 套：

| id | 名称 | 来源 | 取值要点 |
|---|---|---|---|
| `graphite` | Graphite | pogo | Paper 的夜面，系统偏好暗色时的默认 |
| `mocha` | Catppuccin Mocha | Catppuccin | Mauve 强调，crust 作终端面 |
| `tokyo-night` | Tokyo Night | enkia/folke | muted 抬离 `comment` |
| `nord` | Nord | Arctic Ice Studio | nord0 作内容面，外壳压暗一档 |
| `gruvbox-dark` | Gruvbox Dark | morhetz | dark0 / dark0_hard，bright ramp |
| `rose-pine` | Rosé Pine | Rosé Pine | base 内容面、surface 外壳 |
| `dracula` | Dracula | Dracula | warning 用 orange，非 `#f1fa8c` |
| `one-dark` | One Dark | Atom | ink 比 `#abb2bf` 更亮 |
| `primer-dark` | Primer Dark | GitHub Primer | canvas.default / subtle / inset |

### 三处刻意偏离原色板（都是因为“界面 ≠ 编辑器”）

1. **次要文字不用 comment 色。** Tokyo Night `#565f89`、Dracula `#6272a4` 是为“退到代码后面”调的；同一个色值放到 UI 标签上就不是安静而是读不出来。两者都抬亮了。
2. **强调色不占用语义红。** Rosé Pine 的 Love 是家族红，而界面需要一个稳定表示“销毁性操作”的红，所以 Dawn/Base 都改用 Iris 作强调色。同理 Rosé Pine 没有绿，success 由 Foam（青）承担，而不是外借一个绿。
3. **One Dark 的 ink 提亮。** `#abb2bf` 是小字号代码前景，作为正文主色低于段落所需对比度。

这些都在 `themes.ts` 的注释里逐条写明了原因。

---

## 四、跨皮肤的四个硬骨头

派生 token 解决的是 CSS 消费者。真正的风险在**不读 CSS 变量**的地方——它们在暗色皮肤下会原形毕露。

| 位置 | 原状 | 处理 |
|---|---|---|
| 终端输出块（CodeBlock / ToolCall / ShellPanel） | 硬编码 `#1e1f22` | `--pg-term-bg/fg/line/fill`；**每套皮肤都是暗的**，亮色皮肤借用本家族的暗色面（Solarized Light 的输出块就是 Solarized Dark，Latte 借 Mocha） |
| 语法高亮 6 色 | 硬编码 GitHub 亮色系 | 映射到皮肤已声明的语义色（string→success、keyword→danger、type→violet、func→warning、number→accent、comment→muted），亮色皮肤再朝 ink 压 12% |
| xterm.js | canvas 渲染，读不到 CSS 变量 | `cssVar()` 取真实色值传入；`watch(themeVersion)` 原地换主题，**保留 scrollback** |
| Mermaid | 颜色被写进产出的 SVG | themeVariables 全部取自 token；换皮肤时 `resetMermaidTheme()` + 重新 render；暗色皮肤下跳过“提亮深色填充”那一步（否则每个节点会被漂白成浮在暗底上的浅块） |

另外 ANSI 16 色保持固定，不跟皮肤走：那是**程序自己输出的语义色**，皮肤改写它就等于改写了程序说的话，而不是改外观。所有终端面都是暗的，这套 ramp 在每套皮肤下都可读。

---

## 五、切换器与状态

- 位置：侧栏底部，**语言按钮左侧**。两者都是“关于这个窗口”的偏好，而非会话事实，所以放在一起；侧栏收起时在图标栏里同样紧邻语言图标。
- 按钮本身就是当前皮肤的三色样本（外壳 / 内容 / 强调），而不是一个油漆桶图标——`Nord` 这个词在你见过它之前没有信息量。
- 列表按亮/暗分组，每行三色样本 + 名称 + **来源署名**（Catppuccin、morhetz、GitHub Primer…）。借来的色板在 UI 里署名，成本为零。
- 持久化：`localStorage["pogo:theme"]`。
- 首次访问跟随 `prefers-color-scheme`（亮 → Paper，暗 → Graphite），并且**在用户没有明确选择之前持续跟随**系统切换。`applyTheme(id, persist)` 的第二个参数就是为此存在：跟随路径不写 localStorage，否则“跟随”会被自己第一次跟随的结果永久钉死。
- 应用时机：`main.ts` 里 mount 之前。若放到组件 `onMounted`，暗色皮肤会先闪一帧亮色。

---

## 六、已知边界

1. **`styles.scss` 里的 Paper 兜底与 `themes.ts` 的 Paper 种子重复。** 前者是脚本执行前的首帧兜底，两份值需要一起改。可以在构建期生成消除重复，但为一份 30 行的兜底引入构建步骤不划算。
2. **已渲染的 Mermaid 图**在换皮肤时会重新 render（有一次闪烁），这是 SVG 内联颜色的必然结果。
3. **对比度未做 WCAG 断言。** 部分原色板（Solarized、Rosé Pine）本身就是刻意低对比的，硬性断言会把它们判死。测试只钉方向性不变量（主文字必须比次文字离底更远等）。
4. **diff 加/减底色不再沿用 `--el-color-success/danger-light-9`。** 两个 diff 组件现用 `color-mix(in srgb, var(--el-color-success/danger) 12%, transparent)` 由基色现算底色，文字色为 `color-mix(基色 80%, black)`（`DiffView.vue`、`SideBySideDiff.vue`）。color-mix 在亮/暗皮肤下都成立，这条边界已不存在，也不需要给种子加 `diffAdd/diffDel` 字段。

---

## 七、加一套皮肤要做什么

往 `THEME_SEEDS` 里加一条 12 色种子即可，无需碰任何组件：

```ts
{
  id: "kanagawa", name: "Kanagawa", mode: "dark", origin: "rebelot",
  page: "#16161d", canvas: "#1f1f28",
  ink: "#dcd7ba", muted: "#9a9a8f",
  accent: "#7e9cd8", success: "#98bb6c", warning: "#ffa066",
  danger: "#e46876", violet: "#957fb8",
  term: { bg: "#16161d", fg: "#dcd7ba" },
}
```

`theme.test.ts` 会自动把它纳入全部不变量检查（token 完整性、模式与亮度一致、终端面必须够暗、实色按钮标签必须可读）。
