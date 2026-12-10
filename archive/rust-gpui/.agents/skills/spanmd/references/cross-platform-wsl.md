# 跨平台隔离准则与 Windows / WSL2 适配方案

## 1. Omarchy 首日起手隔离四准则

为确保从 Omarchy（Linux / Wayland / Vulkan）迁移到 Windows 11（Win32 / DirectX 11 / DirectWrite）时业务层与视图层零返工，首日编码即执行以下隔离：

| 维度 | Omarchy (Linux) | Windows 11 + WSL2 | 代码隔离要求 |
| :--- | :--- | :--- | :--- |
| **窗口与渲染后端** | Wayland + Vulkan | Win32 + DirectX 11 | 完全交由 `gpui-kit` 平台条件特性管理，禁止在业务视图操作底层窗口裸句柄 |
| **中英混排字体栈** | FreeType + `Noto Sans CJK SC` / `JetBrains Mono` | DirectWrite + `Microsoft YaHei UI` / `Cascadia Mono` | 统一通过 `ThemeTypography` 读取字体配置，严禁在视图内写死字体名 |
| **快捷键与生命周期** | `Ctrl` 修饰符、关窗即退出 | `Ctrl` 修饰符、关窗即退出（注：无边框标题栏需验证 Win11 Aero Snap `WM_NCHITTEST`） | 使用 GPUI `Action` 在顶层按 `#[cfg(target_os = "...")]` 集中注册键位 |
| **行尾符与文件系统** | 本地 ext4 (`LF`) + `inotify` | 本地 NTFS (`CRLF`/`LF`) + WSL2 `9P` UNC (`LF`) | 缓冲区强制保留原文件 `LF`/`CRLF`；所有 I/O 走异步 `WorkspaceFs` |

---

## 2. Windows 访问 WSL2 Markdown 的四大深坑与解法

在 Windows 宿主访问 WSL2 文件走的是跨 Hyper-V 虚拟机的 Plan 9（`9P`）网络协议，路径表现为 `\\wsl.localhost\<Distro>\...`（或旧版 `\\wsl$\<Distro>\...`）。直接裸调 `std::fs` 会触发四个典型故障：

### 坑 1：`std::fs::canonicalize` 的 `\\?\UNC\` 扩展前缀破坏路径拼接
- **现象**：Windows 下对 `\\wsl.localhost\Ubuntu\home\...` 调用 `std::fs::canonicalize()` 会返回 `\\?\UNC\wsl.localhost\Ubuntu\...`，导致相对路径解析、资源加载或外部命令调用失败。
- **解法**：在 `crates/spanmd-fs` 中强制统一使用 `dunce::canonicalize` / `dunce::simplified` 剥离 `\\?\UNC\` 前缀，全局禁用裸 `std::fs::canonicalize`。

### 坑 2：文档内 Linux 绝对路径图片与软链接失效
- **现象**：WSL 仓库中的 Markdown 常包含 `/home/user/...` 或指向仓库根的图片路径，以及 Linux 符号链接（Symlink）；Windows 侧 `Path::new("/...")` 会错误解析到 `C:\...`。
- **解法**：`WorkspaceFs::resolve_asset` 检测当前文档是否位于 `\\wsl.localhost\<Distro>\` 下；若是，则将以 `/` 开头的路径重映射回 `\\wsl.localhost\<Distro>\` 根目录；对跨 9P 无法直接解引用的 Linux 软链接，后台异步调用 `wsl.exe -d <Distro> -- readlink -f <path>` 兜底。

### 坑 3：`notify` 原生监听在 9P 网络协议上静默丢事件
- **现象**：用户在 WSL 终端内用 Vim、Git 或 AI 编码工具修改了 `.md` 文件，Windows 原生 `ReadDirectoryChangesW` 经常收不到跨 9P 边界的通知，导致预览界面不热刷新。
- **解法**：`WorkspaceFs::watch` 识别到 `\\wsl.localhost\` 或 `\\wsl$\` 前缀时，自动对该激活文档降级为轻量异步 `PollWatcher`（500ms–1000ms 比对 `mtime` 与文件大小），低开销且 100% 可靠。

### 坑 4：WSL 发行版休眠冷启动卡死 UI 与跨 9P 遍历大目录极慢
- **现象**：目标 WSL 发行版处于休眠态时，首次访问 `\\wsl.localhost\<Distro>` 会触发数秒虚拟机唤醒阻塞；跨 9P 扫描含 `node_modules` 或 `.git` 的目录比本地磁盘慢一个数量级。
- **解法**：
  1. 启动时在 `cx.background_executor()` 后台异步探测 `wsl.exe -l -q` 获取发行版列表，唤醒期间 UI 展示非阻塞骨架加载态。
  2. 目录遍历统一使用 `ignore` crate 默认按 `.gitignore` 剪枝跳过 `.git`、`target`、`node_modules` 等无关海量目录。

---

## 3. WSL 文件层两阶段演进路线

- **阶段 V1（`WinUncWslFs`，M4 默认落地）**：基于 `\\wsl.localhost\` + `dunce` + `/` 资产重映射 + `PollWatcher` + `LF` 原样写回，几百行代码即可稳健覆盖日常单文件秒开与中型仓库浏览，并支持在 WSL 终端通过 `spanmd.exe "$(wslpath -w README.md)"` 直接唤起。
- **阶段 V2（`WslRpcFs`，超大型知识库按需升级）**：利用已在 Omarchy 验证成熟的 Linux 版 `spanmd-fs` 代码，交叉编译一个几 MB 的 `x86_64-unknown-linux-musl` 无头守护小进程随安装包分发；Windows 主程序通过 `wsl.exe -d <Distro>` 启动它走 stdio JSON-RPC 通信，无需修改任何 `spanmd-app` UI 代码即可获得原生 ext4 读写速度、Linux `inotify` 毫秒级监听与极速全文检索。
