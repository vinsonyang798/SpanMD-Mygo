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
| **`linux/amd64` 体积** | `16.44 MiB` (`17,236,231 B`)；PR-11 实测 **`17.73 MiB`** (`18,592,007 B`) | **`<= 18.00 MiB`**（严禁迫近 `sobek` `27.23 MiB`） | `CGO_ENABLED=0 -trimpath -ldflags="-s -w"` |
| **`windows/amd64` 体积** | `17.22 MiB` (`18,054,144 B`)；PR-11 实测 **`18.53 MiB`** (`19,429,376 B`) | **`<= 19.00 MiB`** | 同上 |
| **`darwin/arm64` 体积** | `15.41 MiB` (`16,153,922 B`)；PR-11 实测 **`16.63 MiB`** (`17,438,946 B`) | **`<= 17.00 MiB`** | 同上 |
| **`Precheck` 纯 ASCII 开销** | `12.70–108.3 ns/op` (`0 allocs`) | **`<= 200 ns/op` 且严格 `0 B/op, 0 allocs/op`** | `go test -bench` |
| **直出纯 ASCII 公式** | `73.28 µs` (`E=mc^2`) / `168.5 µs` (`\sum`) | **`<= 300 µs/op`** | 无缓存单次实测 |
| **Tier 1 降级公式** | `71.81–564.14 µs` | **单行 `<= 500 µs/op`；多行 `aligned <= 1.5 ms/op`** | 无缓存单次实测 |
| **缓存命中延迟** | `311.4 ns/op` (`1 alloc`) | **`<= 1 µs/op`** | LRU Hit |
| **200 KB 文档解析与增量** | 冷 `3.515 ms`，AST 增量 `0.515 ms` (`5 allocs`)；PR-05 实测冷启 `4.006 ms`，AST 增量 `0.611 ms` (`6 allocs`)，全会话 `ApplyEdit` `0.618 ms` | **冷开 `<= 5 ms`；增量 `<= 1 ms`（AST+派生同步 `<= 10 allocs`）** | 200 KB 中英混合文档 |
| **UI 稳态无 GC 帧耗时（方案 A，2026-12-10 用户拍板）** | `PR-12` 3 轮全量 L3 实测：M1 `p50=0.600..0.750ms`；M2 `p50=1.350..1.450ms`，`interactive_max=5.600..7.500ms`，冷挂载最大 `14.2ms`；M3 `p50=0.200..0.300ms`，`interactive_max=3.100..3.400ms`（零超 `8.3ms`） | **稳态无 GC `p50 <= 5.0 ms`；全部稳态交互帧严格 `<= 8.3 ms`；冷模式切换/新标签/首次资源挂载硬顶 `<= 20.0 ms`（且须全列超 `8.3 ms` 帧明细与根因）** | Hyprland `MYGO_FRAME_STATS=all` + `lib-hyprland-l3.sh` |
| **渲染核心 `VmRSS` / 冷启** | `degrade-bench` `12.42–12.47 MiB RSS`，冷 init `1.23–1.33 ms` | **`degrade-bench` `VmRSS <= 20 MiB`；冷 init `<= 5 ms`** | `/proc/self/status` |

## 4. 分阶段实施路线（Phases G1–G4）与待真机验证清单

| 阶段 | 对标 Rust 里程碑 | 核心交付范围与退出门槛 |
| :--- | :--- | :--- |
| **Phase G1（已完成：`PR-01..PR-04` 全数合并 `master`）** | 地基 + `spanmd-fs` + `spanmd-render` | ① `PR-01` 落地 `go.mod`、`cmd/{spanmd,spmdctl}` 骨架与 `./scripts/check-gates.sh`；② `PR-02` 落地 `internal/fs` + `./scripts/verify-fs-live.sh`；③ `PR-03` 落地零分配 `Precheck` + 4 级降级；④ `PR-04` 落地 `go-mermaid`、`byteLRU`、`EngineService` 与 `./scripts/verify-render-rss.sh`（5 次独立冷启中位数 `0.939 ms`、全语料 `VmRSS 11.15 MiB`、缓存命中 `394.0 ns/op`、`BenchmarkMermaid_FlowchartCJK 43.589 µs/op` 及 12 公式/8 图表暗色双基线 PNG），并通过 G1 视觉门禁放行 |
| **Phase G2（已完成：`PR-05..PR-11` 全数合并 `master`）** | `M1` + `M2` + `M3` | `PR-05`–`PR-11` 已全部合入 `master`（`internal/doc`、`internal/automation`+`spmdctl`、M1/M2/M3 四模式编辑器、`ui.List` 虚拟化、Hyprland 204 KB 实机稳态 **`4.750 ms`**、`Ctrl+V` PNG 优先落盘、LivePreview 图像预览、2 MiB PNG 5 轮中位 **`10.2835 ms/op <= 300 ms`** 及隔离嵌套 Hyprland E2E） |
| **Phase G3（`PR-12`/`PR-13` 已合入 `master`，`13/16`）** | `M1/M3 L3` + `M4` | **`PR-12` 与 `PR-13` 均已合入 `master`**：`PR-12`（`verify-m{1,2,3}-hypruse.sh` + `verify-all-l3.sh` 3/3 + `cua-driver` 实测）与 `PR-13`（[`g3-linux-ime-dpi-report.md`](../../../../docs/research/g3-linux-ime-dpi-report.md)、[`scripts/verify-ime-dpi-hyprland.sh`](../../../../scripts/verify-ime-dpi-hyprland.sh) 实测 `fcitx5` Source/LivePreview `1.0x–2.0x` 对齐 `0.00–1.00 px <= 4.0 px`、20 次预编辑帧中位 `0.500ms`、多屏 `1.0x/1.5x/2.0x` DPI 切换与回退；`§9.4` 缺口 #4 已闭环）已通过 Review Gate 并合并（`473c481`）；暂停等待用户决策 **Windows 11 + WSL2 / Apple Silicon macOS 真机**（`PR-14`）或改序先做本地 `PR-15`；**仅在全量绿灯后才可评估淘汰 Rust Golden Oracle** |
| **Phase G4** | 稳态压测与运营 | 200 KB+ 密集公式+Mermaid 长文档连续编辑/滚动 GC 停顿与 `*ui.SVG` 显存池长稳压测；观测 Tier 2 胶囊命中率决定 Plan B 演进 |

### 当前显式标注的 5 项待真机验证缺口（`SPEC-MYGO.md` §7.2 / 调研 §9.4）
1. **Windows 11 + WSL2 真机**（`Win32+D3D+DirectWrite`、冷启枚举、`\\wsl.localhost\` 根路径与 9P `Stat` 轮询实测）→ Phase G3 (`PR-14`)
2. **macOS (`darwin/arm64`) 真机**（Metal / CoreText 排版与 Cmd/IME）→ Phase G3 (`PR-14`)
3. ~~**系统剪贴板 PNG 图片读写与粘贴落盘 E2E**~~（**已于 PR-11 闭环**：`./scripts/verify-clipboard-isolated.sh` 经独立嵌套 `AQ_BACKENDS=wayland Hyprland` 实测跨进程 `mygo.Clipboard.Write(transfer.PNG, Concealed: true)` -> `Ctrl+V` 落盘 `./assets/` + Split/LivePreview 渲染 + 文本回退）
4. ~~**Hyprland 真机 `fcitx5` 中文候选框光标坐标跟随与多屏异构 DPI**~~（**已于 PR-13 闭环**：[`scripts/verify-ime-dpi-hyprland.sh`](../../../../scripts/verify-ime-dpi-hyprland.sh) 实测 `zwp_text_input_v3` + `wp_fractional_scale_v1` `1.0x/1.5x/2.0x` 对齐 `0.00–1.00 px`、20 次预编辑中位 `0.500 ms`；详见 [`g3-linux-ime-dpi-report.md`](../../../../docs/research/g3-linux-ime-dpi-report.md)）
5. **200 KB+ 长文高频率混合滚动与 GC 稳态压测** → Phase G4 (`PR-15`)
