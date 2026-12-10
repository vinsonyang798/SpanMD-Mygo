---
name: spanmd
description: SpanMD 跨平台原生 GPU Markdown 查看与编辑器项目知识库。当用户请求：(1) 了解 SpanMD 架构、子 Crate 边界或技术栈；(2) 查询开发、构建、spmdctl 自省或 hypruse 自动化验收命令；(3) 处理 GPUI Wayland/DirectX 跨平台、字体解耦或 Windows WSL2 文件系统适配问题时触发。
version: "0.3.0"
created_at: "2026-11-27"
updated_at: "2026-11-27"
---

# SpanMD 知识库

## 项目概览

- **项目名称**: SpanMD（主程序 `spanmd`，自省工具 `spmdctl`）
- **当前状态**: M1 验证基建与原生 Wayland 壳 + M2 极速只读查看器 + M3 交互式编辑器与双模切换（Live Preview / CJK IME / 图片粘贴）已完成并通过全量 L1/L2/L3 黑盒验收（42/42 测试、Clippy 零警告）
- **技术栈**: Rust (Edition 2024) + `gpui-kit` 0.11 (纯 Wayland/Vulkan) + `ropey` 1.6 + `pulldown-cmark` 0.13 + `tree-sitter-md` 0.5 + `syntect` 5.3 + `typst-svg` 0.15 + `mitex` 0.2 + `mermaid-rs-renderer` 0.3 + `interprocess` 2.4 + `arboard` 3.7 (`wayland-data-control`)
- **用途**: 零 WebView/Electron 开销的原生 GPU 加速跨平台 Markdown 查看与编辑器，首发 Omarchy (Arch Linux + Hyprland, Wayland/Vulkan)，平滑移植 Windows 11 (Win32/DirectX 11) 并原生支持查看/编辑 WSL2 内文档。

## 参考文档

| 文档 | 说明 |
|------|------|
| [overview.md](references/overview.md) | 项目概览、5 大架构红线、Cargo Workspace 5 子包模块结构与里程碑进度 |
| [commands.md](references/commands.md) | Omarchy 环境初始化、构建检查、L1 测试、快捷键与 M1/M2/M3 自动化验收命令速查 |
| [verification-architecture.md](references/verification-architecture.md) | L1/L2/L3 三层自动化验证架构、Wayland 后台帧刷新机制、`hypruse` 驱动规范与全量 `SemanticId` 清单 |
| [cross-platform-wsl.md](references/cross-platform-wsl.md) | Omarchy 至 Windows 11 跨平台隔离准则与 WSL2 (9P/UNC) 四大深坑解法 |
| [api/automation-ipc.md](references/api/automation-ipc.md) | `SPANMD_SOCK` 自动化自省 IPC (NDJSON) 协议、`AppStateSnapshot`、全量 `IpcAction` 与 `WorkspaceFs` 异步接口 |

## 更新日志

- **v0.3.0 (2026-11-27)**: 同步 M3 交互式编辑器与代码审查修复成果：`spanmd-core` 拆分为 `buffer/{mod,formatting,ime}.rs` 并接入 `tree-sitter-md` 增量语法高亮与 `LivePreview` 空行光标保留；`spanmd-app` 新增 `editor_input.rs`、`clipboard.rs`（Linux 启用 `arboard` `wayland-data-control`）、`app_view/editor.rs`、`EntityInputHandler` CJK IME 预编辑对齐、`Split` 滚轮双向同步、像素级 `Source` 滚动与光标跟随、非破坏性脏缓冲外部热刷新保护、`Read` 模式 IPC 写保护及 `./assets/` 图片粘贴落盘；扩展 `AppStateSnapshot` / `SemanticId` 与 `./scripts/verify-m3-hypruse.sh`（42/42 测试通过）。
- **v0.2.0 (2026-11-27)**: 同步 M1 + M2 落地实现：`spanmd-app` 模块化拆分（`app_view/{mod,tabs,assets,ipc,panels}.rs`）、全量交互控件 `SemanticId` 注册与快捷键绑定、`Ctrl+F` 文档内搜索栏与实机键盘验收、双缓冲帧自省与后台 Wayland 帧刷新解法、异步 `WorkspaceFs::normalize_path` / `ListDirOptions` / `DataUri`、结构化脚注与 Mermaid YAML frontmatter 支持，以及 `./scripts/verify-m1-hypruse.sh` + `./scripts/verify-m2-hypruse.sh` 端到端脚本。
- **v0.1.0 (2026-11-27)**: 初始化 SpanMD 项目知识库，收录架构规格、构建验证命令、三层 UI 自动化闭环规范、WSL2 跨平台避坑指南及 IPC 接口协议。
