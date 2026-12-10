# 三层自动化验证架构与 `hypruse` 驱动规范

## 1. 为什么需要三层验证闭环？

GPUI 直接向 Vulkan（Linux）或 DirectX 11（Windows）画布自绘 UI，在 Linux 上存在三个与常规 GTK/Qt 应用截然不同的自动化特征：

1. **无 Linux AT-SPI 无障碍树**：`hypruse` 的 `ui`、`marks` 与 `click_ui` 无法通过 D-Bus 读取到内部控件节点（`accessibility: none`）。
2. **XWayland 后台发键限制**：Hyprland 在 XWayland 窗口间投递 `sendshortcut` 会误发给当前焦点窗口，因此 `hypruse` 直接拒绝向 `xwayland: true` 窗口后台发键。SpanMD 通过 `gpui-kit` 关闭默认 `x11` 特性，强制原生 Wayland。
3. **后台工作区鼠标拦截与 `wl_surface.frame` 节流**：后台隔离模式（`HYPRUSE_BACKGROUND=1`）禁止移动硬件光标以保护开发者桌面；同时 Hyprland 不会对隐藏工作区（如 `99`）持续派发 `wl_callback::Done`，导致 `gpui-pre-linux` 在首次提交后停留在 `FrameLoop::AwaitingCallback`。

因此 SpanMD 采用 **L1 + L2 + L3** 互补架构：

| 层级 | 工具链 | 覆盖职责 | 跨平台复用性 |
| :--- | :--- | :--- | :--- |
| **L1：进程内测试** | `cargo test` + `#[gpui_kit::test]` (`TestAppContext` / `VisualTestContext`) | 承载核心回归（42/42 tests）：Rope/UTF-16/CRLF、GFM/脚注/Mermaid frontmatter、模拟快捷键与搜索打字、编辑/Undo/Redo/行内格式化、`EntityInputHandler` CJK+Emoji IME `bounds_for_range`、`Source` 像素级滚动与视口跟随、`Split` 滚轮双向同步、`LivePreview` 块尾空行光标、非破坏性脏热刷新保护、`Read` 模式写拦截 | Linux / Windows 100% 通用 |
| **L2：语义与几何自省桥** | `spanmd-automation` + `spmdctl` | 补齐 AT-SPI：双缓冲 `AutomationRegistry` 导出 `AppStateSnapshot`、查询 `prepaint` 采集的 `SemanticId -> LogicalBounds`、无头派发 `IpcAction`（含 `Read` 模式写保护校验） | Linux (UDS) / Windows (Named Pipe) 100% 通用 |
| **L3：合成器与真机 GPU 验收** | `hypruse` + `scripts/verify-m{1,2,3}-hypruse.sh` | 校验原生 Wayland、窗口标题联动、后台 `sendshortcut` 快捷键与实机打字/搜索/编辑/保存、CJK IME 预编辑提交、剪贴板 PNG 粘贴落盘、真实 Vulkan 无损截图视觉审查（`tree-sitter-md` 高亮/字体/公式/图表/表格/图片/热刷新） | Omarchy 专用（Windows 侧替换为 Win 截图脚本 + `spmdctl`） |

---

## 2. 双缓冲 Bounds 采集与后台 Wayland 帧刷新机制

- **`TrackFrameRoot` + `TrackBounds` (`crates/spanmd-app/src/bounds.rs`)**：
  - `TrackBounds` 零布局开销地包装子元素，在 GPUI `prepaint` 阶段将窗口内逻辑坐标 `LogicalBounds` 写入 staging 表。
  - `TrackFrameRoot` 包装根视图：在 `prepaint` 开始调用 `registry.begin_frame()`，待所有子节点 `prepaint` 完成后同步最新 `scroll_handle.offset().y` 至状态快照，最后调用 `registry.commit_frame()` 原子交换 staging → published 并递增 `frame_seq`，彻底消除帧中空表竞态。
- **`window.force_repaint` 同步绘制**：
  - 自动化指令通道在 GPUI 主线程执行 `window.refresh(); let arena = window.draw(cx); arena.clear(cx);`，即使隐藏工作区暂未收到 `wl_callback::Done`，也能立刻递增 `frame_seq`、刷新全部 `LogicalBounds` 与 `scroll_offset_y` 并置位 `needs_present = true`。
  - 随后在 L3 脚本中先执行一次 `hypruse screenshot --window <addr>`（触发 Hyprland 向表面派发 `wl_callback::Done` 使 GPUI 立即 `present()` 新 Vulkan 缓冲），短暂等待后二次 `--lossless --out` 即可稳定截得当前最新帧。

---

## 3. 全量 `SemanticId` 注册清单

命名格式统一为 `<domain>.<component>[.<item>]`。已卸载控件（如隐藏侧边栏或关闭搜索栏）会在下一帧 `commit_frame()` 时自动剪除：

| `SemanticId` | 角色 (`role`) | 说明 |
| :--- | :--- | :--- |
| `workspace.sidebar` | `panel` | 左侧工作区目录树容器 |
| `workspace.sidebar.item.<idx>` | `treeitem` | 目录树可见文件/文件夹交互行 |
| `workspace.outline` | `panel` | 右侧文档标题大纲导航容器 |
| `workspace.outline.item.<idx>` | `treeitem` | 大纲标题跳转交互行 |
| `tabs.bar` | `tablist` | 顶部多文档标签与工具栏容器 |
| `tabs.item.<idx>` | `tab` | 单个已打开文档标签按钮 |
| `toolbar.toggle_sidebar` | `button` | 工具栏「Files」侧边栏开关 |
| `toolbar.open_file` | `button` | 工具栏「Open」打开文件按钮 |
| `toolbar.search` | `button` | 工具栏「Find」搜索开关按钮 |
| `toolbar.toggle_split` | `button` | 工具栏「Split Pane / Unsplit」分栏按钮 |
| `toolbar.toggle_outline` | `button` | 工具栏「Outline」大纲开关 |
| `editor.mode_badge` | `button` | 编辑模式指示器与点击切换按钮 |
| `editor.canvas` | `document` | 核心 Markdown 阅读/源码/分栏/预览视口画布 |
| `editor.source_pane` | `textbox` | `Source` / `Split` 左侧可交互源码编辑面板 |
| `editor.preview_pane` | `document` | `Split` 右侧同步预览面板 |
| `editor.active_block` | `textbox` | `LivePreview` 当前光标展开的行内编辑块 |
| `editor.preview.block.<idx>` | `region` | `Split` / `LivePreview` 中每个可点击定位/展开的渲染块 |
| `search.bar` | `search` | `Ctrl+F` 文档内搜索栏容器（仅打开时存在） |
| `search.prev` / `search.next` / `search.close` | `button` | 搜索栏上一项 / 下一项 / 关闭按钮 |
| `statusbar.root` | `status` | 底部状态栏（路径、错误摘要、行列号、块/标题数、编码、`LF`/`CRLF`、模式） |

---

## 4. `hypruse` 安全操作铁律与 Author/Verifier 分离

1. **默认后台静默**：始终设置 `HYPRUSE_BACKGROUND=1`、`HYPRUSE_CONFINE=launched`、`HYPRUSE_JOURNAL=1`，且 `keyboard` / `screenshot` 必须显式指定 `--window <addr>`，脚本退出时必须 `trap cleanup EXIT` 关闭窗口并清理临时 `.sock`/目录。
2. **提取 `hypruse launch --json` 窗口地址**：兼容嵌套结果结构 `jq -r '.result.address // .address // empty'`。
3. **Author 与 Verifier 分离**：编码智能体完成实现、L1 测试与零警告 Clippy；独立 Verifier 黑盒运行 `./scripts/verify-m1-hypruse.sh`、`./scripts/verify-m2-hypruse.sh`、`./scripts/verify-m3-hypruse.sh` 并读取真实 PNG 截图审查视觉排版。
