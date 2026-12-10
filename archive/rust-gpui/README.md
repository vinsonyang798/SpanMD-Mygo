# SpanMD Rust + GPUI 原版归档说明（Golden Oracle）

- **归档日期**：2026-12-10
- **归档范围**：原 Rust (Edition 2024) + GPUI (`gpui-kit = "0.11"`) 的全部源码（M1–M3 已完成、42/42 全量测试通过）、自动化脚本、原规格文档、原前期调研文档及原项目 Skill。

## 归档清单

| 原路径 | 归档后路径 | 内容说明 |
| :--- | :--- | :--- |
| `Cargo.toml`, `Cargo.lock` | [Cargo.toml](./Cargo.toml), [Cargo.lock](./Cargo.lock) | Cargo workspace 配置与锁文件 |
| `crates/` | [crates/](./crates) | `spanmd-fs`, `spanmd-core`, `spanmd-render`, `spanmd-automation`, `spanmd-app` 五个子 crate |
| `scripts/` | [scripts/](./scripts) | M1–M3 Hyprland 后台黑盒验收脚本 (`verify-m{1,2,3}-hypruse.sh`) |
| `AGENTS.md` | [AGENTS.md](./AGENTS.md) | 原 Rust 时代代理开发与验收守则 |
| `docs/spec/SPEC.md` | [docs/spec/SPEC.md](./docs/spec/SPEC.md) | 原 Rust 版项目规格说明书 |
| `docs/research/跨平台-Markdown-编辑器开发.md` | [docs/research/跨平台-Markdown-编辑器开发.md](./docs/research/跨平台-Markdown-编辑器开发.md) | 原早期选型分析文档 |
| `.agents/skills/spanmd/` | [.agents/skills/spanmd/](./.agents/skills/spanmd) | 原 Rust 版 SpanMD 项目知识库 Skill |

## 用途与约束

1. **行为黄金基线（Read-Only Golden Oracle）**：作为仓库根目录 **Go (`CGO_ENABLED=0`) + MyGo 1.0 Native UI** 净室重写版（见 [../../docs/spec/SPEC-MYGO.md](../../docs/spec/SPEC-MYGO.md)）的行为对照与测试平移基准。
2. **禁止修改与提前删除**：Go 新栈尚未完整通过 M1–M4 对等验收前，请勿修改或删除本归档目录下的 Rust 源码。

## 校验归档工作区完整性

```bash
# 从仓库根目录校验 Cargo workspace 结构仍完整可解析
cargo metadata --manifest-path archive/rust-gpui/Cargo.toml --no-deps --format-version 1 > /dev/null

# 如需运行原版 L1 单元测试
cargo test --manifest-path archive/rust-gpui/Cargo.toml --workspace
```
