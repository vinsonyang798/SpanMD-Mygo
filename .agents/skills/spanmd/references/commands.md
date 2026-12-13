# 开发、构建、验收命令与快捷键速查

> 相关来源：[`AGENTS.md`](../../../../AGENTS.md) · [`SPEC-MYGO.md`](../../../../docs/spec/SPEC-MYGO.md) · [`mygo-pure-go-spike-report.md`](../../../../docs/research/mygo-pure-go-spike-report.md#L575-L597)

## 1. Go 测试、基准与依赖纯净门禁（Phase G1 起适用）

```bash
# 一键全量静态门禁（I3/I6/I7/DAG/Pitfall 3&4 + go vet + 纯 Go/Race 测试 + 三端体积 SLA + 归档只读检查）
./scripts/check-gates.sh

# 全量纯 Go 单元测试（严格 CGO_ENABLED=0）
CGO_ENABLED=0 go test -count=1 ./...

# 竞态检测单元测试（Go -race 依赖 CGo，故独立拆为 CGO_ENABLED=1）
CGO_ENABLED=1 go test -race -count=1 ./...

# 关键零分配 Precheck 与渲染基准
CGO_ENABLED=0 go test -run=^$ -bench=BenchmarkPrecheck -benchmem ./internal/render
CGO_ENABLED=0 go test -run=^$ -bench='^(BenchmarkRender_CacheHit|BenchmarkMermaid_FlowchartCJK)$' -benchmem -count=5 ./internal/render

# Phase G1 独立冷进程冷启 / VmRSS / 暗色基线门禁（PR-04 起）
./scripts/verify-render-rss.sh

# Phase G2 200 KB 文档解析、增量编辑与 LivePreview 投影基准（PR-05 / PR-06）
CGO_ENABLED=0 go test -run=^$ -bench='^(BenchmarkDocParse200KB|BenchmarkDocIncrementalAST200KB|BenchmarkDocIncrementalEdit200KB|BenchmarkLivePreviewProject200KB)$' -benchmem -count=5 ./internal/doc

# Phase G2 L2 自动化 IPC Bridge 与 spmdctl 实盘 + CLI 性能验证（PR-07 起）
./scripts/verify-spmdctl-live.sh --perf
CGO_ENABLED=0 go test -run=^$ -bench=BenchmarkBridge -benchmem -count=5 ./internal/automation

# Phase G2 剪贴板 2 MiB PNG 粘贴端到端基准（PR-11）
CGO_ENABLED=0 go test -run=^$ -bench=BenchmarkPaste2MiBPNGEndToEnd -benchmem -count=5 ./internal/ui

# Phase G2 隔离 Wayland 剪贴板 PNG 写入/读取/Ctrl+V E2E（嵌套 Hyprland，不接触宿主剪贴板与焦点）
./scripts/verify-clipboard-isolated.sh

# Phase G3 Hyprland L3 统一端到端验证套件（M1+M2+M3，Option A 帧预算门禁，静默工作区 99）
./scripts/verify-all-l3.sh
./scripts/verify-m1-hypruse.sh
./scripts/verify-m2-hypruse.sh
./scripts/verify-m3-hypruse.sh
bash -n scripts/lib-hyprland-l3.sh scripts/verify-*.sh

# Phase G3 Hyprland 实机 fcitx5 IME 候选框对齐与 1.0x/1.5x/2.0x 异构多屏 DPI 验证（无焦无扰隔离嵌套 Hyprland + 3 无头输出）
SPANMD_SHOT_DIR=/tmp/spanmd-pr13-shots ./scripts/verify-ime-dpi-hyprland.sh

# Phase G4 200 KB+ 密集公式/Mermaid 长稳压测（60s 快速门禁与 300s 完整长稳 + Plan B / HandleCache / VmRSS / GC 审计）
./scripts/verify-soak-200kb.sh --quick --shot-dir /tmp/spanmd-pr15-shots
./scripts/verify-soak-200kb.sh --shot-dir /tmp/spanmd-pr15-shots
CGO_ENABLED=0 go test -run=^$ -bench='BenchmarkDocIncrementalEdit200KB|BenchmarkDocSyncASTViaBufferEdit200KB' -benchmem -count=5 ./internal/doc
CGO_ENABLED=0 go test -run=^$ -bench='BenchmarkDense200KBIncrementalEdit|BenchmarkDense200KB_UIFrameProfile' -benchmem -count=5 ./internal/ui
CGO_ENABLED=0 go test -run=^$ -bench='BenchmarkPrecheck|BenchmarkRender_CacheHit|BenchmarkSoak200KB' -benchmem -count=5 ./internal/render

# 不变量 I7 依赖纯净门禁（输出必须为空，非空则构建失败）
go list -deps ./cmd/spanmd | grep -iE 'sobek|wazero|qjs|mathjax|gotreesitter'

# 二进制符号体积排查（临时保留符号并统计 spanmd 与 mygo 泛型分布）
CGO_ENABLED=0 go build -trimpath -o /tmp/spanmd.sym ./cmd/spanmd && go tool nm -size /tmp/spanmd.sym | grep -E 'spanmd/|slices\.' | sort -rn | head -n 40 && rm -f /tmp/spanmd.sym
```

### 单机三端 `CGO_ENABLED=0` 交叉编译（`-trimpath -ldflags="-s -w"`）

```bash
# Linux (Omarchy / Hyprland 原生 Wayland + Vulkan，依赖目标机 libgtk-4.so.1 >= 4.14 与 libvulkan.so.1)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/spanmd ./cmd/spanmd

# Windows 11 + WSL2（零 MinGW / MSVC）
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/spanmd.exe ./cmd/spanmd

# macOS Apple Silicon（零 Xcode / osxcross）
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o bin/spanmd-darwin-arm64 ./cmd/spanmd

# 无头自动化 CLI
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/spmdctl ./cmd/spmdctl
```

- **二进制命名红线**：Linux 主二进制必须命名为 `spanmd`（或启动前显式设置 `g_set_prgname("spanmd")`），使 MyGo GLib `prgname` 与 Wayland `app_id` / Hyprland `class` 严格等于 `spanmd`（不变量 `I1`）。

## 2. `spmdctl` 与 `hypruse` 后台实机验证规范

### `spmdctl` 自动化接口（`SPANMD_SOCK` + `MYGO_AUTOMATION`）

| 命令 / 端点 | 用途 | 备注 |
| :--- | :--- | :--- |
| `SPANMD_SOCK` | `/tmp/spanmd-<id>.sock` (Linux/macOS) / Named Pipe `spanmd-<pid>` (Windows) | 兼容原 Rust IPC 协议语义 |
| `MYGO_AUTOMATION` | MyGo `plugins/automation` 运行时无障碍树端口 | 由 `internal/automation` 桥接至 `spmdctl` |
| `spmdctl ping` | 健康探测 | 返回进程与服务存活态 |
| `spmdctl state` | 读取完整 `AppStateSnapshot` JSON | 含 `window_title`, `active_file`, `line_ending`, `editor_mode`, `cursor_line/col`, `block_count`, `dirty`, `frame_seq` 等 |
| `spmdctl bounds [semantic_id]` | 查询全部或指定 `SemanticId` 的逻辑坐标框 | 基于 MyGo `plugins/automation` 唯一真源 |
| `spmdctl action <name>` | 触发任意 `Action`（如 `editor.cycle_mode`、`window.force_repaint`、`doc.read`、`workspace.info`） | 同步可观测状态迁移 |
| `spmdctl capture <out.png>` | 捕获窗口渲染图像 | 自动内部调用 `Settle()` 防止后台工作区滞后 |
| `spmdctl mcp [--root <dir>] [--read-only]` | 启动 stdio MCP Server（同时自动兼容 `NDJSON` 与 `Content-Length` 帧） | 优先叠加活体 GUI 缓冲，未运行仅在 `DialError` 走 `WorkspaceFs`（防脑裂） |
| `spmdctl ask [--root <dir>] [--dry-run] [--provider openai\|anthropic] <问题\|->` | 空间文档 AI 问答代理（默认只读，可选 `--allow-write`、`--json`） | 与 `mcp` 共享单一 `ToolRegistry` 16 工具 Schema |
| `spmdctl tools [--read-only]` / `search` / `read` | 列出工具 Schema JSON / BM25+CJK 空间检索 / 行片段+大纲读取 | 严守 `I3`/`I2`，零 GUI/渲染依赖 |

### `hypruse` / Hyprland 0.57.2 & `cua-driver` 后台实机验证规范（不抢占用户桌面焦点）

```bash
# 在后台隔离工作区（如 workspace 99 silent）执行 GUI 验证，严禁抢占焦点
export HYPRUSE_BACKGROUND=1
export HYPRUSE_CONFINE=launched
export MYGO_FRAME_STATS=all   # 打印 anim/layout/paint/present/other/allocs 与 Vulkan DMA-BUF 统计

# 1. Hyprland 0.57.2 Lua IPC 后台静默拉起（注意单键如 e/r 必须显式传 mods = ''）：
hyprctl eval "hl.dispatch(hl.dsp.exec_cmd('[workspace 99 silent] /tmp/.../run.sh'))"
hyprctl eval "hl.dispatch(hl.dsp.send_shortcut({ mods = 'CTRL', key = '2', window = 'address:${WIN_ADDR}' }))"

# 2. cua-driver 0.47.5 MCP 后台检查规范（仅用 delivery_mode: "background"，禁止 bring_to_front / foreground）：
#    - list_windows({app: "spanmd"}) -> 定位 pid & window_id
#    - P2 已知工具限制：(a) MyGo GTK4/Vulkan 画布在 AT-SPI 中仅返回根节点（elements=1），
#      须结合 max_image_dimension=0 视觉截图坐标或 spmdctl bounds 定位元素；
#      (b) 后台未聚焦工作区上 cua-driver scroll 滚轮事件无效，滚屏验证请改用 Ctrl+Home/End、
#      spmdctl action 或隔离嵌套 Hyprland 未遮挡虚拟输出 HL-100（详见 mygo-pitfalls.md）。
#    - click(x, y) / hotkey / type_text / press_key 均以 delivery_mode: "background" 精确投递至 Hyprland 窗口
#    - 隐藏工作区 99 上交互后先调 spmdctl action window.force_repaint（必要时补一次 Right 键或改用 spmdctl capture）
#    - 用 verify_state 断言窗口存在；退出后确认 list_windows 与 hyprctl clients -j 均为 0 窗口
```

## 3. 全平台 Action 与快捷键映射总表

与归档黄金基线 [`archive/rust-gpui/crates/spanmd-app/src/actions.rs`](../../../../archive/rust-gpui/crates/spanmd-app/src/actions.rs) 保持 100% 对等：

| Action / IPC 名称 | Linux / Windows | macOS | 作用域 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `editor.cycle_mode` | `Ctrl+Shift+E` | `Cmd+Shift+E` / `Ctrl+Shift+E` | 全局 | `Read -> Source -> Split -> LivePreview` 循环 |
| `editor.mode.read` | `Ctrl+1` | `Cmd+1` | 全局 | 切换只读视图 |
| `editor.mode.source` | `Ctrl+2` | `Cmd+2` | 全局 | 切换纯源码编辑 |
| `editor.mode.split` | `Ctrl+3` | `Cmd+3` | 全局 | 切换分栏源码+预览 |
| `editor.mode.live_preview` | `Ctrl+4` | `Cmd+4` | 全局 | 切换所见即所得实时预览 |
| `file.open_dialog` / `editor.save` / `document.reload` | `Ctrl+O` / `Ctrl+S` / `Ctrl+R` (`F5`) | `Cmd+O` / `Cmd+S` / `Cmd+R` | 全局 | 全部走 `WorkspaceFs`（`Ctrl+O` 先行 `NO_AUTO_START` Portal 预检再在协程调 `mygo.Dialog.Open`，失败/阻塞即报错并唤起 `OpenPathBar` 降级） |
| `file.open_path_bar` / `file.open_path_submit` / `file.open_path_close` | 内联开启 / `Enter` / `Esc` | 同左 | 全局/`OpenPathBar` | 当原生选文件门户不可用或 via IPC 显式呼出 `OpenPathBar` 时，经 `file.open:<path>` -> `WorkspaceFs` 打开并还原焦点 |
| `search.find` / `next` / `prev` / `close` | `Ctrl+F` / `F3` / `Shift+F3` / `Esc` | `Cmd+F` / `Cmd+G` / `Cmd+Shift+G` / `Esc` | 全局/搜索栏 | 驱动查找条并经 `SelectAndRefresh()` + Read 预览跳转；`Esc` 在编辑态还焦给编辑器 |
| `workspace.toggle_sidebar` / `toggle_outline` | `Ctrl+Shift+B` (`Ctrl+B` 非编辑态) / `Ctrl+Shift+O` | `Cmd+Shift+B` / `Cmd+Shift+O` | 全局 | 开关侧栏文件树 / 大纲树 |
| `pane.toggle_split` / `tabs.{next,prev,close}` | `Ctrl+\` / `Ctrl+(Shift)+Tab` / `Ctrl+W` | `Cmd+\` / `Ctrl+(Shift)+Tab` / `Cmd+W` | 全局 | 分屏开关与多标签导航 |
| `outline.jump_next` / `jump_prev` | `Alt+PageDown` / `Alt+PageUp` | `Alt+PageDown` / `Alt+PageUp` | 全局 | 标题大纲上下节跳转（PR-A2 方案 B 改绑，将 `Alt+Up/Down` 归还行/块移动） |
| `window.force_repaint` | `Ctrl+Shift+R` | `Cmd+Shift+R` | 全局 | 破除 Hyprland 隐藏工作区 VSync `idle` 节流 |
| `doc.{read,outline,apply_edit}` / `workspace.info` | （仅 `spmdctl` / `SPANMD_SOCK`） | 同左 | IPC / `EditorCanvas` | 读取活动/已开标签缓冲、大纲与工作区态，或校验 `expected_sha256` 后以单步撤销写入开放编辑器 |
| `render.metrics` | （仅 `spmdctl action` / `Dispatch`） | 同左 | 全局（只读） | 返回 JSON：`bridge_stats`（LRU 水位/命中/淘汰）、`render_metrics`（Tier 0–3 统计与 Plan B 比率）、`engine_stats` 与 Go `runtime` 内存读数 |
| `editor.{undo,redo,bold,italic,inline_code,cut,paste}` | `Ctrl+Z`, `Ctrl+Shift+Z`/`Y`, `Ctrl+B/I/E`, `Ctrl+X`, `Ctrl+V` | `Cmd+...` | `EditorCanvas` | `Ctrl+B` 编辑聚焦时覆盖为加粗；`Ctrl+X` 经 `ClipboardWriter` 剪切；`Ctrl+V` 检出 PNG 优先落盘 `./assets/` 并渲染（`SearchBar` 保留原生文本剪切/粘贴）；`Shift+Tab` 在非缩进行消费事件保持编辑器焦点 |
| `editor.move_lines_up` / `move_lines_down` | `Alt+Up` / `Alt+Down` | `Alt+Up` / `Alt+Down` | `EditorCanvas` / 表格单元格 | `Source`/`Split` 逐行移动；`LivePreview` 保护表格表头/分隔线并支持围栏原子跨块（单步撤销）；就地表格内交换相邻体行；`ModeRead` 与 IME（`imeMarkedText` / 原生 `InputCompose`）期拦截 |
| `editor.toggle_table_source` | `Ctrl+Shift+T`（或双击表头分隔条）；表内导航 `Tab`/`Shift+Tab`/`Enter`（非最后一行下移、末行续行、空尾行双击 `Enter` 删除并退出）/`Shift+Enter`/`Up`/`Down`（折行单元格优先行内上下移动，EOF 末行 `Down` 补换行离表）/`Esc` | `Cmd+Shift+T`（导航键同左） | `EditorCanvas` / `LivePreview` 表格单元格 | 在 `LivePreview` 保持渲染态点击单格就地编辑（保留对齐行、行尾与 `\|` 转义、多行粘贴压平与 IME 预编辑隔离）；`Ctrl+Shift+T` 或双击表头底边切换原始 Markdown 源码，光标离开表格自动折回 |
| `editor.table.{insert_row_below,delete_row,insert_col_right,delete_col,reset_col_widths}` | 底部操作条（`+Row`/`-Row`/`+Col`/`-Col`/`Reset W`）/ 列缝拖拽与双击 / 2D 选区（拖选/`Shift+Click`/`Shift+Arrow`/`Cmd+C` TSV/`Backspace`/`Delete` 清空） | 同左 | `EditorCanvas` / `LivePreview` 表格 | 视图态列宽占比（相邻守恒、`>=48px`、`<=6px` 吸附 `50/50`、`Reset W` 等分，**绝不写 HTML `<table>`**）；2D 清空与行列增删均走单步撤销并保护表头/分隔行，只读模式允许 `reset_col_widths` 拦写操作 |
| `wiki.{open_link:<dest>,backlinks,rename:<json>}` | Read/Split `OnLink`、LivePreview `↗`、Outline Backlinks 点击 / 窗口 `OnFileDrop` / `Dispatch` | 同左 | 全局 / `Read`/`Split`/`LivePreview`/`OutlinePanel` | 全组只读放行；`open_link` 支持 `spanmd-wiki:`/`#anchor`/外链/相对 `.md`；`backlinks` 返回 Live Overlay 实时入链；`rename` 先经 `WorkspaceFs.Rename` 再无损替换引用 `TargetStart..TargetEnd` |
| `space.{add,switch,remove}:<arg>` / `space.list` | Sidebar 顶部 Space 切换条（`sidebar.space.*`）/ `Dispatch` / CLI `spaces.json`（`SPANMD_SPACES_FILE`） | 同左 | 全局 / `WorkspaceSidebar` | 全组只读放行；Folder-as-Space（空目录不写入），最长 `Root` 前缀优先命中否则入 `"external"` 显式清单（严禁扫描/监视外部父目录），`v1` 配置仅水合活跃 Space 其余懒加载 |
| `bookmark.toggle` / `bookmark.{jump,remove}:<id>` / `bookmark.list` | `Ctrl+Alt+B` / `OutlinePanel` `★`/`×` / `Dispatch` | `Cmd+Alt+B` / `OutlinePanel` / `Dispatch` | 全局 / `OutlinePanel` | 全组只读放行；纯 Sidecar `bookmarks.json`（`SPANMD_BOOKMARKS_FILE`）零 `.md` 改动、80 rune 摘录最近邻重绑定与文件改名迁移 |
| `search.replace_text:<text>` / `search.replace` / `search.replace_all` | 替换框 `Enter` / `Shift+Enter` / `Replace` / `All` 按钮 / `Dispatch` | 同左 | `SearchBar`（可编辑态） | `ModeRead` 隐藏工具行保持 `40px` 查找栏；`replace`/`replace_all` 受 `RequiresEditableMode=true` 保护，走单步 `Buffer.Transact` 撤销并保真 `LF`/`CRLF`/`MIXED` |
| `editor.paste_image_b64:<b64>` | （仅 `spmdctl action` / `Dispatch`） | 同左 | IPC | 免剪贴板注入 base64 PNG 落盘并插入段落隔离图片链接（L3 自动验证用） |

> **全局挂载约束**：全局快捷键必须挂载于 Window / 应用菜单栏（Menu Shortcuts），防止 `ui.Dynamic` 切换视图销毁获焦控件后丢失快捷键响应。

## 4. 归档 Rust 黄金基线（Golden Oracle）与 Spike 复跑索引

```bash
# 只读校验归档的 Rust workspace 结构（无需编辑 archive/rust-gpui/）
cargo metadata --manifest-path archive/rust-gpui/Cargo.toml --no-deps --format-version 1 > /dev/null

# 如需运行原版 Rust M1-M3 L1 测试以核对行为基准
cargo test --manifest-path archive/rust-gpui/Cargo.toml --workspace
```

- Spike 1–6 全套隔离代码、体积探针、Benchmark 命令与日志/截图目录索引（位于 conversation `$SCRATCH/mygo-spikes`）详见：[`mygo-pure-go-spike-report.md` 第 10 节](../../../../docs/research/mygo-pure-go-spike-report.md#L575-L602)。
