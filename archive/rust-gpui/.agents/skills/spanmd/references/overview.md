# SpanMD 项目概览与架构

## 1. 核心定位与目标平台

**SpanMD** 是一款基于 **Rust + GPUI (`gpui-kit` 0.11)** 构建的高性能跨平台 Markdown 查看与编辑工具，完全脱离浏览器内核（零 Electron / WebView 开销）。名称 **SpanMD** 既指编辑器内核的源码字节区间映射（**Byte Span**），也代表横跨 Linux、Windows 与 WSL2 系统边界的能力。

- **Phase 1（首发宿主）**：**Omarchy**（Arch Linux + Hyprland，原生 Wayland + Vulkan），已完成 M1 + M2 + M3 全功能交互式编辑器与 AI 全自动闭环验收基座。
- **Phase 2（目标移植）**：**Windows 11**（Win32 + DirectX 11 + DirectWrite），一等公民支持读写与热刷新 **WSL2**（`\\wsl.localhost\<Distro>\`）内的 Markdown 文档。

### 全局命名规范
- **可执行文件**：主 GUI 程序 `spanmd`（推荐终端别名 `spmd`）；自动化自省 CLI `spmdctl`。
- **窗口标识**：Wayland `app_id` / Hyprland `class` 固定为 `spanmd`；窗口标题格式为 `<filename>[*] [<Mode>] - SpanMD`。
- **IPC 端点**：环境变量 `SPANMD_SOCK`（CLI 参数 `--automation-sock <endpoint>`；Linux 为 `${XDG_RUNTIME_DIR:-/tmp}/spanmd-<id>.sock`，Windows 为 Named Pipe `spanmd-<pid>`）。

---

## 2. 五条不可妥协的架构红线

1. **I1 — Linux 强制原生 Wayland (`xwayland: false`)**：`gpui-kit` 采用 `default-features = false, features = ["component", "assets"]` 显式剔除 `x11` 后端，严禁回退 XWayland，确保 `hypruse` 后台 `sendshortcut` 隔离可靠。
2. **I2 — 纯文本单一事实源与行尾零损保留**：以 `ropey::Rope` 为唯一事实源；加载时探测 `LF` / `CRLF` 并在保存时原样写回（含孤立 `\r` 保留与 Undo 干净水位标记 `dirty == false`），严禁重写未修改语法。
3. **I3 — UI 层零裸文件系统与零主线程阻塞 I/O**：`crates/spanmd-app` 严禁直接调用 `std::fs`、裸调 `wsl.exe` 或在 UI 线程调用阻塞路径规范化/剪贴板读取；所有 `normalize_path`、`metadata`、`read_document`、`write_document`、`read_bytes`、`write_bytes`、`save_pasted_image`、`list_dir_with_options`、`resolve_asset`、`watch`、`arboard` 剪贴板读写与 `rfd` 文件选择框均通过 `cx.background_executor()` 异步执行。
4. **I4 — 100% Action 驱动与坐标可自省**：所有交互能力（含模式切换 `Ctrl+1..4` / `Ctrl+Shift+E`、打开文件 `Ctrl+O`、保存 `Ctrl+S`、撤销/重做 `Ctrl+Z`/`Ctrl+Shift+Z`/`Ctrl+Y`、格式化 `Ctrl+B`/`I`/`E`、剪贴板 `Ctrl+C`/`X`/`V`/`A`、文档内搜索 `Ctrl+F` / `F3` / `Esc`、侧边栏/大纲/分栏/标签切换、强制重绘 `Ctrl+Shift+R`）均绑定 GPUI `Action` 与快捷键；所有核心容器及全部交互控件（含 `editor.source_pane`、`editor.preview_pane`、`editor.active_block`、`editor.preview.block.<idx>`、标签项、工具栏按钮、目录树项、大纲项、搜索栏按钮）均在 `prepaint` 阶段向 `AutomationRegistry` 注册 `SemanticId` 与 `LogicalBounds`。
5. **I5 — 平台解耦字体栈 (`ThemeTypography`) 与主题色板 (`ThemePalette`)**：所有视图与编辑器画布统一通过 `crates/spanmd-app/src/theme.rs` 中的 `ThemeTypography`（Linux 默认 `Noto Sans CJK SC` + `JetBrains Mono`；Windows 默认 `Microsoft YaHei UI` + `Cascadia Mono`）与 `ThemePalette` 渲染，严禁硬编码字体名或散落 RGBA 字面量。

---

## 3. Cargo Workspace 模块边界与实际源码结构（5 Crates）

| 子 Crate | 源码模块与职责 | 核心依赖 | 禁止依赖 |
| :--- | :--- | :--- | :--- |
| `crates/spanmd-fs` | `error.rs`, `local.rs`, `path.rs`, `types.rs`, `watch.rs`：异步 `WorkspaceFs`（含异步 `normalize_path`、`ListDirOptions` 深度/条数限流、跳过无权限子目录、`.gitignore` 剪枝、`LF`/`CRLF` 原子读写、`write_bytes`、`save_pasted_image` 自动落盘 `./assets/paste-*.png`、`ResolvedAsset::{Local,DataUri,External}`、兼容原子重命名的 `watch` 与 `parse_wsl_unc_root`） | `smol`, `notify 8.2`, `ignore 0.4`, `dunce 1.0`, `async-trait`, `blake3` | 严禁依赖 GPUI |
| `crates/spanmd-core` | `buffer/{mod,formatting,ime}.rs`, `highlight.rs`, `live_preview.rs`, `markdown.rs`, `mode.rs`, `syntax_tree.rs`：`Rope` 缓冲单一事实源 + UTF-8/UTF-16 双向映射 + Undo/Redo 干净水位 + CJK IME 预编辑/提交脏状态维护 + 行内格式化包裹、`pulldown-cmark` GFM + 数学 + Mermaid + 结构化脚注、`syntect` 代码高亮、`tree-sitter-md` 双层增量 AST 与逐行源码高亮 (`SyntaxTreeState::highlight_lines`)、`LivePreviewState`（含 `Enter` 空行光标展开保护） | `ropey 1.6`, `pulldown-cmark 0.13`, `tree-sitter 0.27`, `tree-sitter-md 0.5`, `syntect 5.3` | 严禁依赖 GPUI 或直接 FS |
| `crates/spanmd-render` | `cache.rs`, `error.rs`, `math.rs`, `mermaid.rs`, `raster.rs`：`typst` + `typst-svg` + `mitex` 公式渲染、`mermaid-rs-renderer`（支持跳过 YAML `---` frontmatter 与 `%%` 注释）、`blake3` 内容哈希 LRU 缓存、HiDPI PNG 光栅化与结构化降级 (`RenderFallback`) | `typst 0.15`, `typst-svg 0.15`, `typst-assets 0.15`, `mitex 0.2`, `mermaid-rs-renderer 0.3`, `resvg 0.47`, `blake3`, `lru` | 严禁依赖 GPUI |
| `crates/spanmd-automation` | `lib.rs`, `bin/spmdctl.rs`：跨平台 `interprocess` LocalSocket NDJSON 服务端、双缓冲防竞态 `AutomationRegistry`（`begin_frame`/`record_bounds`/`commit_frame`）、`AppStateSnapshot`（含搜索及 M3 选区/撤销/重做/激活块/IME/分栏同步字段）、`semantic_ids` 常量与 `spmdctl` CLI | `interprocess 2.4`, `parking_lot`, `serde`, `serde_json`, `clap 4.6` | 严禁依赖 GPUI |
| `crates/spanmd-app` | `main.rs`, `lib.rs`, `actions.rs`, `bounds.rs`, `theme.rs`, `svg_raster.rs`, `markdown_view.rs`, `editor_input.rs`, `clipboard.rs`, `app_view/{mod,tabs,assets,ipc,panels,editor}.rs`：GPUI 原生 Wayland 窗口壳、`EditorCanvasElement` 自定义 GPU 文本塑形/选区/光标/IME 预编辑画布、`EntityInputHandler` CJK IME 桥接、Linux `arboard` (`wayland-data-control`) 剪贴板图片粘贴、持久化 `ScrollHandle` 分栏与 `Split` 滚轮双向同步、非破坏性脏缓冲热刷新保护、`Read` 模式 IPC 写保护 | `gpui-kit 0.11`（无 `x11`）+ 4 个内部子包、`arboard`（Linux 启用 `wayland-data-control`）, `rfd`, `image`, `resvg`, `blake3`, `smol` | 严禁直接调用 `std::fs` |

---

## 4. 编辑模式设计

- **`Read`（纯阅读，`Ctrl+1`）**：秒开渲染、完整 GFM（标题/表格/任务列表/引用/结构化脚注/嵌套链接图片与公式）、大纲跳转、文档内搜索高亮、外部磁盘修改自动热刷新且保持滚动位置；IPC 与键盘写操作均受只读守卫保护。
- **`Source`（纯源码，`Ctrl+2`）**：基于 `EditorCanvasElement` 与 `tree-sitter-md` 实时高亮的等宽交互编辑器，支持键盘/指针选区、行内格式化、Undo/Redo、像素级大纲/搜索跳转、光标视口自动跟随、CJK IME 预编辑与图片粘贴落盘。
- **`Split`（分栏同步，`Ctrl+3`）**：左侧交互源码编辑器 + 右侧实时渲染预览，支持光标跟随同步、滚轮双向防抖同步（`on_scroll` + `SplitSyncOrigin` 防乒乓守卫）以及点击预览块定位源码行。
- **`LivePreview`（实时预览，`Ctrl+4`）**：Obsidian 风格行内所见即所得，仅当前光标所在块展开为可编辑 `EditorCanvasElement`（支持 `Up`/`Down` 跨块无缝折叠展开与块尾 `Enter` 空行光标/IME 锚定），点击任意渲染块（`editor.preview.block.<idx>`）即可展开编辑。

---

## 5. 四阶段迭代里程碑

- **M1（验证基建先行 — ✅ 已完成）**：5 子包零警告编译、原生 Wayland 壳（`xwayland: false`, `class: spanmd`）、`spmdctl` 双缓冲自省桥，以及 `./scripts/verify-m1-hypruse.sh` 后台端到端闭环验收通过。
- **M2（极速只读查看器 — ✅ 已完成）**：`.gitignore` 剪枝目录树、多标签与独立滚动分栏、全量 GFM + 表格换行与居中代码胶囊 + 结构化脚注、`syntect` 代码高亮、Typst 内联/块级公式、Mermaid（含 YAML frontmatter）、本地 PNG 与 RFC 2397 `data:` 图片、`Ctrl+F` 实机键盘搜索栏、大纲跳转、外部修改热刷新（含图片失效重载），以及 `./scripts/verify-m2-hypruse.sh` 全自动验收通过。
- **M3（编辑器内核与双模切换 — ✅ 已完成）**：`Rope` 编辑/Undo/Redo 事务、行内格式化 (`Ctrl+B`/`I`/`E`)、`tree-sitter-md` 源码高亮、`Source` 像素级滚动与视口跟随、`Split` 滚轮/光标双向同步、`LivePreview` 块级展开与空行光标/IME 对齐、`EntityInputHandler` CJK+Emoji UTF-16 预编辑、非破坏性脏缓冲热刷新保护、剪贴板 PNG 粘贴落盘 `./assets/`（Linux `wayland-data-control`）、`LF`/`CRLF` 无损保存，以及 `./scripts/verify-m3-hypruse.sh` 全自动黑盒验收通过。
- **M4（Windows 11 & WSL2 移植 — 下一步）**：DirectX 11 + DirectWrite 字重与多屏高 DPI 校准、`WinUncWslFs` 异步唤醒休眠 WSL 发行版、WSL 根路径图片映射、`PollWatcher` 热刷新与 `LF` 行尾无损保存。
