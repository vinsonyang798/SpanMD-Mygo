# MyGo 与第三方库实战坑位避坑指南（含已证伪路径记录）

> 本文汇总 Spike 1–6 一手源码审计与实机/无头测试验证出来的 **6 个必防框架与渲染陷阱** 以及 **2 条已证伪淘汰技术路径**，避免后续 Phase G1–G4 重复踩坑或重调研。权威对照：[`SPEC-MYGO.md` §6](../../../../docs/spec/SPEC-MYGO.md#L451-L463) · [`mygo-pure-go-spike-report.md`](../../../../docs/research/mygo-pure-go-spike-report.md)。

## 1. 必守 6 大框架与渲染坑位清单

### Pitfall 1：`mygo` `Painter.Icon` 对含 `<text>` 的 SVG 永久死锁（红线 `I6`）
- **触发条件**：对任何含有 `<text>` 元素的 SVG（包括 Tier 1 CJK 槽位公式、Mermaid 图表、Plan B MathJax）调用 `ui.Icon` 或 `Painter.Icon`。
- **一手根因**：`mygo@v1.0.0-beta.10` `ui/image.go:826`（`Painter.Icon`）在调用 `sys.Mask(...)` 时持有 `text.System.mu` 互斥锁，随后执行 `doc.Draw` → `svgFonts.Measure` → `text.System.Shape` 试图重入同一把不可重入锁 `sys.mu`，导致 goroutine 永久死锁。
- **强制规避**：全项目封禁对含 `<text>` SVG 调用 `Icon()`；全链路统一走 `WithExplicitColor(svg, fgHex)` + `ui.Image` / `p.Image(..., ui.Contain)`。
- **回归护栏**：L1 必跑 `TestDarkThemeVisualBaselineAndNoDeadlock` 携带 **`15s` 超时看门狗** 覆盖全量 `<text>` SVG 与 Mermaid。

### Pitfall 2：暗色主题 `currentColor` 退黑隐身 & `*ui.SVG` 就地着色覆写
- **触发条件**：在自定义 `markdown.InlineObject.Draw` 回调中直接调用 `p.Image(curDoc, r, ui.Contain)`（SVG 内含 `fill="currentColor"`），或对同一 `*ui.SVG` 实例按两种不同颜色着色。
- **一手根因**：`mygo/ui/image.go:410` 仅对声明式 `ui.Image` 填充 `p.imageCurrent`，自定义绘制中 `currentColor` 会退化为 `#000000` 在暗色画布隐身；且同一 `*ui.SVG` 的渲染图片 `e.pictures` 缓存会被二次着色就地覆盖。
- **强制规避**：在 `RenderBridge` 内统一调用 `render.WithExplicitColor(svgBytes, fgHex)` 生成主题前景色 SVG，并以 **`(hash, display, fgHex)`** 为键隔离缓存 `*ui.SVG` 句柄。
- **回归护栏**：暗色无头画布 `#0D1117` 像素断言：公式正文亮像素（`R,G,B > 170`）与 `\textcolor{#ff6b6b}` 红像素均须 `> 0`。

### Pitfall 3：`editor.State.Select(...)` 静默不刷新 `LivePreview`
- **触发条件**：通过代码调用 `st.Select(start, end)` 进行程序化光标/选区移动（文件打开恢复、搜索 `NextMatch`、大纲跳转、`LivePreview` 块切换）。
- **一手根因**：`mygo@v1.0.0-beta.10` `editor.State.Select` 仅更新内部选区字段，**不会触发 `ed.update()` / `notifyChanges()`**（而真实键盘/鼠标输入会触发），导致依赖 `st.Selections()` 的 `ui.Effect` 毫无反应。
- **强制规避**：严禁业务代码直接调用 `st.Select`，一律收口至 `EditorController.SelectAndRefresh(start, end)`（强绑定 `st.Select(...)` 后紧跟 `st.Refresh()`）。
- **回归护栏**：`TestParserDrivenLivePreviewTester` 验证程序化与键盘步进下标题/加粗/代码围栏立即展开与折叠。

### Pitfall 4：`editor.Block` 内表格单元格使用 `Width(0)+Grow(1)` 高度膨胀至 `~760 px`
- **触发条件**：在 `LivePreview` 的 `editor.Block` 内嵌入 Markdown 表格时沿用自适应写法 `style.Width(0)` + `style.Grow(1)`。
- **一手根因**：`editor.Block` 内部通过 `MeasureWithin(p.rect.W, 1e30)` 测算高度；单元格最小宽归零后在窄测量中纵向逐字折行，导致本应 **`102.8 px`** 的表格被测高为 **`760 px`**，出现约 600 px 底部空白。
- **强制规避**：`internal/doc` 中所有 `editor.Block` 表格严格依据容器有效宽度采用固定百分比/像素列宽，禁用 `Width(0) + Grow(1)`。
- **回归护栏**：L1/L2 比较 `LivePreview` 表格 `Block` 边界高度与 `markdown.View` 原生高度，断言偏差在合理范围（`~100–130 px`）。

### Pitfall 5：`ui.Dynamic` 切模式丢焦点 & 隐藏 Hyprland 工作区 `idle` 停止推送帧回调
- **触发条件**：
  1. `Ctrl+Shift+E` 通过 `ui.Dynamic` 从 `Split` 切到 `Read` 时销毁原获焦 `editor.View`，若 `Read` 视图无聚焦包装容器，窗口级 `Column.OnKey` 会收不到下一次快捷键；
  2. 在 `hypruse` 不可见后台工作区 `99` 上，MyGo 首轮 5 帧之后合成器不再返还展示回调，`idle` 超时停帧（`h.deferred` 未清零，`present 0.0`），此时仅调外部 `hypruse screenshot` 会截到旧帧。
- **强制规避**：
  1. 全部全局快捷键挂载到 Window / 应用菜单栏（Menu Shortcuts），切换模式后各视图根容器主动 `.Focus()`；
  2. L2/L3 自动化验证、截图与 `spmdctl capture` 之前必须先走 `plugins/automation` 的 `Settle()` 或 `spmdctl action window.force_repaint`（`Ctrl/Cmd+Shift+R`）。

### Pitfall 6：`ShapeText` 修剪末尾空格 & `gomathgo` `<mrow>` 边框配色取值位置
- **触发条件**：
  1. 对 `\text{速度 }` 调用 `ui.Context.ShapeText` 测宽时，`速度` 紧贴右侧 `v` 无间隔；
  2. Tier 1 槽位只把 `mathcolor="#faXXXX"` 写在 `<mrow style="border-top:0.05em solid...">` 内部，生成 `rect` 的 `fill` 不带哨兵色从而无法匹配注入点。
- **一手根因**：MyGo `ShapeText` 会默认修剪末尾空白字符；`gomathgo/internal/layout/layout.go:288` 绘制 `<mrow style="...">` 上边框装饰矩形时取的是父上下文色 `c.color`，而非该 `<mrow>` 自身属性。
- **强制规避**：
  1. Pass 2 凡槽位文本以 `' '` 或 `'\u00A0'` 结尾时，宽度强制叠加 **`+0.25em`** 补偿（实测与 EAW 估算仅差 `0.77 px`）；
  2. Pass 3 必须用外层 `<mstyle mathcolor="#faXXXX">` 包裹 `<mrow style="border-top:0.05em solid;padding-top:0.1em"><mspace .../></mrow>`。

### Pitfall 7：热路径循环调 `editor.Snapshot.LineOf` 触发 `rope.Summarize` 全符文重扫（29 ms 瓶颈）
- **触发条件**：在 AST 派生态刷新（大纲行号、分栏 `BlockSpan` 行区间、`ClampByte`）中按块/按标题频繁调用 `snap.LineOf(offset)` 或 `snap.Line(i)`。
- **一手根因**：`mygo@v1.0.0-beta.10` `rope.Prefix(offset)` 每次均重新遍历块统计 UTF-8 `CountRunes`（实测 200 KB 文档 ~7,000 次调用占用 `97%` CPU / `28.5 ms`）。
- **强制规避**：对非递减字节偏移使用单遍增量游标 `advanceLineCursor` + AVX2 `strings.Count(src[prev:target], "\n")`（`0 allocs`，200 KB 耗时仅数十微秒）；字节边界夹紧用 4 字节栈缓冲 `snap.Chunks(max(0,off-3), off+1, ...)`。

### Pitfall 8：`Buffer.EditRemote` 跨行插入时 `lineEnds.made` 沿用后继行尾（`MIXED` 边界）
- **触发条件**：向含混合行尾的 `editor.Buffer` 用 `EditRemote` 提交跨完整行尾（包含 `\r\n` + 后面 `\n` 行）的整行替换时，`lineEnds.made()`（`ui/editor/lineends.go:133`）会忽略 `own` 而读取 `e.at(endLine)`。
- **强制规避**：外部热重载diff切片对含尾换行的替换块收敛至末换行符之前（`endOff--` 并剥离替换末行尾符），避免跨越邻行尾；写盘一律调 `SerializedBytes()`/`Buffer.WriteTo`，`MIXED` 文件未修改行严格保持原始换行字节。

---

## 2. 已证伪与已淘汰技术路径档案（Do Not Re-Investigate）

| 被淘汰技术路径 | 实测版本与实证结论 | 弃用理由总结 |
| :--- | :--- | :--- |
| **`wazero` + `fastschema/qjs` (`qjs.wasm`)** | `qjs@v0.0.6` (`0.99 MiB`) + `wazero v1.12.0` / `v1.9.0` | ① 与 `wazero v1.12.0` 跨 Store `TypeIDs` 报 `signature mismatch`（需降级 `v1.9.0`）；② 反汇编确认 `qjs.wasm` 数据段止于 `0x17a62`、`__stack_pointer=0x28620`，**C 栈仅 `64 KiB`**：`\begin{aligned}` 触发 `invalid array length` / `out of bounds memory access` panic，`\color` 报 `out of memory in regexp execution`，调小 `MaxStackSize` 连 bundle 初始化也溢出 |
| **`odvcencio/gotreesitter` (`markdown`)** | `v0.59.0` | 默认引入 **`+9.42 MiB`** 体积（开启 `grammar_subset_markdown` 仍占 **`+6.30 MiB`**），且 200 KB 文档冷解析耗时 **`50.373 ms`**（比 MyGo 原生 `ui/markdown/parser` 的 `3.515 ms` 慢 **14.3×**） |
| **`erweixin/RaTeX` / `typst-svg`+`mitex` / `katex` / `mathjax@4`** | Spike 5 一手源核查 | 分别存在：缺独立离线 WASI SVG 产物并依赖 OS 字体、`>10 MiB` Rust WASI 字体工具链、仅输出 HTML DOM 非 SVG、或移除了单文件同步离线 SVG 输出路径等问题 |
