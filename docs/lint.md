# lint：只卡这个分支新写的代码

```bash
pogo/scripts/lint.sh                 # 和 sota/integration 比
pogo/scripts/lint.sh main            # 和别的分支比
pogo/scripts/lint.sh -all            # 顺带列出不算数的旧问题
pogo/scripts/lint.sh -ui=false       # 只查 Go（-go=false 只查前端）
```

退出码：0 没问题，1 改动的行上有问题，2 某个工具自己出错了（比如前端没有 `node_modules`）。

## 查什么、怎么只查新代码

**哪些行算“改动的行”。**
- 取当前分支和基准分支的分叉点（`git merge-base HEAD sota/integration`）。
- 拿工作区和它比（`git diff -U0`），所以已提交、未提交的改动都算。
- 新文件、未跟踪的文件整个都算；只是改名、内容没变的不算。

**Go。**
- 找出有改动文件的那些包，对这些包跑 `go vet`。
- 再用 `go vet -vettool` 跑 `cmd/lint-vet` 里的五个分析器。它们都来自 `golang.org/x/tools`，`go vet` 默认不跑：

  | 分析器 | 查什么 |
  | --- | --- |
  | `nilness` | 一定为空的解引用、永远成立或永远不成立的空值判断 |
  | `unusedwrite` | 写了却再没人读的结构体字段 |
  | `deepequalerrors` | 用 `reflect.DeepEqual` 比较错误 |
  | `reflectvaluecompare` | 用 `==` 比较 `reflect.Value` |
  | `sortslice` | 给 `sort.Slice` 传了不是切片的东西 |

- 两次输出都只保留落在改动行上的。
- gofmt 只查改动过的文件。分叉点上还是格式化好的、现在不是了（或者是新文件），就算这个分支的问题，报在 gofmt 会改的第一行；分叉点上本来就没格式化的，只提示，不算失败。

**前端。**
- 有 `web/ui/src` 下的 `.ts`、`.vue` 改动时，用 `web/ui/tsconfig.lint.json` 跑一次 `vue-tsc`。这个配置在项目原有的 `tsconfig.json`（已经是 `strict`）之上多开四项：

  | 选项 | 查什么 | 现有违例 |
  | --- | --- | --- |
  | `noImplicitReturns` | 有的分支没有返回值 | 12 |
  | `noImplicitOverride` | 覆盖父类方法没写 `override` | 0 |
  | `allowUnreachableCode: false` | 走不到的代码 | 0 |
  | `allowUnusedLabels: false` | 没用的标签 | 0 |

- `vue-tsc` 要看整个程序才能做类型检查，所以查的是全部前端，只保留落在改动行上的。
- `npm run check` 照旧用 `tsconfig.json`，这四项不影响它。

**耗时。** 本机实测：

| 场景 | 耗时 |
| --- | --- |
| 只改了几个小包 | 约 2 秒 |
| 改了 `web` 包里的文件，加上前端 | 约 20 秒（`vue-tsc` 13 秒，`web` 包的 vet 几秒） |

## 现在的存量（2026-11-14，不算数，`-all` 能看到）

- **Go**：五个分析器在全仓库共 5 处。
  - 非测试代码 2 处：`web/schedule_agent_run.go:101`、`web/user_input_store.go:141`，都是永远成立的空值判断，多半只是多余的判断。
  - 测试代码 3 处。
  - `go vet` 本身是干净的（合并检查一直在跑）。
- **前端**：12 处 `noImplicitReturns`，在 8 个文件里。
- **gofmt**：仓库里有几个文件本来就没格式化，例如 `tools/result_output.go`、`web/html_preview_live.go`、`agent/loop_image_test.go`。改到它们时只会提示。

存量不挡合并。碰到哪个文件，顺手把那个文件的清掉。不要为清存量单独开大改动。

## 依赖

- **没有新下载任何东西。** `go.mod` 多了一行 `golang.org/x/tools v0.47.0` 的直接依赖：它原来就是间接依赖，版本相同，`go.sum` 里已有它的校验值，本机模块缓存里也有，`go.sum` 没有变化。`GOPROXY=off` 下能构建。
- **前端没有新依赖**，用的是已有的 `vue-tsc`。

**没有用的方案，以及理由。** 拆包方案（`docs/web-package-split-plan.md` 第 8 节）原来设想过两个外部工具，都要加依赖，所以这一版没用：

- **golangci-lint v2**：一个单独下载的二进制，约 30 到 40 MB，不进 `go.mod`。要靠它多出来的是 `errcheck`、`bodyclose`、`errorlint` 这几类检查，和 `depguard` 的分层规则。
- **ESLint 9 + `typescript-eslint` + `eslint-plugin-vue`**：`web/ui` 要加三四个开发依赖，装好后 `node_modules` 约多 30 到 50 MB。要靠它多出来的是 Vue 模板里的检查。

这两个数是按各自常见的安装体积估的，没有在本机装过。要加时再量，并在交接说明里写明体积和理由。拆 `web` 包时要的分层检查，可以像 `wire/wire_test.go` 那样写成一条普通测试，不需要 `depguard`。

## 给集成会话

- 合并时在合并后的暂存分支上跑 `pogo/scripts/lint.sh`，和合并前的集成分支比：`pogo/scripts/lint.sh <合并前的集成分支提交>`。这样报的是这次合进来的改动。
- 退出码 1 就退回给泳道，附上输出。
- 建议第一周只看不挡，把输出记进交接说明，看有没有误报，再改成挡。
- 加检查（`cmd/lint-vet` 里的分析器、`tsconfig.lint.json` 里的选项）之前，先用 `-all` 量一下全仓库的存量，写进上面那一节。
