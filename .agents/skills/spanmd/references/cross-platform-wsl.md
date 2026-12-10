# 跨平台隔离、字体解耦与 Windows WSL2 适配指南

> 权威来源：[`SPEC-MYGO.md` §1 & §4.1](../../../../docs/spec/SPEC-MYGO.md#L15-L203) · [`mygo-pure-go-spike-report.md` §3–§4](../../../../docs/research/mygo-pure-go-spike-report.md#L132-L185)

## 1. 目标平台矩阵与图形后端约定

| 目标维度 | Linux（主开发主机：Omarchy） | Windows 11 + WSL2 | macOS Apple Silicon |
| :--- | :--- | :--- | :--- |
| **构建约束** | `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64` | `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64` |
| **窗口与合成协议** | 原生 Wayland（`xwayland: false`、`app_id/class == "spanmd"`） | Win32 原生窗口 | Cocoa / NSWindow 原生窗口 |
| **GPU 渲染管线** | `purego` 运行期 `dlopen` `libvulkan.so.1`（Vulkan DMA-BUF 零拷贝，`AR24`）+ `libgtk-4.so.1`（**要求 GTK 4.14+**）；无 Vulkan 时退回多核 CPU 光栅 | Direct3D + DirectWrite | Metal + CoreText |
| **三端产物基线体积** | `16.44 MiB`（SLA 上限 `<= 18.00 MiB`） | `17.22 MiB`（SLA 上限 `<= 19.00 MiB`） | `15.41 MiB`（SLA 上限 `<= 17.00 MiB`） |
| **真机验收阶段** | Spike 3 已首轮实测，Phase G3 补全 `fcitx5` 与多屏 DPI | Phase G1 起交叉编过；Phase G3 真机验收 | Phase G1 起交叉编过；Phase G3 真机验收 |

- **分发运行时注意**：Linux 下 `ldd ./bin/spanmd` 仅显示 `libc.so.6` / `libpthread` / `libdl` / `linux-vdso`，因为 GTK 4 与 Vulkan 由 MyGo 在运行期按 `purego dlopen` 加载。面向旧发行版发布包须注明 **GTK >= 4.14** 系统前置条件。

## 2. 平台字体解耦：`ThemeTypography`（不变量 `I5`）

任何 UI 组件、`markdown.Theme`、菜单或编辑器控件**严禁硬编码字体家族名**，必须统一通过 `internal/ui.ThemeTypography` 按 `runtime.GOOS` 解析：

| 平台 | 正文 / UI 字体 (`ProseFont()`) | 等宽代码字体 (`MonoFont()`) |
| :--- | :--- | :--- |
| **Linux (Omarchy)** | `Noto Sans CJK SC` | `JetBrains Mono` |
| **Windows 11** | `Microsoft YaHei UI` | `Cascadia Mono` |
| **macOS** | `PingFang SC` | `SF Mono` |

## 3. 严格边界隔离：`internal/fs.WorkspaceFs`（不变量 `I3`）

`internal/ui`、`internal/doc` 与 `cmd/spanmd` 禁止调用 `os.*` 文件 API、`filepath.WalkDir`、`wsl.exe` 或手工拼 `/` / `\`，全部下沉至 `internal/fs` 并在后台 goroutine 异步执行：

### Windows 11 + WSL2 四大必须处理细节

1. **UNC 扩展前缀规范化（保留发行版根）**：
   - 剥离 Windows 扩展长路径前缀 `\\?\` 与 `\\?\UNC\`，还原规范形式 `\\wsl.localhost\<Distro>\...` 或 `\\wsl$\<Distro>\...`，避免因前缀不一致导致标签去重失效与绝对路径解析失败。
2. **WSL 根相对资源链接映射（禁止落回 `C:\`）**：
   - 当正在查看的文档位于 `\\wsl.localhost\<Distro>\...` 时，若 Markdown 引用以 `/` 开头的根相对路径（如 `![fig](/assets/fig.png)`），`ResolveAsset` 必须将其映射为 **`\\wsl.localhost\<Distro>\assets\fig.png`**，绝不能落回宿主盘 `C:\assets\fig.png`。
3. **非阻塞发行版枚举**：
   - 侧边栏/打开对话框枚举 WSL 发行版时，统一通过异步 `wsl.exe -l -q` 加 `context.WithTimeout(..., 2*time.Second)`（并处理 `wsl.exe` UTF-16LE 输出或空环境），严禁在 UI 线程同步阻塞或拉起处于 Stopped 状态的发行版。
4. **9P 桥接文件监听静默丢事件 → `PollWatcher` 兜底**：
   - 一手核查 MyGo `internal/windows/watch.go` 证实其基于 `ReadDirectoryChangesW`，跨 WSL2 `\\wsl.localhost\` 9P 桥接修改文件时**会静默丢失变更通知**（Spike 4）。
   - 因此 `LocalFs` 对本地盘（ext4 / NTFS / APFS）封装 `mygo.WatchFiles`（剪枝 `.git`、`node_modules`、`target`，支持原地写与 `tmp + os.Rename` 原子写）；一旦 `IsWslUncPath(path)` 为真，**自动切换至 `WinUncWslFs` 的 `PollWatcher`**：默认周期 **`750 ms`**（支持 `500–1000 ms` 配置），按活跃文档 `Size` + `ModTime` 比对触发 `WatchModified`。
   - **实现进度**：`PR-02` 已在 `internal/fs` 落地 UNC 剥离、WSL 根相对资源映射、2s 超时 `ListWslDistros`/`DecodeWslOutput` UTF-16LE 解析与 `PollWatcher` Linux 闭环测试；`Batch 2`（`PR-02.1`..`PR-02.5`）进一步补齐：`matchSegments` 仅对后代匹配末段 `/**` 以生效 `!foo/keep.md`、`newGitignoreMatcherForRoot` 自 `FindRepoRoot` 向下继承祖先 `.gitignore`、`ParseWslUncRoot`/`StripFileScheme`/`wslUncDir`/`ResolveAsset` 兼容 `//` 与 `file://wsl.localhost` 并保留跨发行版路径及 `%XX` 解码回退、`walkPollDir` 支持受限深度（`DefaultMaxDepth=6`）递归轮询与 `.gitignore` 变更跟踪、`atomicWriteBytes` 在覆写时显式 `os.Chmod` 保留原文件权限；Windows 11 + WSL2 真机实盘验收留待 `PR-14`。

## 4. 纯文本单一真源与行尾无损保真（不变量 `I2`）

- **逐行保真**：打开文档直接送入 `editor.NewBuffer(rawContent)`，依靠 MyGo `editor.Buffer` 逐行存储 `lineEnds` 保留 `LF`、`CRLF` 与 `MIXED` 混合行尾，保存时逐行原样写盘；禁止加载阶段全文 `.Replace("\r\n", "\n")`。
- **外部热重载隔离撤销栈**：监听触发磁盘修改后，仅在确认安全后计算差异并调用 `buf.EditRemote(...)` 提交，确保用户 `Ctrl+Z` / `CanUndo()` 栈只回退本地编辑，外部刷新内容完整保留。
- **图片粘贴落盘（`Ctrl+V`）**：检出剪贴板 `transfer.PNG` 时异步调用 `WorkspaceFs.SavePastedImage(ctx, docPath, pngBytes)`，写入 `<docDir>/assets/paste-<ts>-<hash>.png` 并向光标处插入相对 Markdown 链接 `./assets/...`。
