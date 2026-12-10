---
name: spanmd
description: SpanMD（Go CGO_ENABLED=0 + MyGo 1.0 Native UI）项目知识库。当用户请求：(1) 了解 SpanMD 架构、不变量 I1-I7、包边界或 Phase G1-G4 路线；(2) 查询开发构建、零依赖门禁、spmdctl 自省或 hypruse 验收命令与快捷键；(3) 处理 4 级公式降级、gomathgo/Mermaid 渲染、RenderEngine 契约或 Plan B 触发阈值；(4) 排查 MyGo v1.0.0-beta.10 / gomathgo 已知框架坑（Icon 死锁、currentColor 退黑、Select+Refresh 等）；(5) 查询 Omarchy Wayland / Windows 11 WSL2 / macOS 跨平台规范、内部模块接口或归档 Rust 黄金基线时触发。
version: "1.0.10"
created_at: "2026-12-10"
updated_at: "2026-12-10"
---

# SpanMD 项目知识库

## 项目概览

- **项目名称**: SpanMD（主程序 `spanmd`，无头自省 CLI `spmdctl`）
- **当前阶段**: **Phase G2 Active — PR-01..PR-10 已合入 `master`，待推进 PR-11（剪贴板图像粘贴与隔离 E2E）** —— `PR-01`–`PR-10` 已全部合入 `master`（`Source`、`Split`、`LivePreview`、`Ctrl+B/I/E`、`Ctrl+Z/Shift+Z`、`Ctrl+S`、脏保护与 `ui.List` 虚拟化均已验收），下一步为 `PR-11`；原 Rust + GPUI（M1–M3，42/42 测试）已完整只读归档于 [`archive/rust-gpui/`](../../../archive/rust-gpui/README.md) 作为行为黄金基线（Golden Oracle）
- **锁定技术栈**: 纯 Go（`>= 1.27.4`，`CGO_ENABLED=0`）+ `github.com/egoist/mygo@v1.0.0-beta.10`（Native UI / Vulkan / Direct3D / Metal / `ui/editor` / `ui/markdown` / `plugins/automation`）+ `github.com/polestorm/gomathgo@v0.0.0-20261202113617-650a163ea8d8` + `github.com/zkrebbekx/go-mermaid@v0.1.6`（零 WebView、零运行期 JS VM / Wasm）
- **核心权威文档**: [`AGENTS.md`](../../../AGENTS.md) · [`SPEC-MYGO.md`](../../../docs/spec/SPEC-MYGO.md) · [`PLAN-MYGO.md`](../../../docs/plans/PLAN-MYGO.md) · [`mygo-pure-go-spike-report.md`](../../../docs/research/mygo-pure-go-spike-report.md) · [`archive/rust-gpui/README.md`](../../../archive/rust-gpui/README.md)

## 参考文档

| 文档 | 说明 |
|------|------|
| [overview.md](references/overview.md) | 架构定位、7 大不变量（`I1`–`I7`）、3 项 `$architect` 选型、状态归属、依赖 DAG 与 Rust 黄金基线关系 |
| [commands.md](references/commands.md) | `CGO_ENABLED=0` 构建/测试/基准、零 JS 依赖门禁、`spmdctl`、`hypruse` 后台规范、全平台快捷键与 Rust 基线校验命令 |
| [math-render-pipeline.md](references/math-render-pipeline.md) | `ADR-2026-12-10` 决策与代价对照、零分配 `Precheck`、4 级公式降级、槽位 `<text>` 注入、`go-mermaid`、体验损失与 Plan B 触发阈值 |
| [mygo-pitfalls.md](references/mygo-pitfalls.md) | MyGo `v1.0.0-beta.10` 与 `gomathgo` 6 大实机坑位根因及强制规避规范，外加已证伪路径（`wazero+qjs`、`gotreesitter`）记录 |
| [cross-platform-wsl.md](references/cross-platform-wsl.md) | Linux Omarchy/Hyprland、Windows 11 + WSL2（UNC/9P 轮询）与 macOS `darwin/arm64` 跨平台规则、`ThemeTypography` 与行尾保真 |
| [verification-architecture.md](references/verification-architecture.md) | L1/L2/L3 验证金字塔、9 个标准 `SemanticId`、SLA 硬指标预算、Phase G1–G4 准出门槛与待真机验证清单 |
| [api/internal-contracts.md](references/api/internal-contracts.md) | 核心内部模块 Go 接口与协议契约：`WorkspaceFs`、`DocumentSession`、`RenderEngine`、`EditorController`/`RenderBridge`、`AppStateSnapshot` |

## 更新日志

- **v1.0.10 (2026-12-10)**: 完成 `PR-10`（评审门控分支 `pr/10-ui-m3-editing-modes` @ `4a932b2`），落地 M3 四模式编辑器与双向同步：`internal/ui/{source_pane,split_pane,live_preview_pane}.go`、`shell.go` 菜单/Canvas 切换焦点恢复、`actions.go`（`editor.save`/`undo`/`redo`/`bold`/`italic`/`inline_code`/`set_cursor`/`select_range`/`activate_block`/`ime_preedit`/`ime_commit`）与 `ui_m3_test.go`；修复 3 个实机坑位（Pitfall 9 `ui.Row()` 默认居中对齐需改 `Align(Stretch)`+`Height(Fill)` 防止 `0 px` 塌缩；Pitfall 10 `st.CursorPos()`/`Selection()`/`Refresh()` 同步触发 `notifyChanges()` 须在 `m.mu` 锁外读取缓存且禁止按值拷贝 `markdown.Options`；Pitfall 11 超 `64` 块文档在 `ReadPane`/`SplitPane`/`OutlinePanel` 改用 `ui.List` 虚拟化消除 Linux GTK4 `GtkATContext` 销毁 `47.3 s` 卡顿并限制 `LivePreview` `Rect` 窗口 `<= 128` 块）；通过 `./scripts/check-gates.sh` 全 6 项门禁与 `-race`（`bin/spanmd` **`17.63 MiB`**、`bin/spanmd.exe` **`18.42 MiB`**、`bin/spanmd-darwin-arm64` **`16.53 MiB`**、`bin/spmdctl` **`3.30 MiB`**）、Hyprland 实机 M3 验收（Read 只读门卫、Source/Split/LivePreview 全高布局与 3 张视觉截图、`Ctrl+B/Z/Shift+Z/S`、`CRLF` 保真、脏保护、204 KB 文档 30 帧稳态非 GC 中位 **`4.750 ms`**、全输入帧 `<= 8.3 ms`）及 `BenchmarkModeCycleAndEdit200KB` 5 轮中位 **`7.5816 ms/op`**（范围 `7.5425..7.7040 ms/op`，`pprof` 主瓶颈为 `RenderInlineMath` `crypto/sha256.Sum256` `51.93%` cum）。
- **v1.0.9 (2026-12-10)**: 完成 `PR-09`（评审门控分支 `pr/09-ui-m2-workspace-chrome`），并行落地 `internal/ui/{sidebar,outline_panel,tabs_bar,search_bar}.go`、`tabBook`、`chromeState`、`WatchCoordinator`（干净缓冲区 `EditRemote` 热重载保留本地 Undo、脏缓冲区非破坏告警、`AssetRevSig` 失效触发 `markdown.View` 重绘本地图像）、M2 `Shell` 工具栏与全局/搜索键盘绑定；消除 `m.mu` 持锁期间同步 `Signal.Set` 导致的 `ReadPane.SetMarkdownView` 重入死锁（改用锁外 `collectSignalsAndSnapshotLocked` + `applySignals` 与 `atomic.Pointer`）；通过 `./scripts/check-gates.sh` 全 6 项门禁与 `-race`（三端体积 **`16.30 / 17.06 / 15.30 MiB`**，`spmdctl` **`3.30 MiB`**）、Hyprland 后台实机 M2 全链路验收（21 语义节点非零边界、`ctrl+shift+b/o`、`ctrl+f`/`BackSpace`/`F3`/`Esc` 裁剪、PNG 覆写蓝转橙 `7648` 像素、非 GC 稳态帧中位 **`1.85 ms`** / 最大 `7.8 ms <= 8.3 ms`）及 5 轮基准（500 文件+10k 忽略 **`3.0209 ms/op`**、200 KB 搜索更新 **`2.0330 ms/op <= 5.0 ms`**）。
- **v1.0.8 (2026-12-10)**: 完成 `PR-07` 合入 `master` (`0bb8d3d`) 并经用户视觉门禁放行合入 `PR-08`（`pr/08-ui-m1-read-shell` @ `16cbe44`），落地 `internal/ui/{typography,theme,editor_controller,render_bridge,actions,workspace_model,read_pane,shell}.go` 与完整 `cmd/spanmd` GUI 壳及 `go mod tidy`；新增 `automation.Bridge.settleMyGo` 隐藏工作区超时降级与 `isSemanticKey` 过滤 `ui.For` 内部键；Hyprland 0.57.2 后台工作区 99 真机实测 `xwayland == false`、`class == "spanmd"`、Vulkan DMA-BUF 稳态无 GC 帧中位 **`0.90 ms`**，三端静态体积 **`15.87 / 16.64 / 14.93 MiB`**。
- **v1.0.7 (2026-12-10)**: 完成 `PR-06` 视觉门禁批准合入 `master` 并完成 `PR-07`（`pr/07-automation-spmdctl`），落地零 `mygo` 依赖的 `internal/automation/{semantic_ids,protocol,mygo_client,bridge,bootstrap_unix,bootstrap_other}.go`（9 标准 `SemanticId`、23 键精确匹配 Rust `AppStateSnapshot`、双缓冲 `Registry`、`MyGoClient`、`syscall.Exec` 一次性环境变量引导 `MYGO_AUTOMATION`）与完整 `cmd/spmdctl`（`3.30 MiB`）及 `./scripts/verify-spmdctl-live.sh`（CLI 连续 `state`/`bounds` 5 轮中位 **`1.579 / 1.675 ms/op`**）。
- **v1.0.6 (2026-12-10)**: 完成 `PR-06`（评审门控分支 `pr/06-doc-live-preview`），落地 `internal/doc/{live_preview,table_block}.go`、`DefaultLivePreviewProjector`（标题/代码行样式、内联语法折叠、原子行内公式、`$$` 与 Mermaid 块、可点击任务复选框与 Enter 空行块追踪）及 CJK 加权定宽 GFM 表格（无 `Width(0)+Grow(1)`，实测桌高 **`133.00 px`**；`BenchmarkLivePreviewProject200KB` 5 轮中位数 **`1.3753 ms/op`**）。
- **v1.0.5 (2026-12-10)**: 完成 `PR-05`（已合入 `master`），落地 `internal/doc/{mode,session,outline,search,scroll_sync,formatting}.go`，验证 200 KB 文档 `CRLF`/`MIXED` 无损保真、`ApplyExternalReload` 不破坏本地 Undo、AVX2 `advanceLineCursor` 消除 `snap.LineOf` 瓶（冷启 `4.0061 ms/op`、纯 AST 增量 `0.6111 ms/op / 6 allocs`、全会话 `ApplyEdit` `0.6185 ms/op`）。
- **v1.0.4 (2026-12-10)**: 完成 `PR-04` 并通过视觉门禁合入 `master`（上游 `go-mermaid@v0.1.6` `er_diagram` 标签压线为已知 minor、可读无裁剪，v1 接受不做 workaround），落地 `internal/render/{mermaid,cache,engine}.go`、`MeasureEpoch` 键隔离、8 类 Mermaid 暗色图表、`byteLRU`（512/128 槽）与 `EngineService` (`RenderEngine`)，并通过 `./scripts/verify-render-rss.sh`（5 次冷启中位数 `0.939 ms`、全语料后 `VmRSS 11.15 MiB`、缓存命中 `394.0 ns/op`、`BenchmarkMermaid_FlowchartCJK` `43.589 µs/op` 与双暗色基线 PNG）。
- **v1.0.3 (2026-12-10)**: 完成 `PR-03`，落地 `internal/render/{types,precheck,color,eaw,degrade,math_sobek_planb}.go`（零分配 `Precheck`、STIX 希腊/算符 `TierDirect` 保留、4 级无状态公式降级、`[RGB]`/`[rgb]`/`[HTML]`/`#hex` 显式颜色透传、`+0.25em` 尾空格补偿与 15s 暗色无头视觉基线）。
- **v1.0.2 (2026-12-10)**: 完成 `PR-02`，落地 `internal/fs`（`WorkspaceFs`、`LocalFs`、`WinUncWslFs`、`PollWatcher`、`.gitignore` 剪枝、`LF`/`CRLF`/`MIXED` 行尾保真与全量集成测试/基准/实盘脚本 `scripts/verify-fs-live.sh`）。
- **v1.0.1 (2026-12-10)**: 完成 `PR-01`，初始化 `go.mod`/`go.sum`、`cmd/{spanmd,spmdctl}` 骨架与 `scripts/check-gates.sh` 静态/构建门禁，拆分 `CGO_ENABLED=0` 与 `CGO_ENABLED=1 -race` 测试命令，并收录 [`PLAN-MYGO.md`](../../../docs/plans/PLAN-MYGO.md)。
- **v1.0.0 (2026-12-10)**: 围绕 [`SPEC-MYGO-v1.0`](../../../docs/spec/SPEC-MYGO.md) 与 Spike 1–6 / `ADR-2026-12-10` 净室重建 Go (`CGO_ENABLED=0`) + MyGo 1.0 原生 UI 项目知识库，取代已归档至 [`archive/rust-gpui/.agents/skills/spanmd/`](../../../archive/rust-gpui/.agents/skills/spanmd/SKILL.md) 的 Rust + GPUI `v0.3.0` 旧版知识库。
