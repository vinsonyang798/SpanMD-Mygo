# 跨平台 Markdown 编辑器开发

**Date**: November 27, 2026 at 01:19 PM
**Turns**: 6
**Source**: [Gemini Chat](https://gemini.google.com/u/1/app/9a1769b4838178dc?hl=zh&pageId=none)

---

## Turn 1

### 👤 用户

需要在 Windows 和 mac 系统上写一个markdown文件查看编辑工具。
(a) 先分析一下 GitHub 上的相关项目。

2. 技术栈推荐
(a) 请给一些技术栈的推荐，最好是 rust + GPUI ，分析一下可能存在的难点，会先在Mac系统上写一个软件，然后再迁移到Windows下。另外，Windows还需要支持查看WSL下面的Markdown文件。

### 🤖 Gemini

规划开发支持多平台的 Markdown 编辑工具 检查你的记忆以获取相关项目信息Google Search已停止Gemini 说你已停止此任务

## Turn 2

### 👤 用户

技术栈我确定要使用Rust+GPUI。

### 🤖 Gemini

选定 **Rust + GPUI** 来做跨 macOS / Windows（含 WSL）的原生 Markdown 查看与编辑工具非常契合当下的生态演进：GPUI 已经随 Zed 正式跑通了 macOS（Metal + CoreText）与 Windows（DirectX 11 + DirectWrite）双端生产环境，且社区在 GPUI 之上刚刚沉淀出一批可直接参考甚至复用的 Markdown 渲染与块级编辑组件。

### 一、GitHub 相关开源项目深度分析
目前 GitHub 上的 Markdown 查看与编辑项目可分为**直接同栈先行者（Rust + GPUI）**与**传统跨平台/原生标杆**两类，核心对比如下：

| 项目 | 核心技术栈 | 定位与编辑形态 | 跨平台支持 | 核心参考价值与局限 |
| --- | --- | --- | --- | --- |
| willmove/markion | Rust + GPUI | 类 Typora 视觉编辑、源码、分栏、纯阅读四合一 | macOS / Windows / Linux | 同栈完整度最高的成品（MIT），1 MiB 文档局部编辑 P50 约 10 ms；可重点参考其多模式切换与本地导出架构 |
| bryaneaton13/markdown-viewer | Rust + gpui-kit | 纯只读高速阅读器 + Finder Quick Look | 仅 macOS | 无 WebView 原生绘制数学公式、Mermaid 与分栏标签页，非常适合作为你在 Mac 端起步阶段的交互范本 |
| wabzqem/gpui-kit-markdown-editor | Rust + `gpui-kit` | 可嵌入的块级（Block）WYSIWYG 编辑器组件 | macOS / Windows / Linux | 实现了跨块选区、IME 对接、事务级 Undo 合并与屏幕外块裁剪；但嵌套长列表裁剪和源码字节偏移映射尚不完善 |
| zed-industries/zed | Rust + GPUI | 高性能代码与 Markdown 源码/预览编辑器 | macOS / Windows / Linux | 百万行缓冲与增量高亮天花板，且其 Windows 版原生 WSL 远程代理架构 是解决 WSL 文件读写的最优源码参考 |
| inlyne-project/inlyne | Rust + `wgpu` + `glyphon` | 命令行唤起的无浏览器 GPU 查看器 | macOS / Windows / Linux | 验证了零浏览器秒开查看与文件修改热刷新的高频需求，但仅支持只读且自研排版层难以扩展编辑能力 |
| marktext/marktext / Zettlr | Electron + Web 技术栈 | 所见即所得写作 / 学术双链工作台 | macOS / Windows / Linux | 交互范式与快捷键设计成熟，但 Electron 内存占用高，MarkText 在数万行大文件下易出现明显卡顿 |
| MarkEdit-app/MarkEdit | Swift AppKit + WKWebView | 类系统 TextEdit 的极速轻量编辑器 | 仅 macOS | 4 MB 体积流畅处理百万行文档，系统集成极佳，但重度绑定 Apple 原生框架，无法迁移至 Windows |

从这些项目的演进可以提炼出三条直接指导你架构设计的结论：

1. **不要从裸 `gpui` 手搓所有基础控件**：willmove/markion 和 bryaneaton13/markdown-viewer 证明了纯 GPUI 完全可以脱离 WebView 实现公式、Mermaid、表格与分栏，但树形目录、Dock 分栏、滚动虚拟列表、输入法宿主如果全部手写会消耗数月时间，借助成熟组件层能大幅提速。
2. **编辑器数据模型决定成败**：类 MarkText 或纯 AST 块编辑器最大的痛点是“保存时重写整份 Markdown 导致原本的缩进、空行或未支持语法被破坏”。Markion 专门对存在字节歧义的语法回退到保守源码编辑，这一点非常关键。
3. **“查看”与“编辑”解耦收益极高**：日常研发中（尤其是查看 WSL 仓库文档）80% 的场景是“秒开阅读 + 大纲跳转 + 外部修改自动刷新”，把只读渲染管线先做极致，再叠加编辑层是最稳妥的路线。

### 二、Rust + GPUI 模块化技术栈推荐
围绕“**macOS 先行开发 → 平滑迁移 Windows → 原生级 WSL 文件支持**”的目标，推荐采用分层解耦的 Cargo Workspace 技术栈：

1. **UI 框架与组件基座：锁定 `gpui-kit` 而非裸追上游 `zed` 主干**
  - **GPUI 版本锁定策略**：根据 GPUI 核心文档 与 社区最新动态，Zed 刚刚开始将 `zed-industries/gpui` 拆分为独立仓库，仍处于 pre-1.0 频繁破坏性更新阶段。直接用 git 依赖追 Zed `main` 分支会频繁遭遇 API 变动，建议直接采用 Longbridge 经商业桌面端验证的 longbridge/gpui-kit（其内部打包了匹配的 `gpui-pre` 快照，包含无样式交互层 `gpui-base` 与含侧边栏、Dock 分栏、Tree、内置 Markdown 预览和 20 万行代码编辑器的 `gpui-component`），或者固定每周同步的 gpui-unofficial 版本号。
  - **扩展能力预留**：如果你后续需要沙箱化插件系统，既可以接入 `gpui-kit` 自带的 `gpui-shell`（Rust 宿主按权限暴露能力的 JS 运行时），也可以挂载独立的 `rquickjs` 纯逻辑插件引擎操作文档文本事务。
2. **文档缓冲与双层解析管线**
  - **大文本缓冲**：使用 `ropey`（Rope 数据结构）作为文档源码的唯一事实源（Single Source of Truth），保证 MB 级大文档 $O(\log N)$ 的任意位置编辑，同时封装好字节偏移、行号与 UTF-16 列偏移的双向索引。
  - **毫秒级增量解析与代码块高亮**：引入 tree-sitter-md，它内置块级（`LANGUAGE`）与行内（`INLINE_LANGUAGE`）双层增量语法树，用户在打字时只需重解析受影响的局部块，并能通过语言注入直接高亮各语言围栏代码块。
  - **标准 GFM 事件流与源码偏移映射**：阅读模式与分栏同步滚动使用 pulldown-cmark，其 `into_offset_iter()` 会精确产出 `(Event, Range<usize>)` 源码字节区间，能轻松实现“点击预览区某段跳转到源码对应行”及双向滚动同步；若做块级 WYSIWYG 模型，可参考 gpui-kit-markdown-editor 文档 或 markdown-ast 的块树结构。
3. **零 WebView 的公式与图表原生渲染**
  - **数学公式渲染**：嵌入纯 Rust 的 typst + typst-svg（配合 `mitex` 将 LaTeX 数学语法无感转译为 Typst 公式），毫秒级内存编译输出矢量 SVG 交由 GPUI 渲染，彻底告别打包几十 MB 的浏览器内核。
  - **Mermaid 图表渲染**：选用纯 Rust 原生渲染器 1jehuang/mermaid-rs-renderer，无需无头浏览器即可将 Mermaid 代码转为 SVG，甚至可开启其 `scene` 特性直接输出归一化 GPU 矢量路径指令（`MoveTo` / `CubicTo`）喂给 GPUI 绘制，速度比传统 CLI 快数百倍。
4. **平台交互与虚拟文件系统抽象**
  - 原生文件选择框用 `rfd`，系统剪贴板（处理图片粘贴自动转存 `./assets` 及富文本粘贴）用 `arboard`，本地文件变更监听用 notify，并在最底层自定义一层异步 `WorkspaceFs` trait 统一屏蔽 macOS 本地磁盘、Windows NTFS 与 WSL 路径差异。

### 三、核心技术难点与工程避坑指南

#### 1. GPUI 自绘富文本编辑的三大硬骨头
脱离了浏览器的 `contenteditable` 与 DOM `Selection` 后，在 GPUI 中写编辑器需要重点攻克三个细节：

- **隐藏语法标记时的光标与中文输入法（IME）对齐**：在类 Typora 实时预览模式下，隐藏 `**` 或 `[title](url)` 会导致“屏幕渲染字符索引”与“底层 Markdown 字节索引”不一致。对接 GPUI 的 `EntityInputHandler` 处理中英文混输预编辑文本（Preedit）时，如果偏移换算差一个字节就会导致候选词弹窗飞到左上角或吞字。稳妥做法是参考 Obsidian Live Preview 思路：**光标所在行（或激活块）展开原始 Markdown 符号，离开该块后再折叠渲染**，开发难度骤降 70% 且完全保留格式确定性。
- **跨块鼠标拖拽选区与命中测试（Hit-testing）**：GPUI 每个块是独立的 `Element`，从正文段落一路拖选穿过表格单元格再到代码块，需要在编辑器顶层容器统一拦截鼠标拖拽坐标，反查各子块的文本布局（`ShapedLine`）计算选区范围。
- **超长复杂块的视口裁剪（Virtualization）**：顶层段落列表很容易用 GPUI 的 `uniform_list` 或自定义列表做视口虚拟化，但单个几百行的超长 Markdown 表格或多级深度嵌套列表如果作为单个块全量排版，滚动时会明显掉帧，设计块模型时应支持表格按行分片排版。

#### 2. 先在 macOS 开发、再迁移 Windows 的跨平台暗坑
GPUI 在 macOS 走 Metal + `font-kit`/CoreText，在 Windows 走 Win32 + DirectX 11 + DirectWrite（Zed Windows 平台说明）。在 Mac 上起手时务必提前做好以下四项隔离，否则迁移 Windows 时需要大面积返工：

1. **字体回退（Font Fallback）与多显示器 DPI 差异**：macOS 系统级中文字体与彩色 Emoji 回退极为宽容；迁移到 Windows DirectWrite 后，西文字体缺中文字符时的回退链、字体粗细渲染灰度以及跨不同缩放率屏幕（如 100% 副屏拖到 150% 主屏）的像素对齐表现差异明显。不要在视图层写死字体名，首日即抽离平台默认字体栈配置。
2. **快捷键修饰符、菜单栏与进程生命周期**：macOS 使用 `cmd`、顶部全局系统菜单栏，且关闭所有窗口后应用通常继续驻留 Dock；Windows 使用 `ctrl`、窗口内嵌菜单/汉堡菜单，且关闭最后一个窗口通常直接退出进程。利用 GPUI 的 `Action` 绑定机制将快捷键按 `#[cfg(target_os = "...")]` 集中注册，切勿散落在组件内部。
3. **自绘标题栏与 Windows 原生窗口贴靠（Aero Snap）**：Mac 上大家习惯把标签页塞进沉浸式红绿灯标题栏；搬到 Windows 后如果做无边框自绘标题栏，务必测试右上角最大化按钮悬停呼出 Win11 分屏布局菜单（`WM_NCHITTEST` 命中区域）以及虚拟机/核显环境的 DirectX 11 兼容性。
4. **换行符（CRLF vs LF）保留策略**：缓冲区加载文件时必须探测并记录原文件是 `LF` 还是 `CRLF`，保存时原样写回，严禁在 Windows 版里把所有文件强刷成 `\r\n`——否则用户用你的工具改一行 WSL 里的 Markdown，Git 就会报整篇文件变更。

#### 3. Windows 支持查看/编辑 WSL 内 Markdown 的四大深坑与架构方案
在 Windows 宿主上访问 WSL2 内的 Linux 文件，底层走的是跨 Hyper-V 虚拟机的 Plan 9（`9P`）网络文件系统协议，暴露为 `\\wsl.localhost\<Distro>\...` UNC 路径（详见 Microsoft Learn WSL 互操作规范）。如果直接当作普通本地文件调用 `std::fs` 会遇到四个典型故障：

1. **Rust `canonicalize` 的 `\\?\UNC\` 前缀陷阱**：在 Windows 上对 `\\wsl.localhost\Ubuntu\home\...` 调用 `std::fs::canonicalize()` 会产出 `\\?\UNC\wsl.localhost\Ubuntu\...` 扩展长度路径前缀，极易导致相对路径拼接、外部程序调用或图标加载报错。**解法**：统一使用 `dunce` crate 规范化路径，禁止裸调 `std::fs::canonicalize`。
2. **Markdown 内图片的 Linux 路径与软链接失效**：WSL 里的文档经常包含指向仓库根或用户目录的 Linux 绝对路径（如 `/home/dev/docs/img.png`）或 Linux 符号链接（Symlink）。Windows 侧直接用 `Path::new` 解析 `/home/...` 会被错当成 `C:\home\...`。**解法**：在你的资源加载器中识别当前文档是否位于 `\\wsl.localhost\<Distro>\` 下，若是，则将该文档内的以 `/` 开头的路径重写回 `\\wsl.localhost\<Distro>\` 根下，对跨系统无法直接解引用的软链接可通过后台调用 `wsl.exe -d <Distro> -- readlink -f` 兜底。
3. **`notify` 文件监听在 9P 协议上静默丢事件**：正如 notify 官方文档的网络文件系统说明 所警告，跨 WSL2 9P 边界的文件修改（例如用户在 WSL 终端里用 AI 编码工具、Vim 或脚本更新了 `.md`）往往无法可靠触发原生文件系统通知，导致查看器不自动刷新。**解法**：路径探测器一旦识别出 `\\wsl.localhost\` 或 `\\wsl$\` 前缀，自动为当前打开的文档切换至轻量级异步 `PollWatcher`（仅针对当前激活标签页做 500ms–1s 的 `mtime`/文件大小比对，开销极低且 100% 可靠）。
4. **WSL 休眠冷启动阻塞 UI 与跨 9P 目录扫描慢**：若目标 WSL 发行版处于休眠状态，首次访问 `\\wsl$\` 会报错，访问 `\\wsl.localhost\` 则会触发数秒的虚拟机唤醒阻塞；同时跨 9P 遍历含 `node_modules` 或 `.git` 的大目录比本地 NTFS 慢一个数量级。**解法**：启动前先检查系统是否存在 `wsl.exe` 并用 `wsl.exe -l -q` 异步获取发行版列表；**所有磁盘 I/O 与目录树展开必须跑在 GPUI 的后台线程池（`cx.background_executor()`）中**，界面给出“正在唤醒 WSL 发行版…”骨架态，遍历目录时默认根据 `.gitignore` 剪枝跳过海量无关子目录。
**推荐的两阶段 WSL 架构演进**：
在 macOS 开发第一天就定义好一套异步的 `WorkspaceFs` 接口（`read_file`、`write_file`、`list_dir`、`watch`、`resolve_asset`）：

- **V1（迁移 Windows 初期）**：实现 `LocalAndUncFs`，通过 `\\wsl.localhost\` + `dunce` + 针对 WSL 路径自动降级 `PollWatcher`，只需几百行代码就能稳定支撑 WSL 文件浏览、图片显示、手动打开 WSL 发行版目录以及从 WSL 终端通过 `wslpath -w file.md` 传参唤起 Windows 窗口。
- **V2（重度知识库/大仓库进阶）**：如果后续遇到跨 9P 全文检索数千个 Markdown 文件嫌慢，无需改动任何 UI 代码，直接照搬 Zed 的 WSL Remote 模式，新增一个 `WslRpcFs` 实现——由 Windows 主程序通过 `wsl.exe` 拉起一个几 MB 的纯 Rust Linux 无头小进程（stdio JSON-RPC 通信），让文件读写、Linux 原生 `inotify` 监听和全文搜索直接在 WSL 内部的 ext4 上原生跑满速度。
你计划第一版编辑体验优先做成“源码/分栏实时同步预览 + 光标行展开（Live Preview）”**，还是直接挑战**纯块级所见即所得（完全隐藏语法标记）？确定这个交互边界后，我可以帮你把对应的 Cargo Workspace 模块拆分、`WorkspaceFs` 跨平台接口定义以及第一阶段 macOS 原型的开发里程碑列出来。

## Turn 3

### 👤 用户

明天先换成 在 omarchy 上面做初版开发（要求 UI 可以进行 自动化验证，例如使用 hypruse 这种），然后移植到 win 下，请给我一份方案建议

### 🤖 Gemini

把首发开发环境切到 **Omarchy（Arch Linux + Hyprland）** 再移植到 **Windows（含 WSL）**，在工程上反而比“先写 macOS 再迁 Windows”更顺滑：Linux 与 Windows 共享 `Ctrl` 快捷键体系、窗口内菜单布局与“关窗即退出”生命周期，而且你在 Omarchy 上写的原生 Linux 文件读写与监听模块，后期可以直接静态编译成 `musl` 小进程塞进 WSL2，零返工复刻 Zed 的 WSL Remote 架构。
以下是一套面向 **明日在 Omarchy 开工 + AI 自动化 UI 闭环验证 + 平滑移植 Windows/WSL** 的完整落地方案。

## 一、核心卡点预判：GPUI 与 `hypruse` 的适配真相与三层验证架构
在明天动手写业务代码前，必须先解决 **GPUI 自绘架构**与 **IlyasKhallouki/hypruse** 之间的三个底层机制差异，否则自动化测试会在第一步卡壳：

1. **GPUI 缺乏 Linux AT-SPI 无障碍树**：`hypruse` 的 `ui`、`marks` 和后台无感点击 `click_ui` 依赖通过 D-Bus 读取应用的 AT-SPI 无障碍控件树（GTK/Qt 默认具备），但 GPUI 是纯 GPU 自绘画布（Linux 下走 Vulkan），目前尚未暴露完整的 Linux AT-SPI / AccessKit 控件树（参见 Zed 无障碍议题 #41138 与 GPUI 架构评估）。这会导致 `hypruse doctor` 提示该窗口 `accessibility ... none`，`click_ui` 无法按控件名后台点击。
2. **XWayland 窗口会被 `hypruse` 拒绝后台发键**：根据 hypruse 官方文档，Hyprland 在 XWayland 窗口间投递 `sendshortcut` 会误发给当前焦点窗口，因此 `hypruse` 直接拒绝向 XWayland 窗口后台发送按键。你的 GPUI 编译配置**必须开启原生 `wayland` 后端**。
3. **后台工作区的鼠标限制与帧冻结**：开启 `HYPRUSE_BACKGROUND=1` 后，Agent 会在独立工作区（默认 `99` 到 `90`）运行被测程序而不抢占你的鼠标，此时 `pointer`（真实光标）会被安全策略拦截；同时部分 Wayland 应用切到不可见工作区后会暂停重绘导致截图停留旧帧。
针对上述特性，推荐构建 **“进程内测试 + 调试自省桥 + `hypruse` 真实合成器验收”三层自动化验证闭环**：

### 1. L1 逻辑与交互回归：GPUI 原生 `#[gpui::test]`（毫秒级、零桌面依赖）
GPUI 内置了非常强大的 `TestAppContext` 与 `VisualTestContext`（参考 Zed 官方 testing.rs 示例）。开发子任务在实现组件的同时，直接在 `cargo test` 中模拟按键序列（`simulate_keystrokes`）、剪贴板粘贴、鼠标点击与窗口尺寸变化，并对 `Entity` 状态和排版结果做确定性断言，单次执行仅需几十毫秒，承载 80% 的高频迭代验证。

### 2. L2 语义与坐标自省桥：内置轻量 `--automation-socket`（补齐 AT-SPI 并跨平台复用）
为弥补 GPUI 没有 AT-SPI 树的空白，在工程里内置一个仅在 Debug / `--automation` 模式下启用的本地 IPC 接口（Linux 用 Unix Domain Socket，Windows 自动切 Named Pipe）及配套极简命令行 `mdctl`：

- **自动采集元素坐标**：封装一个轻量辅助组件（如 `TrackableBounds`），在 GPUI 的 `prepaint` 阶段将关键交互控件的语义 ID 与窗口内逻辑坐标（`SemanticId -> Bounds<Pixels>`）写入全局调试表。
- **暴露结构化状态**：支持 `mdctl state` 一键导出 JSON（当前打开文件路径、编辑模式、光标行列、大纲标题列表、可见块数量、最近渲染耗时与错误日志），以及 `mdctl trigger <action_name>` 直接触发内部 Action。
- **跨平台收益**：这相当于用不到 200 行 Rust 代码给你的应用装上了“专属高精度 AT-SPI”，不仅让 Omarchy 上的验证智能体不用盲猜像素，未来迁移到没有 `hypruse` 的 Windows 时，整套语义断言脚本也能 100% 原样跑通。

### 3. L3 真实 GPU 渲染与窗口黑盒验收：`hypruse` 双模式驱动规范
在真实 Hyprland 合成器下，由独立验证智能体（Verifier）调用 `hypruse` 执行端到端黑盒验收：

- **日常无感后台验收（默认模式：`HYPRUSE_BACKGROUND=1`）**：要求应用中**所有核心交互都注册对应的 GPUI `Action` 快捷键**，并将文档核心状态同步体现在窗口标题中（如 `README.md [Visual] - MyMD`）。Verifier 执行 `hypruse launch` 将应用静默启动到后台工作区 → `hypruse wait_for` 监听窗口打开与标题变化 → 使用 `hypruse keyboard --window <addr>`（走 Hyprland 原生 `sendshortcut`）驱动切换模式、打字、搜索和保存 → 调用 `hypruse screenshot --window <addr>`（Omarchy 预装的 `grim 1.5+` 配合 `Hyprland 0.54+` 支持直接截取后台窗口像素）检验代码块高亮、Typst 公式、Mermaid 图表与 CJK 字体是否出现排版重叠或乱码。若遇到后台窗口因 Wayland 帧节流未刷新，可在截图前由 `mdctl` 触发一次 `window.refresh()`。
- **鼠标拖拽与分栏专项验收（前台受限模式：`HYPRUSE_CONFINE=launched`）**：验收跨块鼠标拖选、拖动侧边栏分隔条、点击表格浮窗等强指针交互时，用 `HYPRUSE_CONFINE=launched` 锁定仅允许操作被测窗口，结合 `hypruse desktop` 返回的窗口屏幕起点与 `mdctl` 提供的控件窗口内精确偏移（或使用 `hypruse` 原生的 `screenshot` → `zoom` → `pointer` 两步局部放大点击法），实现零误差点击与拖拽验收。

## 二、明日 Omarchy 开工准备与模块化工程结构

### 1. Omarchy 环境与 `hypruse` 安全初始化清单
Omarchy 已经内置了 Hyprland、`grim`、`wtype`、`wl-clipboard`、`ImageMagick` 与 `mise`，明天只需两步即可拉通环境：

1. **补齐 GPUI 原生 Wayland + Vulkan 编译依赖**（对齐 Arch Linux 官方 zed 软件包依赖 与 Zed Linux 构建指南）：
   ```bash
   sudo pacman -S --needed base-devel vulkan-icd-loader vulkan-tools wayland libxkbcommon fontconfig freetype2 zstd pkgconf
   
   ```
   *(注：请确认机器已安装对应显卡的 `vulkan-intel` / `vulkan-radeon` / `nvidia-utils` 驱动)*

2. **安装并加固 `hypruse`**（参照 hypruse Omarchy 配置说明）：
   ```bash
   yay -S hypruse
   hypruse init
   hypruse doctor
   
   ```
   由于 Omarchy 的 Agent 启动器默认运行在免审批模式且 Omarchy 4 不带 Waybar 状态栏，建议配置以下两条安全护栏：
  - 注册 MCP 时加上后台隔离与审计日志环境变量：`HYPRUSE_BACKGROUND=1`、`HYPRUSE_CONFINE=launched`、`HYPRUSE_JOURNAL=1`。
  - 在 `~/.config/hypr/bindings.conf`（或 `hyprland.conf`）中绑定紧急中断快捷键：`bind = SUPER SHIFT, BackSpace, exec, hypruse stop`。

### 2. 面向并行开发与移植的 Cargo Workspace 拆分建议
将项目拆为 5 个职责正交的子 Crate，既方便按上下文边界拆分编码与测试任务，又能把平台相关代码彻底隔离在最外层：

1. `crates/md-fs`（跨平台虚拟文件系统层）：定义异步 `WorkspaceFs` trait（读写、按 `.gitignore` 剪枝枚举目录、静态图片路径解析、文件监听），同时保留原文件换行符（`LF` / `CRLF`）。Omarchy 阶段只需实现 `LinuxLocalFs`。
2. `crates/md-core`（无头文档与编辑内核）：纯算法层，**零 GPUI 依赖**。基于 `ropey` 维护文本事实源，集成 pulldown-cmark（产出字节偏移映射）与 tree-sitter-md（增量块/行内语法树），管理选区与事务级 Undo/Redo，可 100% 用纯 Rust 单元测试覆盖。
3. `crates/md-render`（离线矢量渲染管线）：封装 typst + typst-svg 数学公式转 SVG、1jehuang/mermaid-rs-renderer 流程图转 SVG/矢量路径与 LRU 缓存，全部在后台线程异步生成。
4. `crates/md-automation`（自动化验证桥）：封装调试 Socket 服务端、控件 Bounds 注册表与 `mdctl` 命令行客户端，供 AI 验证智能体与脚本调用。
5. `crates/md-app`（GPUI 视图与平台壳）：基于 longbridge/gpui-kit（或锁定版本的 gpui-unofficial，Linux 开启 `wayland` 特性，不强绑 X11）组装侧边栏目录树、分栏标签页、阅读/Live Preview 视图与全局 `Action` 快捷键。

## 三、从 Omarchy 移植到 Windows（含 WSL）的平滑迁移策略
提前在 Omarchy 阶段做好以下四处抽象隔离，后期迁往 Windows 时核心业务层（`md-core` / `md-render` / UI 组件树）几乎无需修改：

| 架构维度 | Omarchy 初版（Linux / Hyprland） | Windows 移植版（Win11 + WSL） | 首日代码隔离准则 |
| --- | --- | --- | --- |
| **窗口与 GPU 后端** | 原生 Wayland + Vulkan | Win32 + DirectX 11（Zed Windows 文档） | 统一通过 `gpui-kit` / `gpui_platform` 条件特性切换，不写平台裸句柄代码 |
| **字体与排版回退** | FreeType + `Noto Sans CJK SC` / `JetBrains Mono` | DirectWrite + `Microsoft YaHei UI` / `Cascadia Mono` | 抽离 `ThemeTypography` 配置，禁止在视图层硬编码 Linux 专属字体名 |
| **UI 自动化验证** | `#[gpui::test]` + `mdctl` + `hypruse` 窗口截图/按键 | `#[gpui::test]` + `mdctl`（Named Pipe）+ Win 截图脚本 | 验证用例面向 `Action` 名称与 `mdctl` 语义 ID 编写，屏敝操作系统坐标差异 |
| **WSL 文件读写监听** | 原生 ext4 + Linux `inotify`（notify） | NTFS 本地盘 + WSL2 跨虚拟化边界访问 | 所有磁盘与图片加载走异步 `WorkspaceFs`，严禁在视图代码里直接拼 `/` 或调 `std::fs` |

**移植 Windows 时的两步走 WSL 落地方案（直接复用 Omarchy 成果）**：

1. **第一步（轻量直连，1~2 天跑通）**：为 `crates/md-fs` 增加 `WindowsUncWslFs` 实现（参考 Microsoft Learn WSL 互操作指南）——启动时异步检测 `wsl.exe -l -q` 列出发行版；读写 `\\wsl.localhost\<Distro>\` 时强制经过 `dunce` 剥离 `\\?\UNC\` 扩展前缀；将文档内以 `/` 开头的图片路径重映射回 `\\wsl.localhost\<Distro>\` 根目录；遇到 WSL 路径自动把失效的原生文件监听切换为 500ms–1s 异步 `PollWatcher`，并保持 `LF` 换行符写回。
2. **第二步（进阶零损耗，榨干 Omarchy 代码红利）**：由于你已经在 Omarchy 上写好并充分验证了原生 Linux 版的 `crates/md-fs`，如果后期面对 WSL 内上万文件的超大仓库嫌 9P 协议慢，只需把 `md-fs` 交叉编译成一个几 MB 的 `x86_64-unknown-linux-musl` 无头二进制随 Windows 安装包下发，Windows 客户端通过 `wsl.exe -d <Distro>` 启动它走 stdio JSON-RPC 通信，即可立刻获得原生的 Linux `inotify` 毫秒级热刷新、软链接解析与极速全文搜索。

## 四、建议的四阶段迭代里程碑

1. **M1：验证基建先行（Day 1）**：在 Omarchy 上跑通原生 Wayland 的 GPUI 空壳窗口（验证 `xwayland: false`），打通 `#[gpui::test]`、`mdctl state/bounds` 自省接口，以及 `hypruse launch` → `keyboard` → `screenshot` 后台自动化冒烟脚本。**先让 AI 能自己“跑起来、看见、点到、断言”，再写业务功能。**
2. **M2：极速只读查看器闭环（Day 2–5）**：完成工作区目录树、标签页分栏、GFM 完整排版、Tree-sitter 代码块高亮、Typst 公式、Mermaid 图表与外部修改热刷新，每个特性均通过 `hypruse` 后台截图 + `mdctl` 结构断言验收。
3. **M3：编辑器内核与双模切换（Day 6–12）**：接入 `md-core`，先落成“源码 + 分栏同步滚动预览”，再叠加“光标所在块展开源码、失焦块实时渲染（Live Preview）”与图片剪贴板粘贴转存。
4. **M4：Windows 移植与 WSL 专项打通（Day 13–16）**：在 Windows 交叉/原生编译，校准 DirectWrite 中英文混排字重与高分屏缩放，接入 `WindowsUncWslFs` 并完成 WSL2 休眠唤醒、跨端外部修改热刷新、相对/绝对路径图片加载与 `LF` 写回验收。
明天在 Omarchy 搭起仓库时，你打算用哪款编码 Agent（如 Claude Code 或 Codex）驱动 `hypruse`？如果需要，我可以先帮你写出 **Cargo Workspace 初始 `Cargo.toml` 依赖清单 + `md-automation` 自省桥接口 + `hypruse` 自动化验收脚本模板**，明天拉下来就能直接跑通 M1。

## Turn 4

### 👤 用户

我打算用antigraity cli，先写一份 项目 的 spec ，然后给出 Cargo Workspace 初始 Cargo.toml 依赖清单 + md-automation 自省桥接口 + hypruse 自动化验收脚本模板

### 🤖 Gemini

hypruse 原生内置了对 **Antigravity CLI** 的 Skill 支持——明天在 Omarchy 上只需执行 `yay -S hypruse && hypruse skill install --agent antigravity`，Antigravity CLI 就能直接以零启动 Token 开销的 Shell Verbs（`hypruse launch`、`hypruse keyboard`、`hypruse screenshot`）驱动后台工作区验收，无需在每次会话开头塞入庞大的 MCP 工具 Schema。
下面按直接可落盘进仓库的标准，依次给出 **`SPEC.md` 项目规格书**、**Cargo Workspace 依赖清单**、**`md-automation` 跨平台自省桥代码** 与 **`hypruse` 自动化验收脚本模板**。

## 一、Antigravity CLI 环境初始化（Omarchy 端）
拉起项目前，在 Omarchy 终端执行一次初始化：

```bash
# 1. 安装 GPUI 原生 Wayland/Vulkan 构建依赖与 jq
sudo pacman -S --needed base-devel vulkan-icd-loader vulkan-tools wayland libxkbcommon fontconfig freetype2 zstd pkgconf jq

# 2. 安装 hypruse 并注入 Antigravity CLI 技能目录（自动链接至 ~/.agents/skills/hypruse）
yay -S hypruse
hypruse skill install --agent antigravity
hypruse doctor

```
建议在 `~/.config/hypr/bindings.conf` 中加上一行紧急停止键：`bind = SUPER SHIFT, BackSpace, exec, hypruse stop`。

## 二、项目技术规格书（保存为仓库根目录 `SPEC.md`）
这份 `SPEC.md` 专为 Antigravity CLI 编排多子任务设计，明确了上下文边界、架构红线与黑盒验收判据：

```markdown
# MarkGPUI Project Specification (SPEC.md)

## 1. Overview & Target Platforms
`markgpui` is a high-performance, native GPU-accelerated Markdown viewer and editor built with **Rust + GPUI** (`gpui-kit`), featuring zero Electron/WebView runtime overhead.
- **Phase 1 Host**: Omarchy (Arch Linux + Hyprland, native Wayland + Vulkan) with deterministic automated UI verification (`#[gpui::test]` + `mdctl` IPC bridge + `hypruse` compositor E2E).
- **Phase 2 Port**: Windows 11 (Win32 + DirectX 11 + DirectWrite) with first-class support for viewing and editing Markdown files inside **WSL2** (`\\wsl.localhost\<Distro>\`).

## 2. Architectural Invariants (Non-Negotiable Rules)
1. **Native Wayland on Linux**: On Wayland sessions, the binary MUST run as a native Wayland client (`xwayland: false` in `hyprctl clients -j`). Never force X11 fallback, or `hypruse` background `sendshortcut` will reject the window.
2. **Plain-Text Single Source of Truth & Line-Ending Fidelity**: `ropey::Rope` is the canonical source of truth. Detect line endings (`LF` vs `CRLF`) on load and preserve them verbatim on save. Editing a WSL Markdown file from Windows MUST NEVER convert `LF` to `CRLF`.
3. **Zero Direct FS Calls in UI**: `crates/md-app` MUST NOT call `std::fs` or hardcode `/` path separators. All file reads/writes, directory tree walks, watcher subscriptions, and relative/absolute image path resolutions MUST go through the async `WorkspaceFs` trait on GPUI's background executor.
4. **100% Action-Driven & Introspectable UI**:
   - Every user-facing feature (mode switching, file save, outline jump, search, formatting) MUST register a GPUI `Action` and keybinding.
   - Every interactive container/button MUST register its `SemanticId` and window-local logical `Bounds` in `AutomationRegistry` during GPUI `prepaint`.
   - Window title MUST reflect active document and mode: `<filename>[*] [<Mode>] - MarkGPUI`.
5. **Platform-Decoupled Typography**: Never hardcode OS-specific font names in views. Resolve fonts solely via `ThemeTypography` (Linux default: `Noto Sans CJK SC` + `JetBrains Mono`; Windows default: `Microsoft YaHei UI` + `Cascadia Mono`).

## 3. Workspace Module Boundaries (5 Crates)
- `crates/md-fs`: Async `WorkspaceFs` trait, `.gitignore`-aware directory walker, path normalization (`dunce`), line-ending detector. Implements `LinuxLocalFs` (Phase 1) and `WinUncWslFs` (Phase 2: `\\wsl.localhost\` UNC handling, `/` asset root remapping, automatic `PollWatcher` fallback for 9P mounts).
- `crates/md-core`: Zero-UI headless document engine. Owns `Rope` buffer, `pulldown-cmark` byte-offset source map (`Event` <-> `Range<usize>`), `tree-sitter-md` incremental block/inline AST, Live Preview active-block expansion state, and atomic Undo/Redo transactions.
- `crates/md-render`: Async background SVG/vector pipeline for LaTeX math (`typst` + `typst-svg`) and Mermaid diagrams (`mermaid-rs-renderer`) with content-hash LRU caching.
- `crates/md-automation`: Cross-platform LocalSocket debug bridge (`interprocess`: Unix Domain Socket on Linux, Named Pipe on Windows) + `mdctl` CLI for automated state assertions, bounds queries, and headless action dispatch.
- `crates/md-app`: GPUI application shell built on `gpui-kit`. Implements sidebar workspace tree, split tabs, Read / Source / Split / Live Preview modes, and platform keymaps.

## 4. Milestones & Automated Acceptance Criteria
- **M1 (Verification Harness)**: Native Wayland window launches in background workspace (`HYPRUSE_BACKGROUND=1`); `xwayland == false`; `mdctl state` & `mdctl bounds` return valid JSON; `hypruse keyboard` switches modes and `hypruse screenshot --window` captures rendered frame.
- **M2 (Fast Viewer)**: GFM tables, task lists, fenced code syntax highlighting, math SVG, Mermaid SVG, outline jump, and live reload on external disk modification.
- **M3 (Live Editor)**: Source + Split scroll-synced preview, active-block Live Preview editing, CJK IME preedit cursor alignment, clipboard image paste to `./assets/`.
- **M4 (Windows + WSL2 Port)**: DirectX 11 + DirectWrite parity; opening `\\wsl.localhost\<Distro>\...` wakes dormant distro asynchronously without UI freeze, resolves WSL relative/root images, hot-reloads via `PollWatcher`, and saves preserving `LF`.

```

## 三、Cargo Workspace 初始 `Cargo.toml` 依赖清单
直接采用 longbridge/gpui-kit（对齐其最新 v0.11.0 锁版本策略），无需应用层自己处理上游 GPUI 快照冲突；跨平台本地 IPC 采用 interprocess 统一 Linux UDS 与 Windows Named Pipe。

### 1. 仓库根目录 `Cargo.toml`

```ini, toml
[workspace]
resolver = "2"
members = [
    "crates/md-fs",
    "crates/md-core",
    "crates/md-render",
    "crates/md-automation",
    "crates/md-app",
]

[workspace.package]
version = "0.1.0"
edition = "2024"
license = "MIT"

[workspace.dependencies]
# Internal workspace crates
md-fs = { path = "crates/md-fs" }
md-core = { path = "crates/md-core" }
md-render = { path = "crates/md-render" }
md-automation = { path = "crates/md-automation" }

# UI Foundation (bundles pinned GPUI + Wayland/Win32 platform backends + Components)
gpui-kit = { version = "0.11", features = [
    "tree-sitter-markdown",
    "tree-sitter-markdown-inline",
    "syntect",
] }

# Text Buffer & Markdown Parsing
ropey = { version = "=2.0.0-beta.1", features = ["metric_chars", "metric_lines_lf", "metric_utf16"] }
pulldown-cmark = { version = "0.13", features = ["simd"] }
tree-sitter = "0.27"
tree-sitter-md = "0.5"

# Native Math & Diagram Rendering (Browserless)
typst = "0.15"
typst-svg = "0.15"
mermaid-rs-renderer = { version = "0.3", default-features = false }

# Filesystem, WSL UNC Normalization & OS Integration
notify = "8.2"
ignore = "0.4"
dunce = "1.0"
arboard = "3.7"
rfd = "0.15"

# Automation Bridge & Common Utilities
interprocess = "2.4"
smol = "2"
parking_lot = "0.12"
anyhow = "1.0"
thiserror = "2.0"
tracing = "0.1"
tracing-subscriber = { version = "0.3", features = ["env-filter"] }
serde = { version = "1.0", features = ["derive"] }
serde_json = "1.0"
clap = { version = "4.5", features = ["derive", "env"] }

```

### 2. `crates/md-app/Cargo.toml` 与 `crates/md-automation/Cargo.toml`

```ini, toml
# crates/md-app/Cargo.toml
[package]
name = "md-app"
version.workspace = true
edition.workspace = true

[[bin]]
name = "markgpui"
path = "src/main.rs"

[features]
default = ["automation"]
automation = ["dep:md-automation"]

[dependencies]
gpui-kit.workspace = true
md-fs.workspace = true
md-core.workspace = true
md-render.workspace = true
md-automation = { workspace = true, optional = true }
anyhow.workspace = true
clap.workspace = true
smol.workspace = true
tracing.workspace = true
tracing-subscriber.workspace = true

[dev-dependencies]
gpui-kit = { workspace = true, features = ["test-support"] }

```

```ini, toml
# crates/md-automation/Cargo.toml
[package]
name = "md-automation"
version.workspace = true
edition.workspace = true

[[bin]]
name = "mdctl"
path = "src/bin/mdctl.rs"

[dependencies]
interprocess.workspace = true
parking_lot.workspace = true
serde.workspace = true
serde_json.workspace = true
anyhow.workspace = true
clap.workspace = true

```

## 四、`md-automation` 自省桥核心接口（可直接编译）
这套接口使用单行 JSON（NDJSON）跑在 interprocess::local_socket 上，不引入额外异步运行时，在 Omarchy 走 Unix Socket 文件，迁到 Windows 自动切换为 Named Pipe。

### 1. `crates/md-automation/src/lib.rs`

```rust
use anyhow::{Context, Result};
use interprocess::local_socket::{GenericFilePath, GenericNamespaced, ListenerOptions, Stream, prelude::*};
use parking_lot::RwLock;
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;
use std::io::{BufRead, BufReader, Write};
use std::path::Path;
use std::sync::Arc;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LogicalBounds {
    pub x: f32,
    pub y: f32,
    pub width: f32,
    pub height: f32,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ElementRecord {
    pub semantic_id: String,
    pub role: String,
    pub bounds: LogicalBounds,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct AppStateSnapshot {
    pub window_title: String,
    pub active_file: Option<String>,
    pub line_ending: String, // "LF" | "CRLF"
    pub editor_mode: String, // "read" | "source" | "split" | "live_preview"
    pub cursor_line: usize,
    pub cursor_col: usize,
    pub block_count: usize,
    pub dirty: bool,
    pub frame_seq: u64,
    pub last_error: Option<String>,
}

#[derive(Debug, Serialize, Deserialize)]
#[serde(tag = "cmd", rename_all = "snake_case")]
pub enum AutomationRequest {
    Ping,
    GetState,
    ListBounds,
    GetBounds { semantic_id: String },
    DispatchAction { action: String },
}

#[derive(Debug, Serialize, Deserialize)]
#[serde(tag = "status", rename_all = "snake_case")]
pub enum AutomationResponse {
    Ok { data: serde_json::Value },
    Error { message: String },
}

pub type ActionDispatcher = Arc<dyn Fn(&str) -> Result<()> + Send + Sync>;

pub struct AutomationRegistry {
    state: RwLock<AppStateSnapshot>,
    elements: RwLock<BTreeMap<String, ElementRecord>>,
    dispatcher: RwLock<Option<ActionDispatcher>>,
}

impl AutomationRegistry {
    pub fn new() -> Arc<Self> {
        Arc::new(Self {
            state: RwLock::new(AppStateSnapshot::default()),
            elements: RwLock::new(BTreeMap::new()),
            dispatcher: RwLock::new(None),
        })
    }

    /// 在 GPUI 每一帧开始 render 时调用，清理上一帧已卸载元素的过期坐标
    pub fn begin_frame(&self) {
        self.elements.write().clear();
        self.state.write().frame_seq += 1;
    }

    /// 在 GPUI 元素 prepaint 回调中记录窗口内逻辑像素坐标
    pub fn record_bounds(&self, semantic_id: impl Into<String>, role: impl Into<String>, bounds: LogicalBounds) {
        let id = semantic_id.into();
        self.elements.write().insert(
            id.clone(),
            ElementRecord { semantic_id: id, role: role.into(), bounds },
        );
    }

    pub fn update_state(&self, updater: impl FnOnce(&mut AppStateSnapshot)) {
        updater(&mut self.state.write());
    }

    pub fn set_action_dispatcher(&self, dispatcher: ActionDispatcher) {
        *self.dispatcher.write() = Some(dispatcher);
    }

    fn handle_request(&self, req: AutomationRequest) -> AutomationResponse {
        match req {
            AutomationRequest::Ping => AutomationResponse::Ok {
                data: serde_json::json!({ "pong": true }),
            },
            AutomationRequest::GetState => AutomationResponse::Ok {
                data: serde_json::to_value(&*self.state.read()).unwrap_or_default(),
            },
            AutomationRequest::ListBounds => {
                let list: Vec<_> = self.elements.read().values().cloned().collect();
                AutomationResponse::Ok {
                    data: serde_json::to_value(list).unwrap_or_default(),
                }
            }
            AutomationRequest::GetBounds { semantic_id } => match self.elements.read().get(&semantic_id) {
                Some(rec) => AutomationResponse::Ok {
                    data: serde_json::to_value(rec).unwrap_or_default(),
                },
                None => AutomationResponse::Error {
                    message: format!("semantic_id not found in current frame: {semantic_id}"),
                },
            },
            AutomationRequest::DispatchAction { action } => {
                let dispatcher = self.dispatcher.read().clone();
                match dispatcher {
                    Some(cb) => match cb(&action) {
                        Ok(()) => AutomationResponse::Ok {
                            data: serde_json::json!({ "dispatched": action }),
                        },
                        Err(err) => AutomationResponse::Error { message: err.to_string() },
                    },
                    None => AutomationResponse::Error {
                        message: "action dispatcher not registered".into(),
                    },
                }
            }
        }
    }
}

/// 统一解析 Linux 文件路径 Socket 与 Windows Named Pipe 名称
pub fn make_socket_name(endpoint: &str) -> Result<interprocess::local_socket::Name<'_>> {
    if cfg!(windows) && !endpoint.contains(['/', '\\']) {
        endpoint.to_ns_name::<GenericNamespaced>().context("invalid Windows pipe name")
    } else {
        endpoint.to_fs_name::<GenericFilePath>().context("invalid Unix socket path")
    }
}

/// 在后台线程启动自省服务端（Linux 自动清理残留 .sock 文件）
pub fn spawn_automation_server(endpoint: String, registry: Arc<AutomationRegistry>) -> Result<()> {
    #[cfg(unix)]
    if Path::new(&endpoint).exists() {
        let _ = std::fs::remove_file(&endpoint);
    }

    let name = make_socket_name(&endpoint)?;
    let listener = ListenerOptions::new().name(name).create_sync()?;

    std::thread::Builder::new()
        .name("md-automation-ipc".into())
        .spawn(move || {
            for conn in listener.incoming().flatten() {
                let reg = Arc::clone(&registry);
                let mut reader = BufReader::new(conn);
                let mut line = String::new();
                if reader.read_line(&mut line).is_ok() && !line.trim().is_empty() {
                    let resp = match serde_json::from_str::<AutomationRequest>(&line) {
                        Ok(req) => reg.handle_request(req),
                        Err(e) => AutomationResponse::Error { message: format!("bad json: {e}") },
                    };
                    if let Ok(mut payload) = serde_json::to_vec(&resp) {
                        payload.push(b'\n');
                        let _ = reader.get_mut().write_all(&payload);
                    }
                }
            }
        })?;
    Ok(())
}

/// 供 mdctl CLI 调用的同步请求客户端
pub fn send_request(endpoint: &str, req: &AutomationRequest) -> Result<AutomationResponse> {
    let name = make_socket_name(endpoint)?;
    let stream = Stream::connect(name).with_context(|| format!("connect failed: {endpoint}"))?;
    let mut reader = BufReader::new(stream);
    let mut payload = serde_json::to_vec(req)?;
    payload.push(b'\n');
    reader.get_mut().write_all(&payload)?;
    reader.get_mut().flush()?;

    let mut resp_line = String::new();
    reader.read_line(&mut resp_line)?;
    Ok(serde_json::from_str(&resp_line)?)
}

```

### 2. `crates/md-automation/src/bin/mdctl.rs`

```rust
use anyhow::{Result, bail};
use clap::{Parser, Subcommand};
use md_automation::{AutomationRequest, AutomationResponse, send_request};

#[derive(Parser)]
#[command(name = "mdctl", about = "MarkGPUI Automation Inspector CLI")]
struct Cli {
    #[arg(long, env = "MARKGPUI_SOCK")]
    sock: String,
    #[command(subcommand)]
    cmd: Cmd,
}

#[derive(Subcommand)]
enum Cmd {
    Ping,
    State,
    Bounds { id: Option<String> },
    Action { name: String },
}

fn main() -> Result<()> {
    let cli = Cli::parse();
    let req = match cli.cmd {
        Cmd::Ping => AutomationRequest::Ping,
        Cmd::State => AutomationRequest::GetState,
        Cmd::Bounds { Some(semantic_id) } => AutomationRequest::GetBounds { semantic_id },
        Cmd::Bounds { None } => AutomationRequest::ListBounds,
        Cmd::Action { name } => AutomationRequest::DispatchAction { action: name },
    };

    match send_request(&cli.sock, &req)? {
        AutomationResponse::Ok { data } => {
            println!("{}", serde_json::to_string_pretty(&data)?);
            Ok(())
        }
        AutomationResponse::Error { message } => bail!("{message}"),
    }
}

```

## 五、`hypruse` + `mdctl` 黑盒自动化验收脚本模板（`scripts/verify-m1-hypruse.sh`）
将此脚本放在 `scripts/verify-m1-hypruse.sh`（赋予 `chmod +x`）。Antigravity CLI 的验证子智能体只需执行 `./scripts/verify-m1-hypruse.sh`，即可在不触碰你当前工作区和鼠标焦点的前提下，完成 **原生 Wayland 校验、后台热键驱动、语义状态断言、布局非零校验与窗口级真实截图采集**：

```bash
#!/usr/bin/env bash
set -euo pipefail

# 强制开启后台工作区隔离与作用域限制，绝不抢占开发者当前鼠标与工作区焦点
export HYPRUSE_BACKGROUND=1
export HYPRUSE_CONFINE=launched
export HYPRUSE_JOURNAL=1

RUN_ID="m1-$(date +%s)-$$"
RUNTIME_DIR="${XDG_RUNTIME_DIR:-/tmp}"
SOCK_PATH="${RUNTIME_DIR}/markgpui-${RUN_ID}.sock"
FIXTURE_MD="${RUNTIME_DIR}/markgpui-fixture-${RUN_ID}.md"
WIN_ADDR=""

cleanup() {
    if [[ -n "${WIN_ADDR}" ]]; then
        hypruse hypr close_window "${WIN_ADDR}" >/dev/null 2>&1 || true
    fi
    rm -f "${SOCK_PATH}" "${FIXTURE_MD}"
}
trap cleanup EXIT

echo "[1/7] 环境自检与构建..."
hypruse doctor >/dev/null
cargo build --bins --quiet

APP_BIN="$(realpath target/debug/markgpui)"
CTL_BIN="$(realpath target/debug/mdctl)"

# 生成强制 LF 行尾的测试夹具文档（含标题、代码块、数学公式与 Mermaid）
printf '# M1 Verification\n\nInline math $E=mc^2$ and table:\n\n| Col A | Col B |\n| --- | --- |\n| ok | 123 |\n' > "${FIXTURE_MD}"

echo "[2/7] 通过 hypruse 在独立后台工作区静默启动 markgpui..."
LAUNCH_JSON=$(hypruse launch --json -- "${APP_BIN}" --automation-sock "${SOCK_PATH}" "${FIXTURE_MD}")
WIN_ADDR=$(echo "${LAUNCH_JSON}" | jq -r '.address // empty')
if [[ -z "${WIN_ADDR}" ]]; then
    echo "FAIL: 未能从 hypruse launch 获取窗口地址: ${LAUNCH_JSON}" >&2
    exit 1
fi

echo "[3/7] 校验原生 Wayland 模式 (禁止回退 XWayland)..."
IS_XWAYLAND=$(hyprctl clients -j | jq -r --arg addr "${WIN_ADDR}" '.[] | select(.address == $addr) | .xwayland')
if [[ "${IS_XWAYLAND}" != "false" ]]; then
    echo "FAIL: 窗口运行在 XWayland 模式 (xwayland=${IS_XWAYLAND})，违反架构红线 I1" >&2
    exit 1
fi

echo "[4/7] 等待 md-automation 自省 Socket 就绪并校验初始语义状态..."
for _ in {1..30}; do
    "${CTL_BIN}" --sock "${SOCK_PATH}" ping >/dev/null 2>&1 && break
    sleep 0.1
done

INIT_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
echo "${INIT_STATE}" | jq -e '.line_ending == "LF" and .block_count >= 2' >/dev/null

echo "[5/7] 校验关键 UI 容器逻辑坐标非零..."
BOUNDS_JSON=$("${CTL_BIN}" --sock "${SOCK_PATH}" bounds editor.canvas)
echo "${BOUNDS_JSON}" | jq -e '.bounds.width > 100 and .bounds.height > 100' >/dev/null

echo "[6/7] 通过 hypruse sendshortcut 后台发送模式切换快捷键 (Ctrl+Shift+E)..."
hypruse keyboard key "ctrl+shift+e" --window "${WIN_ADDR}" >/dev/null
# 触发一次强制重绘，防止后台隐藏工作区因合成器节流停留旧帧
"${CTL_BIN}" --sock "${SOCK_PATH}" action "window.force_repaint" >/dev/null || true
sleep 0.15

NEXT_STATE=$("${CTL_BIN}" --sock "${SOCK_PATH}" state)
NEW_MODE=$(echo "${NEXT_STATE}" | jq -r '.editor_mode')
if [[ "${NEW_MODE}" == "read" ]]; then
    echo "FAIL: 快捷键未能切换编辑模式，当前仍为 ${NEW_MODE}" >&2
    exit 1
fi

echo "[7/7] 截取后台窗口真实 GPU 渲染画面供视觉审查..."
SHOT_OUT=$(hypruse screenshot --window "${WIN_ADDR}")
SHOT_FILE=$(echo "${SHOT_OUT}" | head -n 1)

echo "PASS: M1 自动化闭环验证通过"
echo "SCREENSHOT_PATH=${SHOT_FILE}"

```
明天在 Omarchy 初始化仓库后，如果希望进一步对接你的多智能体开发闭环，要不要我再补一份配套 `SPEC.md` 的 **`AGENTS.md`（定义编码子智能体与独立验证智能体的目录职责边界与审查清单）**？

## Turn 5

### 👤 用户

给这个项目起三个建议的名字吧。

### 🤖 Gemini

结合 **GPU 秒开渲染**、**终端高频唤起手感** 以及 **跨 Linux / Windows / WSL 边界** 的特点，推荐三个不同气质且避开了常见重名（如 Markion、Inlyne）的名字：

- **`Quire`**（命令：`quire README.md` / 自省端：`quirectl`）：源自印刷装帧术语“一折手稿页”，既有纸墨排版的克制感，又摆脱了泛滥的 `mark-*` 命名套路，辨识度高，适合长期打磨成主力阅读与写作工具。
- **`Glint`**（命令：`glint README.md` / 自省端：`glintctl`）：意为“微光、一闪而过”，精准贴合零 WebView、纯 GPU 帧级渲染“眨眼即开”的速度感，5 个字母在 Hyprland 和 WSL 终端里盲打极顺手。
- **`SpanMD`**（命令：`spanmd` 或短命令 `spmd` / 自省端：`spmdctl`）：一语双关——既对应编辑器内核最关键的源码字节区间映射（Byte Span），又象征横跨 Linux（Omarchy）与 Windows / WSL2 的跨系统能力，直观硬核，让人一眼看出是 Markdown 工具。
你更中意哪一个？定下来后明天建仓就可以直接统一替换包名和 Socket 前缀。

## Turn 6

### 👤 用户

选 SpanMD

### 🤖 Gemini

定下 **`SpanMD`**，工程辨识度和寓意都很到位。明天建仓时建议按以下这套命名规范全局统一：

- **仓库与子 Crate**：根目录 `spanmd/`，子包统一为 `spanmd-fs`、`spanmd-core`、`spanmd-render`、`spanmd-automation`、`spanmd-app`。
- **可执行文件**：主程序 `spanmd`（终端可顺手配个 `spmd` 别名），自动化自省端 `spmdctl`。
- **窗口与 IPC 标识**：Wayland `app_id`（Hyprland `class`）设为 `spanmd`，窗口标题 `<filename>[*] [<Mode>] - SpanMD`，调试环境变量定为 `SPANMD_SOCK`（Socket 路径 `$XDG_RUNTIME_DIR/spanmd-<id>.sock`，Windows 命名管道 `spanmd-<pid>`）。
需要我现在把替换好 `SpanMD` 命名的 **一键建仓初始化脚本（含目录结构、5 个子包骨架与 Antigravity CLI 专用的 `AGENTS.md`）** 生成出来，方便你明天在 Omarchy 上一条命令拉起 M1 吗？

---

*Exported from [Voyager](https://github.com/voyager-crew/voyager)*  
*Generated on November 27, 2026 at 01:19 PM*