# 分层验证体系、SLA 预算与 Phase G1–G4 路线

> 权威来源：[`SPEC-MYGO.md` §4.5, §5 & §7](../../../../docs/spec/SPEC-MYGO.md#L420-L497) · [`mygo-pure-go-spike-report.md` §9–§10](../../../../docs/research/mygo-pure-go-spike-report.md#L540-L602)

## 1. 三层自动化验证金字塔（L1 / L2 / L3）

| 层级 | 技术栈与工具 | 执行耗时 | 核心验证内容 |
| :--- | :--- | :--- | :--- |
| **L1：进程内与无头 GPU 测试** | `./scripts/check-gates.sh` + `CGO_ENABLED=0 go test -count=1 ./...` + `CGO_ENABLED=1 go test -race -count=1 ./...` + `ui.NewTesterWith(..., TesterOptions{Dark: true})` | 秒级（全端 CI） | `I3/I6/I7/DAG` 静态门禁、`WorkspaceFs`（`LF`/`CRLF`/`MIXED`、symlink、`.gitignore` 剪枝、`PollWatcher`）、`Precheck` 零分配基准、4 级降级与 `0.00 px` 基线断言、暗色画布像素与 **15s 防死锁看门狗**、`SelectAndRefresh` + `LivePreview` 按键步进 |
| **L2：语义树与 `spmdctl` IPC 自省** | `spmdctl` + MyGo `plugins/automation` (`MYGO_AUTOMATION`) | 毫秒~百毫秒 | 全部 9 个标准 `SemanticId` 非零边界、`AppStateSnapshot` JSON 状态（标题/行尾/行列/脏位/`frame_seq`）、无头 Action 切换模式/大纲跳转/`Settle()` |
| **L3：实机合成器与端到端脚本** | `./scripts/verify-all-l3.sh`（Hyprland `0.57.2` Lua IPC 工作区 `99`）+ `cua-driver` `0.47.5` MCP（AT-SPI + `zwlr_screencopy`）+ Win11/WSL2 & macOS 真机 | ~30 s / 轮 | `xwayland: false`、`class == "spanmd"`、Option A 帧预算分级门禁、`cua-driver` 控件/键鼠交互与实拍截图视觉审校 |

## 2. 规范 `SemanticId` 全量清单（不变量 `I4`）

与已归档 Rust `crates/spanmd-automation` 对齐的核心控件 ID（MyGo 构建阶段必须绑定 `.Key(<ID>)` + `.Role(...)`）：

| SemanticId | 对应模块与控件 | 用途 |
| :--- | :--- | :--- |
| `workspace.sidebar` | 左侧文件树导航栏 | 目录展开、切换活动文件、边界与焦点断言 |
| `workspace.outline` | 文档标题大纲树 | 标题层级跳转与活跃章节跟踪 |
| `tabs.bar` | 顶部多文档标签栏 | 标签切换、关闭与脏标记检查 |
| `editor.canvas` | 主编辑/查看器容器（含模式状态视图） | 光标定位、文本输入、选区与滚动控制 |
| `editor.mode_badge` | 模式状态徽章 / 切换触发按钮 | 当前模式读数与点击切模式验收 |
| `statusbar.root` | 底部状态栏 | 行列号、行尾类型（`LF`/`CRLF`/`MIXED`）、总行数与降级提示 |
| `editor.source_pane` | 分栏模式左窗格（源码编辑器） | 分屏几何比例与源码滚轮/滚动同步验证 |
| `editor.preview_pane` | 分栏模式右窗格 / `Read` 预览画布 | `markdown.View` 公式、Mermaid 图表与 `Block` 边界采集 |
| `editor.active_block` | `LivePreview` 当前光标所在块 / 激活替换块 | 验证进入展码、离开折叠与定宽表格块高度 |

## 3. SLA 性能、体积与内存硬门槛（一票否决线）

以下指标均锚定 Spike 1–6 在 `Intel i5-9300H` / `Go 1.27.4` (`-trimpath -ldflags="-s -w"`, `CGO_ENABLED=0`) 的实测数据：

| 指标项 | Spike 实测基准 | **规格硬上限 / SLA** | 测量条件 |
| :--- | :--- | :--- | :--- |
| **`linux/amd64` 体积** | `16.44 MiB` (`17,236,231 B`)；PR-A0 **`18.02 MiB`**；PR-A1 **`18.08 MiB`** (`18,960,647 B`, `+68.0 KiB`) | **`<= 30.00 MiB`**（`31,457,280 B`，2026-12-13 用户决策放宽上限，保留 Pitfall 23 瘦身纪律；`spmdctl` `3.31 MiB <= 30.00 MiB`） | `CGO_ENABLED=0 -trimpath -ldflags="-s -w"` |
| **`windows/amd64` 体积** | `17.22 MiB`；PR-A0 **`18.84 MiB`**；PR-A1 **`18.90 MiB`** (`19,816,960 B`, `+64.5 KiB`) | **`<= 31.50 MiB`**（`33,030,144 B`，2026-12-13 等比放宽） | 同上 |
| **`darwin/arm64` 体积** | `15.41 MiB`；PR-A0 **`16.90 MiB`**；PR-A1 **`16.95 MiB`** (`17,775,842 B`, `+49.7 KiB`) | **`<= 28.50 MiB`**（`29,884,416 B`，2026-12-13 等比放宽） | 同上 |
| **`Precheck` 纯 ASCII 开销** | `12.70–108.3 ns/op` (`0 allocs`) | **`<= 200 ns/op` 且严格 `0 B/op, 0 allocs/op`** | `go test -bench` |
| **直出纯 ASCII 公式** | `73.28 µs` (`E=mc^2`) / `168.5 µs` (`\sum`) | **`<= 300 µs/op`** | 无缓存单次实测 |
| **Tier 1 降级公式** | `71.81–564.14 µs` | **单行 `<= 500 µs/op`；多行 `aligned <= 1.5 ms/op`** | 无缓存单次实测 |
| **缓存命中延迟** | `311.4 ns/op` (`1 alloc`) | **`<= 1 µs/op`** | LRU Hit |
| **200 KB / 1.24 MB 文档热路径** | PR-A1 实测：200KB AST+Sync **`648.0 µs`** (`29 allocs`)；1M 大小写不敏感查找 **`1.31 ms`** (`971.79 MB/s`)；表 #490 **`86.6 µs`**；1M `SyncFromEditor` **`2.27 ms`** (`51 allocs`)；5000 行侧栏首帧 **`2.95 ms`** | **200KB 增量 `<= 1 ms`；1M 检索 `<= 2 ms`；Split `LE64`/`GT64` 块锚 `0.0 px`** | `internal/{doc,ui}` 压测基准 |
| **UI 稳态无 GC 帧耗时（方案 A）** | **PR-A1 L3 全量**：M1 **`0.600ms`**、M2 3 轮 **`interactive_max=2.4–2.7ms`**（集成 suite `2.100ms`, 0 超标帧）、M3 **`interactive_max=1.700ms`**；**PR-15 300s 实机**：`p50=1.600ms`、`p95=5.200ms` | **稳态无 GC `p50 <= 5.0 ms`，长稳 `p95 <= 8.3 ms`；L3 稳态交互 `<= 8.3 ms`（冷挂载 `<= 20.0 ms`）；`GC p99 <= 15 ms`；`VmRSS` `<= +-10%`** | Hyprland `MYGO_FRAME_STATS=all` + `gctrace=1` |
| **渲染核心 `VmRSS` / 冷启** | `degrade-bench` `12.42–12.47 MiB RSS`，冷 init `1.23–1.33 ms` | **`degrade-bench` `VmRSS <= 20 MiB`；冷 init `<= 5 ms`** | `/proc/self/status` |

## 4. 分阶段实施路线（Phases G1–G4）与待真机验证清单

| 阶段 | 对标 Rust 里程碑 | 核心交付范围与退出门槛 |
| :--- | :--- | :--- |
| **Phase G1（已完成：`PR-01..PR-04` 全数合并 `master`）** | 地基 + `spanmd-fs` + `spanmd-render` | ① `PR-01` 落地 `go.mod`、`cmd/{spanmd,spmdctl}` 骨架与 `./scripts/check-gates.sh`；② `PR-02` 落地 `internal/fs` + `./scripts/verify-fs-live.sh`；③ `PR-03` 落地零分配 `Precheck` + 4 级降级；④ `PR-04` 落地 `go-mermaid`、`byteLRU`、`EngineService` 与 `./scripts/verify-render-rss.sh`（5 次独立冷启中位数 `0.939 ms`、全语料 `VmRSS 11.15 MiB`、缓存命中 `394.0 ns/op`、`BenchmarkMermaid_FlowchartCJK 43.589 µs/op` 及 12 公式/8 图表暗色双基线 PNG），并通过 G1 视觉门禁放行 |
| **Phase G2（已完成：`PR-05..PR-11` 全数合并 `master`）** | `M1` + `M2` + `M3` | `PR-05`–`PR-11` 已全部合入 `master`（`internal/doc`、`internal/automation`+`spmdctl`、M1/M2/M3 四模式编辑器、`ui.List` 虚拟化、Hyprland 204 KB 实机稳态 **`4.750 ms`**、`Ctrl+V` PNG 优先落盘、LivePreview 图像预览、2 MiB PNG 5 轮中位 **`10.2835 ms/op <= 300 ms`** 及隔离嵌套 Hyprland E2E） |
| **Phase G3（`PR-12`/`PR-13` 已合入 `master`，`PR-14` 挂起）** | `M1/M3 L3` + `M4` | **`PR-12` 与 `PR-13` 均已合入 `master` (`8ba2372`)**：`PR-12`（L3 套件 + `cua-driver`）与 `PR-13`（[`g3-linux-ime-dpi-report.md`](../../../../docs/research/g3-linux-ime-dpi-report.md)、`fcitx5` `1.0x–2.0x` 对齐 `0.00–1.00 px`、20 次预编辑中位 `0.500ms`；关闭 `§9.4` 缺口 #4）已合并；**`PR-14`（Windows 11 + WSL2 / Apple Silicon macOS 真机）因真机未就绪经用户 2026-12-10 21:44 拍板挂起等待真机（未标完成亦未跳过），改序先落地 `PR-15`；未完成 `PR-14`/`PR-15` 前不评估淘汰 Rust Golden Oracle** |
| **Phase G4（`PR-15` 已合入 `master`，`14/16`，`PR-16` 挂起）** | 稳态压测与运营 | **`PR-15` 已通过 Review Gate 并合入 `master`（`ad966d3`，`pr/15-soak-gpu-telemetry` @ `e08fb59`）**：[`docs/research/g4-soak-report.md`](../../../../docs/research/g4-soak-report.md) + [`scripts/verify-soak-200kb.sh`](../../../../scripts/verify-soak-200kb.sh)（60s `--quick` `p95=8.000ms` & **300s 完整长稳** `steady p50=1.600ms / p95=5.200ms`、`warmed GC p99=7.505ms`、`VmRSS` 末 3 分钟净漂移 `+2.72% / 5.89%`、`HandleCache=156/256`、`TierSourcePill` 有效 `4.23%` 语料 / `4.98%` 实机保持 `below_threshold`，`BenchmarkDense200KB_UIFrameProfile` `6.7552ms`，关闭 `§9.4` 缺口 #5）；**`PR-16` 须待 `PR-14` 真机完成并经用户拍板后方可启动** |

### 当前显式标注的 5 项待真机验证缺口（`SPEC-MYGO.md` §7.2 / 调研 §9.4）
1. **Windows 11 + WSL2 真机**（`Win32+D3D+DirectWrite`、冷启枚举、`\\wsl.localhost\` 根路径与 9P `Stat` 轮询实测）→ Phase G3 (`PR-14`，**当前挂起等待真机**)
2. **macOS (`darwin/arm64`) 真机**（Metal / CoreText 排版与 Cmd/IME）→ Phase G3 (`PR-14`，**当前挂起等待真机**)
3. ~~**系统剪贴板 PNG 图片读写与粘贴落盘 E2E**~~（**已于 PR-11 闭环**：`./scripts/verify-clipboard-isolated.sh` 经独立嵌套 `AQ_BACKENDS=wayland Hyprland` 实测跨进程 `mygo.Clipboard.Write(transfer.PNG, Concealed: true)` -> `Ctrl+V` 落盘 `./assets/` + Split/LivePreview 渲染 + 文本回退）
4. ~~**Hyprland 真机 `fcitx5` 中文候选框光标坐标跟随与多屏异构 DPI**~~（**已于 PR-13 闭环**：[`scripts/verify-ime-dpi-hyprland.sh`](../../../../scripts/verify-ime-dpi-hyprland.sh) 实测 `zwp_text_input_v3` + `wp_fractional_scale_v1` `1.0x/1.5x/2.0x` 对齐 `0.00–1.00 px`、20 次预编辑中位 `0.500 ms`；详见 [`g3-linux-ime-dpi-report.md`](../../../../docs/research/g3-linux-ime-dpi-report.md)）
5. ~~**200 KB+ 长文高频率混合滚动与 GC 稳态压测**~~（**已于 PR-15 合入 `master` `ad966d3` 闭环** [`scripts/verify-soak-200kb.sh`](../../../../scripts/verify-soak-200kb.sh) 300s 实机 `steady p50=1.600ms / p95=5.200ms`, `warmed GC p99=7.505ms`, `VmRSS +2.72%`, `HandleCache=156/256`, `TierSourcePill 4.23% 语料 / 4.98% 实机 below_threshold`；详见 [`g4-soak-report.md`](../../../../docs/research/g4-soak-report.md)）
