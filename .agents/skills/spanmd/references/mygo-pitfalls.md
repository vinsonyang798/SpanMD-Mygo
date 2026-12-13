# MyGo 与第三方库实战坑位避坑指南（含已证伪路径记录）

> 本文汇总 Spike 1–6 及 Phase G4 一手源码审计与实机/无头测试验证出来的 **20 个必防框架与渲染陷阱** 以及 **3 条已证伪淘汰技术路径**，避免后续重复踩坑或重调研。权威对照：[`SPEC-MYGO.md` §6](../../../../docs/spec/SPEC-MYGO.md#L451-L463) · [`mygo-pure-go-spike-report.md`](../../../../docs/research/mygo-pure-go-spike-report.md)。

## 1. 必守 20 大框架与渲染坑位清单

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

### Pitfall 9：`ui.Row()` 默认 `Align(Center)` 导致零固有高 `editor.View` 塌缩为空白画布
- **触发条件**：将 `editor.View(st)` 放在 `ui.Row()` 内的画布列中而未显式设置 `style.Align(style.Stretch)` 与 `style.Height(style.Fill)` 时（`mygo@v1.0.0-beta.10/ui/engine.go:2004` 默认 `Align(Center)`）。
- **一手根因**：`editor.View` 的固有测量高度为 `0 px`，在 `Align(Center)` 父容器下不会纵向拉伸，`Source`/`LivePreview` 塌缩为 `0 px` 全黑空白，`Split` 则按右侧 Markdown 实际高度居中浮空。
- **强制规避**：`Shell` 主工作区 `ui.Row()` 必须设置 `style.Align(style.Stretch)`，且 `SemanticEditorCanvas`、`SemanticEditorSourcePane`、`SemanticEditorActiveBlock` 及各 `editor.View(st)` 均须声明 `style.Height(style.Fill)`；由 `TestM3PanesFillCanvasHeightTopAligned` 锁定回归断言（`Bounds.H >= 500 && Bounds.Y <= 120`）。

### Pitfall 10：`st.CursorPos()`/`Selection()`/`Refresh()` 持锁重入死锁与 `markdown.Options` 锁值拷贝
- **触发条件**：在持有 `WorkspaceModel.mu` 时调用 `sess.State.CursorPos()`/`Selection()`/`Controller.Refresh()`，或在构造分块渲染配置时按值拷贝 `*mdOpts`（`cp := *mdOpts`）。
- **一手根因**：`mygo/ui/editor/state.go:314-350` 中 `CursorPos()`/`Selection()` 会先调 `st.ensure()` → `ed.notifyChanges()`，同步触发 `ui.WatchFunc` 里的 `m.SyncFromEditor()` 再抢 `m.mu` 形成自死锁；同时 `markdown.Options` 内嵌 `sync.Map`（含 `sync.noCopy`），按值拷贝触发 `go vet` `copylocks` 报错。
- **强制规避**：一律在释放 `m.mu` 之前通过 `readActiveCursorOutsideLock()` 采样 `CursorPos`/`Selection` 并缓存至 `cursorPos`/`cursorSel`，锁内只读 `activeCursorLocked(sess)`；`Controller.Refresh()` 一律放锁外执行；直接原地修改新分配的 `*markdown.Options` 指针字段，禁止解引用拷贝。

### Pitfall 11：Linux GTK4 `GtkATContext` 销毁风暴使 200 KB 非虚拟化预览卡顿 `47 s`
- **触发条件**：超过 `64` 块的文档直接挂载全量 `markdown.View` 或循环展开 1,800 行 `OutlinePanel` 按钮，且放在无界 `Overflow(Scroll)` 内并在 `ui.Dynamic` 顶部读取 `ContentSig.Get()`。
- **一手根因**：`mygo/internal/linux/surface_access.go:795` 为每个挂载的 `ui.Element` 创建 `GtkATContext`（`accessNode`）；每次模式切换或按键重建并卸载 ~29,000 个元素时，`g_object_run_dispose` 与 AT-SPI 同步注销在 GTK 主线程累积耗时 **`47,296.7 ms`**。
- **强制规避**：`ReadPane`、`SplitPane`（`len(spans) > splitPerBlockThreshold`，当前阈值 `64`）与 `OutlinePanel` 一律在外层有界 `style.Overflow(style.Clip)` 容器内改用虚拟化 `ui.List` 按可见视口按需挂载行，并将 `LivePreview` 的 `RecordPreviewBlockBounds` 裁剪至活动块邻域 `<= 128` 块（`active-32 .. active+96`）。

### Pitfall 12：剪贴板图像段落渲染规则、`placedByEditor`/`SetBlocks` 刷新、并发写盘竞态与 Hyprland `send_shortcut` 剪贴板读取时机（`PR-11`）
- **触发条件**：
  1. 在文本行内直接插入 `![](./assets/...)` 期望预览显示位图，或通过全局 Menu 快捷键绑定 `Ctrl+V`；
  2. `BuildImageBlock` 异步加载完毕或 `AssetRevSig` 递增替换 `Blocks` 后未主动刷新 `editor.State`；
  3. 多协程/快速连续双击 `Ctrl+V` 粘贴相同 PNG 字节并发调用 `SavePastedImage`；
  4. 在宿主 Hyprland 后台工作区对未真正获焦的跨进程窗口使用 `hl.dsp.send_shortcut` 发送 `Ctrl+V`。
- **一手根因**：
  1. `mygo/ui/markdown` `imagesOnly`（`spans.go:459,666`）仅当段落全部由 `parser.Image` 与空白组成时才绘位图，混排文本会退化为字面 `[alt]`；Menu 级 `CmdOrCtrl+V` 也会劫持 `SearchBar` 输入粘贴；
  2. `mygo/ui/editor` 内 `ed.elemBox` 采用 `placedByEditor{}` 空 `Place`，且 `st.SetBlocks` 调用 `dropElems(true)` 但不调用 `ed.update()`；
  3. 原 `os.Lstat` 检查 + `os.Rename` 在同毫秒/同内容哈希并发时出现竞态覆写；
  4. `WAYLAND_DEBUG=1` 抓包证实 Hyprland 0.57.2 `hl.dsp.send_shortcut`（`Actions::pass`）在 **`102 µs`** 内连续发出 `wl_keyboard.enter -> wl_data_device.selection -> wl_keyboard.key -> wl_keyboard.leave`，早于 GTK4 发起 `wl_data_offer.receive` 导致跨进程读取管道收到 0 字节 EOF（同时嵌套 `AQ_BACKENDS=wayland Hyprland` 因虚拟显示器 `physicalWidth=0` 默认 `scale=2` 将视口压成 `640x423`）。
- **强制规避**：
  1. 使用 `FormatPastedImageMarkdown` 隔离图像段落；将 `Ctrl/Cmd+V` 挂在 `EditorCanvas` `OnInput`（保留 `SearchBar` `Ctrl+V`）；
  2. 异步解码完成与 `AssetRevSig` 变化后均调用 `ctx.Post(st.Refresh)` 重排 `editor.Block`；
  3. `SavePastedImage` 先写 `writeSyncedTempFile` 再原子 `os.Link` 抢占唯一文件名（`16` 协程实测零冲突）；
  4. E2E `./scripts/verify-clipboard-isolated.sh` 改在 Host `[workspace 98 silent]` 启动隔离嵌套 `AQ_BACKENDS=wayland Hyprland`（配置 `hl.monitor({ output = "", mode = "preferred", position = "auto", scale = 1.0 })` 与 `xwayland = { enabled = false }`），让被测窗口在独立合成器内保持持久键盘焦点，全程零接触宿主剪贴板与工作区焦点。

### Pitfall 13：`st.Rect(span.Start)` 2 px 光标宽度、`warmEditorFonts` 非 ASCII 控件符号缺失、粘贴冗余撕裂 `SplitPane` 与上游冷 `editor.View` / AT-SPI 行为（`PR-12`）
- **触发条件**：
  1. 用 `st.Rect(span.Start)` 采集 `LivePreview` 块 `editor.preview.block.<n>` 边界用于点击或 L3 断言；
  2. M3 空子目录工作区首次通过粘贴创建 `./assets/` 目录时，`Sidebar` 首现 `"▾ assets"` 折叠符号导致下一帧 `e.layout()` 尖峰至 `8.0..9.3 ms`，或在 `CompletePasteImage` 内调用 `ClearImageCache()` + `AssetRevSig.Update(+1)`；
  3. 对含中文行（如 `README.md` `49` CJK 字符）首次切换 `Ctrl+2`（Source）或切换标签挂载全新 `editor.View`；
  4. 在 Hyprland `0.57.2` 后台工作区 `99` 对 `SpanMD` 首次使用 `cua-driver` `get_window_state` 或在仅调 `window.force_repaint` 后读取 `zwlr_screencopy` 截图。
- **一手根因**：
  1. `mygo@v1.0.0-beta.10/ui/editor/editor.go:715` (`caretRect`) 对任意单字节位置恒返回 `W: 2` 光标矩形；
  2. `Noto Sans CJK SC` 与 `JetBrains Mono` 不包含侧栏三角 `▸` (`U+25B8`) / `▾` (`U+25BE`)，`fc-match` 首次 fallback 至 `JetBrainsMonoNerdFont-Regular.ttf` 单次耗时 **`14.7 ms`**（`mygo/ui/markdown/image.go:143` 占位图亦用 `BaseFontSize * 0.875 = 13.125 px`）；且 `SavePastedImage` 必生成唯一文件名，无需在 `CompletePasteImage` 递增 `AssetRevSig` 撕毁重排 `SplitPane`（`ui.DynamicOn`）；
  3. `mygo@v1.0.0-beta.10/ui/editor/view.go:347` (`charWidths.of(r)`) 为每个新 `editor.View` 维护独立未缓存表并逐符调 `text.System.Shape`（加上首次 Cairo CJK 栅格化，M2 `README.md` 冷挂载耗时 `11.6..14.2 ms`，`M3` 从 `23.2 ms` 预热降至 `3.1..3.4 ms` 稳态交互帧）；
  4. GTK4 `surface_access.go:698` 在首次 `org.a11y.Bus` 读取时惰性触发 `AccessibilityOn`（第 1 次 `get_window_state` 仅返回 `elements=1` 顶层窗口），启用后每次拆建大型控件面板 `e.tellAccess()` 约分配 `10,978` 对象（`4.9..6.6 ms`）；同时隐藏工作区上 `Settle()` 仅设置 `h.unshown = true`（`window.go:269,545`），合成器 `zwlr_screencopy` 需经输入回调（如 `cua-driver` 按键或一次无害 `Right` 键）才将最后一帧 Swapchain DMA-BUF 提交至显示。
- **强制规避**：
  1. `live_preview_pane.go` 计算 `span.Start` 到 `span.End-1` 跨度并在未测量前钳位最小/默认块宽（`120 / 640 px`）；
  2. `shell.go` `warmEditorFonts` 于第 1 帧预热 `MonoFont`（4 变体）及 `ProseFont`（`12`/`12*Semibold`/`th.em(0.875)`/`14`/`14*Bold`/`Base`/`Base*Bold`）的全套 UI 非 ASCII 字符集 `"0Aa中·×…▸▾"`；`CompletePasteImage` 保留现有图像缓存、禁止递增 `AssetRevSig`；
  3. L3 帧门禁遵循用户 2026-12-10 拍板的 **方案 A**：稳态非 GC `p50 <= 5.0 ms`、全部稳态交互帧严格 `<= 8.3 ms`、冷挂载/首次加载硬顶 `<= 20.0 ms` 并全列超 `8.3 ms` 帧与根因；
  4. `cua-driver` 检查时第 1 次 `get_window_state` 唤醒 AT-SPI 后紧接第 2 次读取完整控件树，`window.force_repaint` 之后如需验证合成器 `zwlr_screencopy` 画面可补一次无害输入事件（`spmdctl capture` 则直接走 `w.CapturePage()` 精确当前帧）。

### Pitfall 14：Wayland 被遮挡工作区暂停 `GdkFrameClock` 导致 `set_cursor_rectangle` 滞后，及 `ScrollToLine` 须配 `Refresh()`（`PR-13`）
- **触发条件**：
  1. 在嵌套或后台 Hyprland 的被遮挡输出/隐藏工作区（如仅用于后台渲染 `workspace 98`）对运行中 `spanmd` 执行光标跳转、`wtype` 预编辑或显示器缩放变更，期望立即观测 `WAYLAND_DEBUG=1` 的 `zwp_text_input_v3.set_cursor_rectangle` 协议刷新；
  2. 通过 `EditorController.ScrollToLine(line)` 编程式滚动后期望下一帧同步刷新 `SetTextInput` 光标矩形。
- **一手根因**：
  1. Wayland/GTK4 在表面处于 `occluded`/`hidden` 状态时暂停 `tick` 回调调度（`surface.held` / `Occluded()`），`engine.frame` → `e.updateTextInput()` → `gtk_im_context_set_cursor_location()` 不会执行，导致 `zwp_text_input_v3.set_cursor_rectangle` 停留在上次暴露帧的旧坐标；一旦移动到未遮挡虚拟输出（`hl.output create headless` 如 `HL-100`/`HL-150`/`HL-200`），GTK4 立即恢复 60 Hz 帧时钟并在 `Source` / `LivePreview` / `1.0x–2.0x` 下以 `0.00–1.00 px` 精度实时上送光标框；
  2. `st.ScrollTo(line)` 仅在调用前执行 `st.ensure()`，随后调用 `st.Refresh()` 可确保最新 `scrollY` 触发重排与输入法位置同步。
- **强制规避**：
  1. 凡涉及真实 `zwp_text_input_v3` 候选框位置、20 帧连续预编辑延迟或 `wp_fractional_scale_v1` 异构多屏 DPI 的实时 Wayland 验证（如 [`scripts/verify-ime-dpi-hyprland.sh`](../../../../scripts/verify-ime-dpi-hyprland.sh)），应在隔离嵌套合成器内使用 `hyprctl output create headless` 创建独立未遮挡虚拟屏幕，既保真 60 Hz 帧节拍又零干扰宿主焦点与物理屏；
  2. `EditorController.ScrollToLine` 在 `ScrollTo` 后紧接 `c.state.Refresh()`，并向外暴露 `CaretRect() (ui.Rect, bool)` 供单测核对编辑器局部逻辑坐标。

### Pitfall 15：`mygo/ui` `e.pictures[*svg.Doc]` 只增不删，磁盘监听误清 `HandleCache` 会持续积累孤儿句柄（`PR-15`）
- **触发条件**：文件监听器捕获磁盘 `.svg` 或非 Markdown 资源变化时随手调用 `RenderBridge` 的 handle 缓存清理接口（现已降为包内私有 `clearHandleCache()`），或无上限构造一次性 `*ui.SVG`。
- **一手根因**：`github.com/egoist/mygo@v1.0.0-beta.10` `ui/engine.go:175` 与 `ui/image.go:780` 将渲染后的 SVG 缓存在引擎内部 `e.pictures` 映射（按 `*svg.Doc` 指针索引）且从未提供淘汰接口；清空 `RenderBridge` 缓存会导致下一次重新 parse 生成新 `*svg.Doc` 地址，而旧句柄永久滞留引擎并占用显存/堆内存。
- **强制规避**：`WatchCoordinator` 磁盘资源变更仅调用 `bridge.ClearImageCache()` + 递增 `AssetRevSig`；公式/Mermaid 的 `*ui.SVG` 一律走 **`256` 上限的扁平 O(1) `boundedLRU[handleCacheKey, *ui.SVG]`**，在稳态工作集不变时保持句柄指针稳定（实测 300s `hits=1127, evictions=0`），并由 `TestRenderBridge_256CapEvictionAndRebuildNoCorruption` 锁定 `340 -> 256` 淘汰及重绘无损。

### Pitfall 16：`SetReplacements` / `forgetLines` 触发 `O(N)` `rope.Prefix` 与 `ScrollY` 拉扯 `LivePreview` 投影窗（`PR-15`）
- **触发条件**：
  1. 大文档（`BlockCount > 64`）每次编辑或步进都将全量 `Replacements`/`Blocks`/`LineStyles` 传入 `st.SetReplacements(...)`；
  2. 计算 `LivePreview` 视口投影窗口时直接以 `st.ScrollY()` 覆盖刚发生跳章移动的 `st.CursorPos().Line`。
- **一手根因**：
  1. `mygo@v1.0.0-beta.10/ui/editor/replace.go` 在 `setReplacements` → `forgetLines` 及 `replacedLines` 路径对涉及字节反复调 `v.text.LineOf`（全量 `rope.Prefix` 符文统计，此前吞掉 **`~73%` CPU**，`BenchmarkDense200KB_UIFrameProfile` 高达 `58.82 ms/op`）；
  2. 大纲跳章刚移动光标至新行而下一帧 `st.ScrollY()` 尚未落定，`abs(cursorLine - viewMid) > diff` 会把投影窗拉回旧视口，紧接着下一帧再跳回造成双倍重建抖动。
- **强制规避**：
  1. 当 `BlockCount > 64` 时，在 `RenderHooks` 启用量化视口窗口 `[bucket-16, bucket+40]` 并对 `Session.BlockSpans()` 二分定位早停（`l0 > winEnd` 即退出），仅在 `hasPrev && cursorLine == lastCursorLine`（纯粹滚轮脱靶）时回退 `viewMid`；
  2. `BuildLivePreviewPane` 缓存 `prevStyles`/`prevRepls`/`prevBlocks` 先做本地切片比较再决定是否调用 `st.Set*`，将 `boundsSpans` 收窄至 `[active-8, active+16]`（UI 帧中位从 `58.82 ms` 降至 **`6.7552 ms`**）。

### Pitfall 17：`Buffer.EditRemote` `lineEnds.made` 忽略非空缓冲区的新增行尾，`MIXED`/转换重载须复核字节并维护 `EndingRev`（`$interrogate` Batch 1）
- **触发条件**：对已有内容的 `editor.Buffer` 调用 `ApplyExternalReload`，当磁盘把 `LF` 全局改为 `CRLF`、或向 `LF` 末尾追加 `\r\n` 行变为 `MIXED`、或伴随撤销栈仅改行尾时。
- **一手根因**：`mygo@v1.0.0-beta.10/ui/editor/lineends.go:133` (`lineEnds.made`) 在目标行前后已有行尾记录时会继承旧缓冲行尾而忽略 `own` 中的 `\r\n`；若 LF 归一化后文本相同，`computeRemoteLineEdits` 返回空切片且 `EditRemote` 不推进规范版本号（`Buffer.Version()` 不变）。
- **强制规避**：`ApplyExternalReload` 在 `EditRemote` 后统一检查 `s.SerializedString() != rawDiskContent`：一致行尾通过 `Buffer.SetLineEnding` 切换以保留 `Undo/Redo` 栈，不可兼容的 `MIXED` 布局退回 `Buffer.Reset(rawDiskContent)` 保证逐字节相等；同步递增 `DocumentSession.EndingRev()` 并纳入 UI 内容缓存比较键，避免 `ContentSig` 跳过纯行尾变更刷新。

### Pitfall 18：`editor.State.ScrollY()` 与 `VisibleLines()` 非响应式，`LivePreview` 视口裁剪须通过 `DrawOver` + 去重 `ctx.Post` 追踪真实可见行（`$interrogate` Batch 1）
- **触发条件**：在大文档（`BlockCount > 64`）`LivePreview` 中仅在 `ui.WatchFunc` 内读取 `st.ScrollY()` / `lineH`，并用纯几何除法 `ScrollY/lineH` 推算投影窗口。
- **一手根因**：`mygo/ui/editor/state.go:392,790` 中滚轮/滚动条滚动仅修改内部 `st.ed.scrollY` 与 `st.ed.shown`（`VisibleLines()`），既不改变 `st.Version()` 也不写任何响应式 `Signal`，导致 `WatchFunc` 在滚轮滑动时完全冻结；同时上方渲染后的 `editor.Block` 高度不等，导致 `ScrollY/lineH` 与真实 `VisibleLines()` 彻底脱节、高视口（如 `960x1440`）底部漏投影。
- **强制规避**：在 `editor.View(st)` 上挂载轻量 `.DrawOver(...)` 读取当帧布局后的真实 `st.VisibleLines()`，当 `[first, last]` 接近或越出当前量化窗 `[curWinStart+4, curWinEnd-4]` 时结合 `lastPostedStart/End` 去重并仅在跨窗时通过 `ctx.Post` 写 `viewportSig`，零空转追踪任意高度视口、鼠标滚轮、`SetScrollY` 与 `force_repaint`。

### Pitfall 19：`mygo.Dialog.Open` 内部派发主线程并以通道阻塞调用方，禁止在 UI 主线程 / `RunOnMain` 内调用（`$interrogate` Batch 5）
- **触发条件**：在 `MenuItem.Click`、根快捷键或 `mygo.RunOnMain` 回调里直接同步调用 `mygo.Dialog.Open(...)`。
- **一手根因**：`mygo@v1.0.0-beta.10/dialog.go:143` 将 `ShowOpenDialog` 派发至主线程，并在返回前阻塞当前调用栈等待用户关窗；若调用方本身运行在主线程，会直接自锁。
- **强制规避**：`cmd/spanmd/main.go` 的 `dispatchFromUI` 必须在锁外读取 `OpenFileDialogFunc()` 与 `DefaultOpenDir()` 后启后台协程执行 `dialogFn` 并通过 `w.Update(...)` 挂载文档；`dispatchFromIPC` 则在 IPC 工作协程上直接调用 `dialogFn`，仅在选中路径后用 `mygo.RunOnMain(...)` 调 `ApplyLoadedDocument`；同时严禁把 `CmdOrCtrl+X`/`V`/`Z` 放进 `BuildAppMenu` 菜单栏（会抢走 `search.input` 的原生 `TextInput` 快捷键）。

### Pitfall 20：禁止在 `DrawOver` 内直调 `st.Rect`/`st.LineTop`，且不得按值拷贝 `markdown.Options`（`$interrogate` Batch 6）
- **触发条件**：① 在 `editor.View(st).DrawOver(...)` 绘制阶段直接调用 `st.Rect(...)` 或 `st.LineTop(...)`；② 为临时改写 `ShareSelection` 而按值解引用拷贝 `*mdOpts` (`markdown.Options`)。
- **一手根因**：① `st.Rect`/`st.LineTop`（`mygo/ui/editor/state.go:439,458`）内部均调用 `st.ensure() -> ed.update() -> ed.root.Relayout()`，在绘制回调中触发重排违反单向布局顺序；且仅用 `WatchFunc` 采集的 `st.Rect` 会在首次排版前得出固定默认宽 `640`、未加容器原点 `(rect.X, rect.Y)` 及滚动偏移后的负 `Y`；② `markdown.Options` 内含 `sync.Map`（带 `sync.noCopy` 锁值），值拷贝触发 `go vet` `copylocks` 门禁失败。
- **强制规避**：`DrawOver` 仅读取纯字段（`edEl.Bounds()`、`st.ScrollY()`、`st.ViewportHeight()`、`st.VisibleLines()`、`sess.Buffer.Version()`），并与上一帧指纹比对后通过单一去重 `ctx.Post` 在绘制外调用 `publishLivePreviewBounds` / `st.LineTop`；块纵坐标按半开区间 `[StartLine, EndLine)`（`bot = st.LineTop(EndLine) - ScrollY`）计算，叠加上下文容器 `Bounds()` 并执行视口宽裁剪与离屏（`bot <= 0 || top >= viewH`）剔除；需要修改 `ShareSelection` 时通过 `Bridge.MarkdownOptions(ctx)` 获取新指针而非解引用值拷贝。

### Pitfall 21：MyGo Linux `GtkFileDialog` 静默丢弃 `gerr` 并无限阻塞，无 Portal 会话须 `NO_AUTO_START` 预检 + 内联路径栏降级
- **触发条件**：在缺少 `xdg-desktop-portal` / `FileChooser` 后端、D-Bus 会话不可用、或门户进程卡死的 Linux 环境下按下 `Ctrl+O` / 触发 `file.open_dialog`。
- **一手根因**：`mygo@v1.0.0-beta.10/internal/linux/dialog.go` 内部调 GTK4 `GtkFileDialog` 后在阻塞 `runModal` 中静默丢弃 `gerr`（或等待门户应答无超时），导致 UI/IPC 线程长期挂起且 `last_error` 为 `null`。
- **强制规避**：① [`cmd/spanmd/portal_linux.go`](../../../../cmd/spanmd/portal_linux.go) 使用纯标准库 D-Bus 协议（`net.DialTimeout("unix", ...)` + `EXTERNAL` SASL + `Hello` + `NO_AUTO_START (0x02)` 标志调 `NameHasOwner("org.freedesktop.portal.Desktop")` 与 `Properties.Get("org.freedesktop.portal.FileChooser", "version")`，总限 `500 ms`）预检，避免未设 `NO_AUTO_START` 时反过来激活宿主/隔离总线上的门户服务；② [`cmd/spanmd/main.go`](../../../../cmd/spanmd/main.go) 将 `mygo.Dialog.Open` 包入 `openDialogActive` 并发防重入与 `ctx.Done()` 选择，一旦探测失败/超时/报错立即经 `OpenPathFallback` 写入 `ErrorSig`/`LastError` 并展开非阻塞 [`OpenPathBar`](../../../../internal/ui/open_path_bar.go)（提交 `file.open_path_submit` -> `WorkspaceFs`，`Escape` 关栏并还焦）；③ **测试环境陷阱**：裸跑 `dbus-daemon --session` 会加载 `/usr/share/dbus-1/session.conf` 的 `<standard_session_servicedirs/>`，导致 GTK4 启动阶段即自动拉起宿主 `/usr/share/dbus-1/services/org.freedesktop.portal.Desktop.service`；做无 Portal 隔离实机复验时必须传不含 `<standard_session_servicedirs/>` 的 `--config-file`。

### Pitfall 22：`LivePreview` 交互式 `editor.Block` 表格在 `SetBlocks` 时被 `dropElems` 销毁失焦，且点击偏移/对齐须严格对齐（`fix/livepreview-table-inplace-edit`）
- **触发条件**：在 `LivePreview` 将 `parser.Table` 的 `editor.Block` 设为 `Interactive: true` 并在单元格内挂载 `ui.TextAreaBase` 时，每次击键、对齐换行或撤销重做都会触发 `WatchFunc` 更新 `sess.Buffer.Version()` 并重建 `Blocks`。
- **一手根因**：① [`mygo@v1.0.0-beta.10/ui/editor/state.go:736`](../../../../internal/doc/table_block.go) `st.SetBlocks(...)` 会无条件调用 `ed.dropElems(true)`，卸载并释放已挂载的全部块级 UI 元素及当前获焦的 `TextAreaBase`；② `ui.TextInputBase` 强制 `NoWrap = true` 会破坏居中/右对齐单元格对齐基准及窄列自动换行；③ 在 `WatchFunc` / `Build` 中持有 `Signal[TableSnapshot]` 泛型或直接调 `st.Select(...)` 既增大二进制体积又触发 `OwnedWrites` / Gate 3 (`Pitfall 3`) 报错。
- **强制规避**：① 在 [`BuildLivePreviewPane`](../../../../internal/ui/live_preview_pane.go) 中由 `keepMountedTable` 保护（当 `tableCtrl.ActiveTableLine() >= 0 && !tableSourceActive && sameEditorBlocks(...)` 且 `tableCtrl.LastSyncPreservedStructure()` 时跳过 `st.SetBlocks`），改用 `mt.snapVer *ui.Signal[uint64]` + `mt.draftSig` 驱动单元格轻量重绘并在事件回调中经 `EditorController.SelectAndRefresh` 同步选区；② 非活动态 `ui.Text` 与活动态 `ui.TextAreaBase(mt.draftSig).Lines(1, 16)` 统一设置 `style.Width(innerW)` 与相同 `style.TextAlign`，配合 `ctx.ShapeText(curPlain, cellStyle, innerW).IndexAt(lx, ly)` 映射点击符文偏移并用 `EscapeTableCellText`/`ComputeTableCellEdit` 保持行首尾、`LF`/`CRLF`、分隔行及 `\|` 转义不变；③ 显式切换源码统一走 `ActionToggleTableSource`（`Ctrl+Shift+T`）或标题底部分隔条双击，并在光标离开 `[StartLine, EndLine]` 时自动折回渲染表格。

### Pitfall 23：`parser.Table.End` 尾 `|` 截断、Go 泛型单态化体积膨胀与 `-tags mygo_noinspector` 互斥（`ArcMD` 研学 + `v1.0.32`）
- **触发条件**：① `mygo/ui/markdown/parser` 对末尾以 ` |` 结尾且缺后续换行的 GFM 表格，`Table.End` 可能停在末段 `" |"` 前；② 新增不同 struct 实例化 `ui.List`、`ui.WatchFunc`、`ui.DynamicOn`、`ui.Signal` 或 `slices.SortFunc[CustomStruct]` 时，每组独立结构体单态化会复制 `.text`、`.gopclntab` 与 `.go.type` 元数据达数十至上百 KiB；③ 构建使用 `-tags mygo_noinspector` 虽可削减 `-1.22 MiB`（`1,277,952 B`），但会彻底禁用 `MYGO_AUTOMATION` 套接字插件（`spmdctl` 与 `mygo-automation` 失效）；④ `github.com/egoist/mygo/internal/svg` 已静态导入 `encoding/xml`，业务包剥离 `encoding/xml` 无法将其移出二进制。
- **一手根因**：① 解析行边界需以行尾 `'\n'` 校验而非信任尾部 `Table.End`；② Go 编译器针对未复用底层 `go.shape` 的值类型实例化生成整套 `ListElement`/`virtual`/`reactive.Watch`/`slices.pdqsort` 函数族。
- **强制规避**：① `ExtractTableSnapshot` 与 `TableLineRangeAt` 统一经 [`tableEndInSource`](../../../../internal/doc/table_block.go) 向前补全至末行行尾（且在 `sess.Buffer` 内插入行仅用 `"\n"` 以复用 `editor.Buffer` 原生 `LF`/`CRLF` 序列化）；② UI 列表共用 `ui.List[previewBlockItem, int]`（PR-A1 在 `previewBlockItem` 上扩展 `Path`/`IsDir` 虚拟化 Sidebar 以零新增泛型实例化）、`Watch`/`DynamicOn` 收敛为 `ui.Watch[uint64]` 与 `ui.DynamicOn[string]`、自定义结构体排序使用 `sort.Slice`；③ 主开发与门禁构建严禁传入 `-tags mygo_noinspector`（仅记录为无自动化能力的终端发行备选），增肥排查优先用未 strip 符号表配 `go tool nm -size`。

### Pitfall 24：分数滚动偏移导致 `Painter.Image(*SVG)` `p.snap(dst)` 高/宽 ±1px 跳变与 `e.pictures` SVG 全量重光栅（`PR-A1`）
- **触发条件**：`SearchBar` 查找命中后调用 `mv.ScrollToAnchor(...)`、触摸板平滑滚轮或任意使 `ReadScroll.Y()` 落在非整数逻辑像素（如 `118.66785`）且画布内含有小数逻辑尺寸的 SVG（Mermaid 图、行内/块级 LaTeX SVG）的场景。
- **一手根因**：`mygo@v1.0.0-beta.10/ui/image.go:727-737` + `ui/paint.go:940-942` 在绘制 `*ui.SVG` 时先算小数 `dst := p.fitted(box, sw, sh, fit)`，再调 `d := p.snap(dst)`（`y1 = round((y+h)*scale), y0 = round(y*scale), H = y1 - y0`）并以整数像素尺寸 `pictureKey{doc, w, h}` 查 `e.pictures`。小数 `box.Y` 与小数 `dst.H` 相加会引起 `round(y+h) - round(y)` 产生 ±1 设备像素抖动，致使 `e.pictures` 100% 失配并在 `paint()` 内同步重跑 CPU `svg.Draw`（实测帧尖峰 `12.6–21.5 ms`、`5,184 allocs`、`1,090 KB`）。
- **强制规避**：[`internal/ui/render_bridge.go`](../../../../internal/ui/render_bridge.go) 新增 `snapFittedSVGRect` 将宽高先四舍五入至常量整像素 `pixW, pixH`、原点对齐 `floor(... + 0.5) / scale`，并由 `ExplicitSVG.Draw`（经 `ui.FillBox`）与 `ExplicitSVG.Element` 统一托管全部 Display/Inline Math、Mermaid 与 `.svg` 图像绘制，使 M2 Frame 9/10 `interactive_max` 从 `12.6–21.5 ms` 降至 **`2.1–2.7 ms`**（`TestP1_ExplicitSVGSnapInvariantUnderFractionalScroll` 锁死跨 `1.0x/1.25x/1.5x/1.75x/2.0x/1.333x` 不变性）。

### Pitfall 25：`editor.Block` 内挂载子元素更新动态 `style.Width(func())` 时被 `placedByEditor` 虚拟边界吞并 `dirtyLayout`（`PR-A4`）
- **触发条件**：在 [`BuildInteractiveTableBlock`](../../../../internal/doc/table_block.go) 等 `editor.Block` 内部元素上绑定动态布局属性（如拖拽列缝时更新 `mt.widthVer` 驱动单元格 `style.Width(func() float32)` 或切换 `RangeSig` 背景高亮），仅写入 `*ui.Signal` 而不修改 `editor.Buffer`。
- **一手根因**：MyGo `ui/editor/mount.go:105,448-451` 将 `ed.elemBox = ui.Box().Placer(placedByEditor{})` 标为 `flagVirtual` 且 `Place` 为空操作；`ui/node.go:768-782` 向上传递 `dirtyLayout` 时在 `pn.flags & flagVirtual != 0` 处截断，只标 `dirtyWindow` 而未唤醒 `ed.root`，导致 `ed.placeElements()`（`n.el.MeasureWithin` + `n.el.Place`）不重跑、视觉列宽纹丝不动（信号内部值已改但渲染坐标不变）。
- **强制规避**：`TableEditCallbacks` 暴露 [`RefreshView`](../../../../internal/doc/table_block.go) 并在 `LivePreviewPane` 绑定 `if alive.Load() { st.Refresh() }`（触发 `ed.root.Relayout()` -> `ed.placeElements` 重测与定位，但不触碰 `st.SetBlocks`、不改 `Buffer`/撤销栈、不破坏拖拽中 `e.pressed` 捕获）；在 `SetColumnRatios` / `ResetColumnWidthsDefault` / `SelectCellRange` / `ClearCellRange` 状态变更末尾调用 `RefreshView`。

### Known CUA Tool Limitations (P2, Tooling-Side — Documented, No App Workaround)
1. **`cua-driver` AT-SPI 仅见根节点**：在 MyGo GTK4/Vulkan 画布窗口上 `get_window_state` 仅返回根窗口节点（`elements=1`, `[0] window ""`）；控件定位须改用 `max_image_dimension=0` 原生截图视觉坐标或 `spmdctl bounds`（`MYGO_AUTOMATION` 语义树）。
2. **后台未聚焦 Hyprland 工作区 `cua-driver scroll` 空转**：在静默后台工作区（如 `workspace 99 silent`）下向未聚焦窗口投递指针滚轮事件属于 Wayland 安全模型下的无响应空操（no-op）；实机滚屏与坐标交互验证须改用键盘导航（`Ctrl+Home`/`End`/`PageDown`）、`spmdctl` 动作或带未遮挡虚拟屏的隔离嵌套 Hyprland（`HL-100`）。

---

## 2. 已证伪与已淘汰技术路径档案（Do Not Re-Investigate）

| 被淘汰技术路径 | 实测版本与实证结论 | 弃用理由总结 |
| :--- | :--- | :--- |
| **`wazero` + `fastschema/qjs` (`qjs.wasm`)** | `qjs@v0.0.6` (`0.99 MiB`) + `wazero v1.12.0` / `v1.9.0` | ① 与 `wazero v1.12.0` 跨 Store `TypeIDs` 报 `signature mismatch`（需降级 `v1.9.0`）；② 反汇编确认 `qjs.wasm` 数据段止于 `0x17a62`、`__stack_pointer=0x28620`，**C 栈仅 `64 KiB`**：`\begin{aligned}` 触发 `invalid array length` / `out of bounds memory access` panic，`\color` 报 `out of memory in regexp execution`，调小 `MaxStackSize` 连 bundle 初始化也溢出 |
| **`odvcencio/gotreesitter` (`markdown`)** | `v0.59.0` | 默认引入 **`+9.42 MiB`** 体积（开启 `grammar_subset_markdown` 仍占 **`+6.30 MiB`**），且 200 KB 文档冷解析耗时 **`50.373 ms`**（比 MyGo 原生 `ui/markdown/parser` 的 `3.515 ms` 慢 **14.3×**） |
| **`erweixin/RaTeX` / `typst-svg`+`mitex` / `katex` / `mathjax@4`** | Spike 5 一手源核查 | 分别存在：缺独立离线 WASI SVG 产物并依赖 OS 字体、`>10 MiB` Rust WASI 字体工具链、仅输出 HTML DOM 非 SVG、或移除了单文件同步离线 SVG 输出路径等问题 |
