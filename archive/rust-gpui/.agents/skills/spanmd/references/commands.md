# 开发命令与构建验收流程

## 1. Omarchy 开发环境依赖初始化

```bash
# 安装 GPUI 原生 Wayland + Vulkan 编译依赖与命令行 JSON 工具
sudo pacman -S --needed base-devel vulkan-icd-loader vulkan-tools wayland libxkbcommon fontconfig freetype2 zstd pkgconf jq

# 检查 hypruse 环境就绪状态
hypruse doctor
```

> 安全建议：在 `~/.config/hypr/bindings.conf` 绑定紧急中断热键 `bind = SUPER SHIFT, BackSpace, exec, hypruse stop`。

---

## 2. Cargo 日常检查、构建与 L1 测试

```bash
# 全工作区类型检查（含测试与二进制目标）
cargo check --workspace --all-targets

# 严格 Clippy 静态检查（零警告门禁）
cargo clippy --workspace --all-targets -- -D warnings

# 运行全部单元测试与 GPUI 进程内无头测试 (L1，当前共 42 个测试)
cargo test --workspace

# 按子包独立运行纯算法/模块测试（毫秒级极速反馈）
cargo test -p spanmd-core        # 13 tests: Rope/UTF-16/CRLF/Undo/格式化/IME/GFM/Tree-sitter/LivePreview
cargo test -p spanmd-fs          # 13 tests: 异步 normalize_path/ListDirOptions/DataUri/save_pasted_image/watch
cargo test -p spanmd-render      # 5 tests: Typst Math/Mermaid YAML frontmatter/LRU/PNG
cargo test -p spanmd-automation  # 6 tests: NDJSON/双缓冲 Bounds/M3 状态字段/spmdctl CLI 端到端
cargo test -p spanmd-app         # 5 tests: PNG 编码 + M1/M2/M3 GPUI 全流程（编辑/IME/滚动同步/脏热刷新保护）

# 编译主程序 `spanmd` 与自动化客户端 `spmdctl`
cargo build --bins
```

---

## 3. L2 语义与坐标自省命令 (`spmdctl`)

启动带调试桥的 `spanmd` 实例后，可通过 `--sock` 参数或环境变量 `SPANMD_SOCK` 查询状态与坐标：

```bash
export SPANMD_SOCK="${XDG_RUNTIME_DIR:-/tmp}/spanmd-dev.sock"

# 连通性探测
target/debug/spmdctl ping

# 导出结构化应用状态 JSON（文件、行尾、模式、块/大纲数、光标、滚动、搜索、选区、Undo/Redo、激活块、IME、分栏同步、帧序号）
target/debug/spmdctl state

# 列出当前帧全部已注册容器与交互控件的窗口内逻辑坐标
target/debug/spmdctl bounds

# 查询单个语义控件坐标（例如主画布、源码面板、LivePreview 激活块或可点击预览块）
target/debug/spmdctl bounds editor.canvas
target/debug/spmdctl bounds editor.source_pane
target/debug/spmdctl bounds editor.active_block
target/debug/spmdctl bounds editor.preview.block.0

# 无头触发内部 GPUI Action
target/debug/spmdctl action window.force_repaint
target/debug/spmdctl action editor.cycle_mode
target/debug/spmdctl action outline.jump:2
target/debug/spmdctl action "search.find:Mermaid"
target/debug/spmdctl action pane.toggle_split
target/debug/spmdctl action editor.activate_block:2
target/debug/spmdctl action "editor.ime_preedit:实时同步"
target/debug/spmdctl action "editor.ime_commit:实时同步 "
```

---

## 4. L3 `hypruse` 后台无感黑盒验收脚本

所有实机窗口测试默认在独立后台工作区（`99..90`）静默执行，严禁抢占开发者当前桌面焦点与鼠标：

```bash
# M1 端到端后台验收（原生 Wayland、spmdctl 状态/Bounds、Ctrl+Shift+E、强制重绘与截图）
./scripts/verify-m1-hypruse.sh

# M2 端到端后台验收（多文件 .gitignore 工作区、14 个交互 Bounds、Ctrl+F 实机键盘输入/BackSpace/Return/Esc、
# Ctrl+2 源码大纲行跳转、多标签分栏、Typst/Mermaid/DataURI/脚注渲染、Markdown+本地 PNG 外部热刷新）
./scripts/verify-m2-hypruse.sh

# M3 端到端后台验收（Read 模式 IPC 写保护、Source 实机打字/Ctrl+B/Undo/Redo/LF 无损保存、Split 同步/每块 Bounds/
# CJK IME 预编辑与提交、LivePreview 块展开/Enter 空行光标/Up-Down 跨块折叠、脏缓冲非破坏性热刷新保护、
# 剪贴板 PNG 粘贴落盘 ./assets/ 与实时渲染、CRLF 字节级无损保存）
./scripts/verify-m3-hypruse.sh
```

### 后台 Wayland 窗口截图防旧帧两步法

在 Hyprland 不可见工作区（如 `99`）上，GPUI `gpui-pre-linux` 在每次 Vulkan 提交后进入 `FrameLoop::AwaitingCallback` 等待合成器 `wl_callback::Done`。截图前请先同步重绘并触发一次预热捕获，再截取稳定无损帧：

```bash
target/debug/spmdctl --sock "$SPANMD_SOCK" action window.force_repaint
hypruse screenshot --window "$WIN_ADDR" >/dev/null
sleep 0.25
hypruse screenshot --lossless --window "$WIN_ADDR" --out /tmp/spanmd-shot.png
```

---

## 5. 主程序快捷键速查（Linux / Windows）

| 快捷键 | Action | 功能 |
| :--- | :--- | :--- |
| `Ctrl+Shift+E` | `CycleEditorMode` | 循环切换模式 (`Read` → `Source` → `Split` → `LivePreview`) |
| `Ctrl+1` / `2` / `3` / `4` | `SetMode{Read,Source,Split,LivePreview}` | 直接切换对应编辑模式 |
| `Ctrl+O` | `OpenFile` | 后台异步打开原生文件选择器 (`rfd`) |
| `Ctrl+S` | `SaveDocument` | 后台原子保存当前文档（无损保留 `LF` / `CRLF` 与未修改语法） |
| `Ctrl+Z` / `Ctrl+Shift+Z` / `Ctrl+Y` | `Undo` / `Redo` | 撤销 / 重做（编辑模式） |
| `Ctrl+B` / `Ctrl+I` / `Ctrl+E` | `FormatBold` / `FormatItalic` / `FormatInlineCode` | 编辑模式 (`EditorCanvas`) 下切换 `**` / `*` / `` ` `` 包裹（`Read` 模式下 `Ctrl+B` 切换侧边栏） |
| `Ctrl+C` / `Ctrl+X` / `Ctrl+V` / `Ctrl+A` | `EditorCopy` / `EditorCut` / `EditorPaste` / `SelectAll` | 系统剪贴板读写（支持图片粘贴自动保存 `./assets/paste-*.png`）与全选 |
| `方向键` / `Ctrl+左右` / `Home` / `End` / `PgUp` / `PgDn` (+ `Shift`) | `Move*` / `Select*` | 光标与选区导航（`LivePreview` 下 `Up`/`Down` 跨块无缝折叠展开，`Source` 自动滚动跟随光标） |
| `Ctrl+F` | `FindInDocument` | 打开并聚焦文档内搜索栏（支持实时打字、`Backspace`、`Enter`/`Shift+Enter`） |
| `F3` / `Shift+F3` | `FindNextMatch` / `FindPrevMatch` | 跳转下一处 / 上一处搜索匹配 |
| `Escape` | `CloseSearch` | 关闭搜索栏并清除高亮 |
| `Ctrl+Shift+B`（以及 `Read` 模式 `Ctrl+B`） | `ToggleSidebar` | 切换左侧工作区文件树 |
| `Ctrl+Shift+O` | `ToggleOutline` | 切换右侧文档大纲面板 |
| `Ctrl+\` | `ToggleSplitPane` | 切换/关闭独立滚动双栏分屏 |
| `Ctrl+Tab` / `Ctrl+Shift+Tab` / `Ctrl+W` | `NextTab` / `PrevTab` / `CloseTab` | 标签页切换与关闭 |
| `Alt+Down` / `Alt+Up` | `JumpToNextHeading` / `JumpToPrevHeading` | 顺序跳转大纲标题 |
| `Ctrl+R` / `F5` | `ReloadDocument` | 从磁盘强制重新加载当前文档与本地图片 |
| `Ctrl+Shift+R` | `ForceRepaint` | 强制刷新窗口 |
| `Ctrl+Q` | `Quit` | 退出 SpanMD |
