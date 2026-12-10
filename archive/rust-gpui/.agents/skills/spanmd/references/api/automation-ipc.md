# 自动化自省 IPC 协议与核心 Trait 约定

## 1. `SPANMD_SOCK` 本地 IPC 协议 (`crates/spanmd-automation`)

- **传输层**：`interprocess::local_socket`
  - Linux：Unix Domain Socket 文件路径（如 `$XDG_RUNTIME_DIR/spanmd-<id>.sock`，启动时自动清理残留旧文件）
  - Windows：Named Pipe 命名空间（如 `spanmd-<pid>`，不含 `/` 或 `\` 时走 `GenericNamespaced`）
- **编码格式**：单行 JSON（NDJSON，每条请求与响应均以 `\n` 结尾，支持单连接多请求）。

### 1.1 请求消息 (`AutomationRequest`)

采用 `#[serde(tag = "cmd", rename_all = "snake_case")]`：

```json
{"cmd": "ping"}
{"cmd": "get_state"}
{"cmd": "list_bounds"}
{"cmd": "get_bounds", "semantic_id": "editor.canvas"}
{"cmd": "dispatch_action", "action": "window.force_repaint"}
```

### 1.2 响应消息 (`AutomationResponse`)

采用 `#[serde(tag = "status", rename_all = "snake_case")]`：

- 成功：`{"status": "ok", "data": { ... }}`
- 错误：`{"status": "error", "message": "semantic_id not found in current frame: editor.unknown"}`

### 1.3 状态快照 (`AppStateSnapshot`) 与坐标结构 (`ElementRecord`)

`get_state` 返回的 `data` 字段结构：

| 字段 | 类型 | 说明 |
| :--- | :--- | :--- |
| `window_title` | `String` | 当前窗口标题（`<filename>[*] [<Mode>] - SpanMD`） |
| `active_file` | `Option<String>` | 当前打开文档规范化路径 |
| `line_ending` | `String` | `"LF"` 或 `"CRLF"` |
| `editor_mode` | `String` | `"read"` \| `"source"` \| `"split"` \| `"live_preview"` |
| `cursor_line` | `usize` | 当前光标行号（0-based） |
| `cursor_col` | `usize` | 当前光标列号（0-based） |
| `block_count` | `usize` | 当前文档解析出的顶层块数量 |
| `dirty` | `bool` | 是否存在未保存修改 |
| `frame_seq` | `u64` | 单调递增的已提交渲染帧序号 |
| `last_error` | `Option<String>` | 最近一次渲染、监听或 I/O 错误摘要 |
| `open_tabs` | `Vec<String>` | 当前已打开的全部标签标题列表（`#[serde(default)]`） |
| `outline_count` | `usize` | 当前文档大纲标题总数（`#[serde(default)]`） |
| `scroll_offset_y` | `f32` | 当前激活视口垂直滚动偏移量（`prepaint` 后同步，`#[serde(default)]`） |
| `search_open` | `bool` | `Ctrl+F` 文档内搜索栏是否处于打开状态（`#[serde(default)]`） |
| `search_query` | `String` | 当前搜索关键词文本（`#[serde(default)]`） |
| `search_match_count` | `usize` | 当前文档匹配总数（`#[serde(default)]`） |
| `search_active_match` | `usize` | 当前高亮匹配项索引（0-based，`#[serde(default)]`） |
| `selection_len` | `usize` | 当前编辑器选区 UTF-8 字节长度（`#[serde(default)]`） |
| `can_undo` | `bool` | 撤销栈是否可用（`#[serde(default)]`） |
| `can_redo` | `bool` | 重做栈是否可用（`#[serde(default)]`） |
| `active_block_index` | `Option<usize>` | 当前光标所在块索引（`LivePreview` 展开块或普通模式当前块，`#[serde(default)]`） |
| `ime_marked_text` | `Option<String>` | 当前 CJK IME 预编辑（marked/preedit）文本（`#[serde(default)]`） |
| `preview_sync_block` | `Option<usize>` | `Split` 模式当前同步定位的预览块索引（`#[serde(default)]`） |

### 1.4 已注册 `IpcAction` 清单 (`crates/spanmd-app/src/app_view/ipc.rs`)

所有 `spmdctl action <name>` 指令由类型化 `IpcAction::parse` 解析并直接委托至 GPUI `on_*` 处理器；**`Read` 模式下所有文本/格式/IME/图片变更类指令均返回 `status: "error"` 拒绝写入**：

- `window.force_repaint` — 同步执行 `window.refresh()` + `window.draw(cx)`，递增 `frame_seq` 并返回新序号
- `editor.cycle_mode` / `editor.mode.read` / `editor.mode.source` / `editor.mode.split` / `editor.mode.live_preview`
- `workspace.toggle_sidebar` / `workspace.toggle_outline`
- `document.reload` / `file.open_dialog` / `file.open:<path>`
- `tabs.next` / `tabs.prev` / `tabs.close` / `pane.toggle_split`
- `outline.jump:<idx>`（`Source`/`Split` 按像素行高精准滚动，`Read`/`LivePreview` 按块索引滚动）
- `editor.scroll_y:<y>`
- `search.find:<query>` / `search.next` / `search.prev` / `search.close`
- `editor.save` / `editor.undo` / `editor.redo`
- `editor.bold` / `editor.italic` / `editor.inline_code`
- `editor.select_all` / `editor.copy` / `editor.cut` / `editor.paste`
- `editor.insert:<text>` / `editor.set_cursor:<byte>` / `editor.select_range:<start>:<end>`
- `editor.activate_block:<idx>`（在 `LivePreview` / `Split` 中展开或定位至指定块并同步源码滚动）
- `editor.ime_preedit:<text>` / `editor.ime_commit:<text>`
- `editor.paste_image_b64:<base64_png>`（经 `WorkspaceFs::save_pasted_image` 写入 `./assets/paste-*.png` 并插入 Markdown 图片语法）

---

## 2. `WorkspaceFs` 跨平台异步虚拟文件系统约定 (`crates/spanmd-fs`)

`spanmd-app` 仅依赖 `WorkspaceFs` 抽象，所有磁盘 I/O 与路径规范化均在后台线程异步执行（通过 `smol::unblock` + GPUI `cx.background_executor()`）：

- **`async fn normalize_path(&self, path)`**：后台异步经 `dunce` 规范化路径（剥离 Windows `\\?\UNC\` 前缀，安全支持尚不存在的目标路径）。
- **`async fn metadata(&self, path)`**：获取 `FileMetadata { path, is_dir, is_file, len }`。
- **`async fn read_document(&self, path)`**：读取 UTF-8 文本，探测并返回原始 `LineEnding`（`Lf` / `Crlf`，serde 统一为 `"LF"`/`"CRLF"`）与规范化路径。
- **`async fn write_document(&self, path, content, line_ending)`**：通过临时文件原子重命名写回磁盘，保留软链接与原文件换行符（含孤立 `\r`）。
- **`async fn read_bytes(&self, path)` / `write_bytes(&self, path, bytes)`**：异步原子读写二进制资源（本地图片读取、自动创建父目录的临时文件+重命名写入）。
- **`async fn save_pasted_image(&self, doc_path, png_bytes)`**：将剪贴板 PNG 字节异步原子写入 `<doc_dir>/assets/paste-<timestamp>-<short_hash>.png`（自动创建 `assets/` 目录），返回 `(normalized_abs_path, "./assets/<filename>.png")`。
- **`async fn list_dir(&self, root)` / `list_dir_with_options(&self, root, options)`**：基于 `ignore` 按 `.gitignore` 剪枝并跳过 `.git`/`node_modules`/`target` 及无权限子目录（`tracing::warn!` 而不中断整树）。`ListDirOptions::default()` 限深 6 层 / 5000 项；单文件父目录加载使用 `ListDirOptions::single_file_parent()`（2 层 / 500 项）。
- **`async fn resolve_asset(&self, doc_path, raw_link)`**：返回 `ResolvedAsset::Local(PathBuf)`、`ResolvedAsset::DataUri(String)`（RFC 2397 内联图片）或 `ResolvedAsset::External(String)`；支持相对路径、仓库根 `/`、URL 编码与软链接。
- **`async fn watch(&self, path)`**：返回 `WatchHandle`，单文件模式监听父目录以可靠捕获原地写与 Vim/Git 原子重命名（以及 `Removed` 删除事件）；上层对脏缓冲启用非破坏性保护（仅提示错误不覆盖未保存内容与撤销栈），对内容一致的自保存回声静默忽略以保留撤销历史。
