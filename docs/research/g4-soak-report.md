# Phase G4 PR-15：200 KB+ 密集公式与 Mermaid 长稳压测、GPU 句柄 LRU 调优与 Plan B 遥测报告

> **状态**：**Review Gate 已放行并合入 `master`（合并提交 `ad966d3`，源分支 `pr/15-soak-gpu-telemetry` @ `e08fb59`；进度 `14/16`：`PR-14` 等真机挂起，`PR-16` 未启动）**  
> **来源**：`pr/15-soak-gpu-telemetry` (`e08fb59`) → `master` (`ad966d3`)  
> **调度说明**：依据用户 **2026-12-10 21:44** 拍板决策，**PR-14（Windows 11 + WSL2 / Apple Silicon macOS 真机）因真机尚未就绪暂行挂起**（未完成亦未跳过，保留全部验收复选框待后续实机执行），改序先完成本地 **PR-15** 并在验收后提交 Review Gate，待用户拍板后再定后续执行顺序。  
> **闭环缺口**：关闭 [`mygo-pure-go-spike-report.md`](mygo-pure-go-spike-report.md) **§9.4 缺口 #5**（200 KB+ 密集混排长稳 GC 停顿、`HandleCache` 显存/句柄收敛、以及 `SPEC-MYGO.md` §8 真实语料 `TierSourcePill` 命中率观测）。

---

## 1. 交付资产与测试覆盖总览

| 组件 | 路径 | 职责与核心设计 |
| :--- | :--- | :--- |
| **遥测与 200 KB+ 语料生成器** | [`internal/render/metrics.go`](../../internal/render/metrics.go) | 无锁 `tierMetrics` 原子计数（区分 `calls`/`uncached` 与 `SourcePill` DSL vs 回退）、`MetricsProvider` 接口、`PlanBTierSourcePillThresholdLow=0.05` / `High=0.08` 判定、`GenerateDenseSoakMarkdown(DefaultSoakDocConfig())`（确定性 `234,530 B` `LF` 文档） |
| **渲染引擎遥测接入** | [`internal/render/engine.go`](../../internal/render/engine.go) | 在 `EngineService.RenderMath` 中记录缓存命中/未命中与 4 级分层分布，暴露 `Metrics()` / `ResetMetrics()` |
| **有界 GPU 句柄 LRU 与热路径优化** | [`internal/ui/render_bridge.go`](../../internal/ui/render_bridge.go) | 用 O(1) 扁平索引驱动 `boundedLRU[handleCacheKey, *ui.SVG]` 替换 `container/list`（上限 `256`，跟踪 `hits/misses/evictions/highWater`）；纯 ASCII 公式跳过 `MeasureTextFunc` 闭包分配 |
| **只读遥测 IPC 与热路径收口** | [`internal/ui/actions.go`](../../internal/ui/actions.go), [`internal/ui/workspace_model.go`](../../internal/ui/workspace_model.go) | 新增只读 `render.metrics`（`ActionRenderMetrics`，不改变 23 字段 `AppStateSnapshot`）；移除磁盘 `.svg` 监听误清 `HandleCache` 导致 `e.pictures` 孤儿句柄积累的隐患（Pitfall 15）；缓存 `SerializedString()` 与信号签名去重并记忆化 `PreviewBlockItems` |
| **大图/长文 UI 窗口化调优** | [`internal/doc/live_preview.go`](../../internal/doc/live_preview.go), [`internal/ui/live_preview_pane.go`](../../internal/ui/live_preview_pane.go), [`internal/ui/read_pane.go`](../../internal/ui/read_pane.go), [`internal/ui/source_pane.go`](../../internal/ui/source_pane.go), [`internal/ui/split_pane.go`](../../internal/ui/split_pane.go) | `BlockCount > 64` 时按视口/光标量化窗口 `[bucket-16, bucket+40]` 投影 `LivePreview` 并基于 `BlockSpans()` 二分定位早停；本地切片 diff 跳过未变 `LineStyles`/`Replacements`/`Blocks`（避免触发 `SetReplacements` → `rope.Prefix` `O(N)` 重算）；光标切换优先于滞后 `ScrollY`；`ReadPane` `ui.List` 补齐 `ScrollTo` |
| **单测与微观性能剖析测试** | [`internal/render/soak_test.go`](../../internal/render/soak_test.go), [`internal/ui/render_bridge_soak_test.go`](../../internal/ui/render_bridge_soak_test.go), [`internal/doc/live_preview_test.go`](../../internal/doc/live_preview_test.go) | 验证 `340 -> 256` 句柄淘汰与暗色像素无损重建、Tier 0–3 求和、`render.metrics` 跨模式遥测、窗口化投影、200 KB 增量编辑与 UI 帧分步剖析 |
| **隔离 Hyprland 压测脚本与夹具 CLI** | [`scripts/gen_soak_doc.go`](../../scripts/gen_soak_doc.go), [`scripts/verify-soak-200kb.sh`](../../scripts/verify-soak-200kb.sh) | `--quick` (60s) 与 `--full` (300s) 模式，在后台静默 Hyprland 工作区 `99` 驱动全量章节预热与持续四模滚动/编辑/检索/存盘 |

---

## 2. 确定性 200 KB+ 密集语料组成（`DefaultSoakDocConfig()`）

| 指标 | 实测值 | 构成明细 |
| :--- | :--- | :--- |
| **文档字节大小 & 行尾** | **`234,530 B`**（`229.03 KiB`），严格 `LF` | 18 章（`55` 个标题、`838` 顶层 AST 块），含中英混排正文与行内公式 |
| **GFM 表格数** | **`18`** | 每章 1 张 5 列固定比例宽表格（`BuildFixedWidthTableBlock`，防 Pitfall 4 `~760 px` 膨胀） |
| **唯一数学公式数** | **`144`** | Tier 0 Direct **`88`**（行内 `44` + 块级 `44`）、Tier 1 DegradeRender **`48`**、Tier 2 SourcePill **`6`**（DSL 样本）、Tier 3 ErrorCard **`2`** |
| **语料基准 Plan B 比率** | **有效 `4.23%`**（全公式 `4.17%`） | `6 / (88 + 48 + 6) = 4.2254%`（未命中与总调用一致），处于 **`<= 5%–8%` 触发线以下（`below_threshold`）** |
| **唯一 Mermaid 图表数** | **`16`** | 覆盖 `go-mermaid@v0.1.6` 全 **8 类图族**（Flowchart、Sequence、Class、State、ER、Journey、Pie、Timeline）且均通过结构检验 |

---

## 3. UI 热路径调优前后实测对比

在 `PR-15` 开发早期针对 `234,530 B` 密集语料的第一次剖析中，主瓶颈来自两处上游行为（新增 **Pitfall 15 / Pitfall 16**）：
1. 每次编辑/光标步进即使选区块未变，仍向 `editor.State.SetReplacements` 提交全量 `Replacements`（并受 `livePreviewProjectionWindow` 内未区分 `cursorLine != lastCursorLine` 时的旧 `ScrollY()` 拉扯），引发 `editor.(*view).forgetLines` / `replacedLines` 循环调用 `rope.Text.LineOf`（`rope.Prefix` 全文 UTF-8 计数）占用 `~73%` CPU；
2. 磁盘 `.svg` 事件清空 `HandleCache` 会使底层 `mygo/ui/image.go` 只增不删的 `e.pictures[*svg.Doc]` 积累孤儿引用，且每次 `BuildLivePreviewPane` 对全量块调用 `st.Rect`。

通过 **O(1) 扁平 LRU + 去除误清缓存 + `LivePreview` `BlockSpans` 窗口化二分早停 + 本地切片 diff + 光标跳转优先窗定位 + 限域 `boundsSpans`（`[active-8, active+16]`）** 后，实测对比：

| 指标 | 调优前基线 | 调优后终态 | 改善幅度 |
| :--- | :--- | :--- | :--- |
| `BenchmarkDense200KB_UIFrameProfile`（4 模 + 跳转 + 编辑/撤销） | `58.82 ms/op`（`5.96 MB/op`） | **5 轮中位 `6.7552 ms/op`**（范围 `6.5295..8.1512 ms/op`，`1.98 MB/op`） | **提速 `8.7×`** |
| `TestDense200KB_StepTimingBreakdown`: `15_reenter_livepreview` | `71.255 ms` | `21.343 ms`（`action=2.722 ms`） | `-70.0%` |
| `TestDense200KB_StepTimingBreakdown`: `11_enter_source` | `189.786 ms` | `5.076 ms`（`action=4.173 ms`） | **`-97.3%`** |
| `TestDense200KB_StepTimingBreakdown`: `10_livepreview_undo` | `15.43 ms`（`action=11.00 ms`） | `4.297 ms`（`action=1.646 ms`） | `-72.2%` |
| `verify-soak-200kb.sh --quick`（60s）稳态非 GC 帧 `p50 / p95` | `p50=6.700 ms`, `p95=65.300 ms` | **`p50=1.500 ms`**, **`p95=8.000 ms`** | **`p95` 降 `8.2×` 达标** |

---

## 4. Hyprland 实机 60s `--quick` 与 5 分钟（300s）完整长稳压测结果

两条压测均在宿主 Omarchy Hyprland（`workspace 99 silent`，`xwayland: false`、`class == "spanmd"`、零抢焦点）下挂 `MYGO_FRAME_STATS=all` 与 `GODEBUG=gctrace=1` 实跑：
- **口径说明**：`[3/6]` 预热阶段遍历全量 `55` 个标题并切过四模（记录 `warmup_end_frame` 与 `warmup_non_gc` 供全透明审计）；进入 `[4/6]` 后 **100% 全部非 GC 帧**（含持续 `Read -> Split -> LivePreview -> Source` 模式切换、`Page_Down`/`Down`/`Page_Up` 滚动、`editor.insert`/`undo`、章内 `outline.jump_next`、全文检索 `search.*` 与 `editor.save`）**均计入 `steady_non_gc` 主 SLA，无任何免考扣减**。

| 观测维度 | SLA 门槛 | `--quick` (60 s，实际 `1m6s`) | **完整 `--full` (300 s，实际 `5m3s`，34 轮四模循环)** | 结论 |
| :--- | :--- | :--- | :--- | :--- |
| **总帧数 / 稳态非 GC 帧数** | 零崩溃 / 零死锁 | `total=246`（启动 2，GC 11，预热 86，`steady_non_gc=147`） | `total=1231`（启动 2，GC 18，预热 110，`steady_non_gc=1101`） | **PASS** |
| **稳态非 GC 帧 `p50` / `p95`** | `p95 <= 8.3 ms` | **`p50 = 1.500 ms`** / **`p95 = 8.000 ms`** | **`p50 = 1.600 ms`** / **`p95 = 5.200 ms`** | **PASS** |
| **稳态非 GC 帧 `p99` / `max` / 超 8.3 帧数** | 全量显式记录 | `p99=12.300 ms`, `max=12.700 ms`, `over_8_3=7` (`4.76%`) | `p99=12.700 ms`, `max=26.600 ms`, `over_8_3=36` (`3.27%`) | **已记录** |
| **预热期非 GC 帧分布（透明口径）** | 仅供参考（含冷挂载） | `p50=0.400 ms`, `p95=18.100 ms`, `max=25.500 ms` | `p50=0.600 ms`, `p95=17.900 ms`, `max=31.900 ms` | — |
| **GC STW 停顿（`warmed` 区间）** | **`p99 <= 15.0 ms`** | 48 次（`warmed=24`）：`p50=0.049 ms`, `p95=0.213 ms`, **`p99=0.255 ms`**, `max=0.255 ms` | 141 次（`warmed=95`）：`p50=0.053 ms`, `p95=0.203 ms`, **`p99=7.505 ms`**, `max=7.505 ms` | **PASS** |
| **`VmRSS` 初始 / 峰值 / 末窗口** | 末 3 分钟（180s）漂移 `<= +-10%` | `220.87 -> peak 266.50 MiB`；末 36s `253.05 -> 266.50 MiB` | `225.15 -> peak 295.58 MiB`；末 180s `281.28 -> 288.94 MiB`（min `279.02` / max `295.58`） | **PASS** |
| **`VmRSS` 末窗口净漂移 / 极差波动** | `<= 10.0%` | **`+5.31%`** / **`5.31%`** | **`+2.72%`** / **`5.89%`** | **PASS** |
| **`HandleCache` 实机水位 / 命中** | **`<= 256`** | `130 / 256`（`hw=130`, `hits=238`, `evictions=0`） | `156 / 256`（`hw=156`, `hits=1127`, `evictions=0`） | **PASS** |
| **Go Heap（压测末 `t=301s`）** | 观察稳定平台 | `heap_alloc=29.58 MiB`, `heap_inuse=33.75 MiB`, `num_gc=47` | `heap_alloc=60.10 MiB` (`63,017,752 B`), `heap_inuse=63.75 MiB`, `sys=92.21 MiB`, `num_gc=139` | **PASS** |
| **磁盘 `LF` 与终态视觉截图** | `>= 200 KB` 无 `CRLF`、非黑屏 | `soak-quick-final.png` (`1896x1026`, `distinct=74`) | `soak-full-final.png` (`1896x1026`, `distinct=74`)，磁盘 `LF` 校验通过 | **PASS** |

- **关于 `over_8_3=36` 帧明细（5 分钟稳态期间）**：主要分布在周期性四模整窗切换与章节跳转首帧（最大两帧 `F846 = 26.6 ms` [layout `21.6 ms`, `allocs=25,064`, `layouts=255`]、`F844 = 21.2 ms` [layout `18.9 ms`]，其余集中于 `8.4–16.6 ms`），而连续滚动与编辑交互帧稳定处于 `0.2–5.2 ms`（`p50 = 1.600 ms`、`p95 = 5.200 ms <= 8.3 ms`）。全部 36 帧元数据均完整保存在验证产物 `soak-full-summary.json` 中。
- **关于 256 上限淘汰单测证据**：由于全语料唯一公式+Mermaid 合计 `160` 项（含错卡 `< 256`），实机 300s 压测工作集锁定于 `high_water = 156 / 256`；而超限淘汰行为由 [`TestRenderBridge_256CapEvictionAndRebuildNoCorruption`](../../internal/ui/render_bridge_soak_test.go) 直接证明——连续插入 `340` 个含 CJK 槽位公式后 `HandleCacheLen() == 256`、`evictions == 84`，淘汰后的最旧句柄清空重编译后无任何 `e.pictures` 损坏且暗色像素检查全绿。

---

## 5. `SPEC-MYGO.md` §8 Plan B（`sobek`）触发率实测结论

| 统计口径 | Tier 0 Direct | Tier 1 Degrade | **Tier 2 SourcePill** | Tier 3 ErrorCard | 有效公式占比 `T2/(T0+T1+T2)` | 全公式占比 `T2/Total` | Plan B 判决 |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :--- |
| **确定性全语料基准** | `88` | `48` | `6`（DSL 6 / 回退 0） | `2` | **`4.23%`** (`0.04225`) | `4.17%` | `below_threshold` |
| **60s 实机总调用（`calls`）** | `276` | `75` | `13`（DSL 13 / 回退 0） | `18` | **`3.57%`** (`0.03571`) | `3.40%` | `below_threshold` |
| **60s 实机未命中（`uncached`）** | `80` | `39` | `5`（DSL 5 / 回退 0） | `3` | **`4.03%`** (`0.04032`) | `3.94%` | `below_threshold` |
| **300s 实机总调用（`calls`）** | `930` | `253` | `62`（DSL 54 / 回退 8） | `120` | **`4.98%`** (`0.04980`) | `4.54%` | `below_threshold` |
| **300s 实机未命中（`uncached`）** | `90` | `47` | `7`（DSL 5 / 回退 2） | `3` | **`4.86%`** (`0.04861`) | `4.76%` | `below_threshold` |

**判决**：无论静态语料（`4.23%`）还是 5 分钟实机压测（`4.98%` 调用 / `4.86%` 未命中），有效公式 `TierSourcePill` 命中率均位于 `SPEC-MYGO.md` §8 **`> 5%–8%`** 观察/触发阈值之下（`below_threshold`）。按 `ADR-2026-12-10` 保持纯 Go + `gomathgo` 默认链路，**不引入 `sobek`/`wazero`/`qjs`/`mathjax`**（`math_sobek_planb.go` 维持严格 build-tag 隔离），全端静态体积与 `I7` 零 bloat 红线继续稳固保持。

---

## 6. 5 轮核心基准与 PR-10 / PR-12 基线对比及 `pprof` 瓶颈画像

### 6.1 5 轮基准测试结果（`CGO_ENABLED=0`，`Intel i5-9300H`，`Go 1.27.4`）

| 基准项 | 本次 5 轮实测（中位 / 范围） | 对比基准（PR-05 / PR-10 / PR-12） | SLA & 结论 |
| :--- | :--- | :--- | :--- |
| `BenchmarkDocParse200KB` | **`3.7940 ms/op`**（`3.7391..3.9351 ms`, `5.93 MB/op`, `7013 allocs`） | PR-05: `4.0061 ms/op`（**快 5.3%**） | `<= 5.0 ms` **PASS** |
| `BenchmarkDocIncrementalAST200KB` | **`0.6008 ms/op`**（`0.5989..0.6062 ms`, `6 allocs`） | PR-05: `0.6111 ms/op` | `<= 1.0 ms` **PASS** |
| `BenchmarkDocIncrementalEdit200KB` | **`0.6145 ms/op`**（`0.6095..0.6204 ms`, `1.47 MB/op`, `29 allocs`） | PR-05: `0.6185 ms/op` | **`<= 1.0 ms` PASS**（5 轮全 `<= 0.621 ms`） |
| `BenchmarkDocSyncASTViaBufferEdit200KB` | **`0.8503 ms/op`**（`0.8410..0.8562 ms`, `1.68 MB/op`, `30 allocs`） | 首次新增全 `Buffer.Edit -> SyncAST` 端到端 | **`<= 1.0 ms` PASS**（5 轮全 `<= 0.857 ms`） |
| `BenchmarkDense200KBIncrementalEdit`（UI 模型层） | **`0.1467 ms/op`**（`0.1452..0.1512 ms`, `418 KB/op`, `22 allocs`） | 234 KB 密集公式文档 UI `InsertText` 同步 | **`<= 1.0 ms` PASS** |
| `BenchmarkDense200KB_UIFrameProfile`（4 模 + 跳转 + 编辑） | **`6.7552 ms/op`**（`6.5295..8.1512 ms`, `1.98 MB/op`, `~6239 allocs`） | PR-10 `ModeCycleAndEdit200KB`: `7.5816 ms/op`（**快 10.9%**，更含 4 模切换） | 稳态帧裕量充足 **PASS** |
| `BenchmarkRender_CacheHit` | **`391.9 ns/op`**（`389.4..691.4 ns`, `208 B/op`, `1 alloc`） | PR-04: `394.0 ns/op` | `<= 1 µs/op` **PASS** |
| `BenchmarkPrecheck_*` | **`5.337..104.9 ns/op`**, **`0 B/op, 0 allocs`** | PR-03 / Spike: `12.7..108.3 ns`, `0 allocs` | `<= 200 ns / 0 allocs` **PASS** |
| `BenchmarkSoak200KB_RenderCorpusCold`（160 项冷绘） | **`25.222 ms/op`**（`24.914..25.344 ms`, `16.49 MB/op`） | 单公式均值 **`175 µs`**（144 公式） | 首次预热开销可控 **PASS** |
| `BenchmarkSoak200KB_RenderCorpusWarm`（160 项热命中） | **`79.527 µs/op`**（`78.948..80.189 µs`, `160 allocs`） | 单项 **`~497 ns/op`** | **PASS** |
| `./scripts/verify-all-l3.sh`（M1/M2/M3 回归） | **总耗时 `30,730 ms`**：M1 `max=0.700 ms`、M2 `p50=0.500 / interactive_max=2.400 ms`（1 冷挂载 F18=`10.0 ms`）、M3 `p50=0.200 / interactive_max=1.300 / max=1.400 ms`（零超 8.3） | PR-12 3 轮 (`30.8s`, M2 `interactive_max=5.6..7.5`, M3 `interactive_max=3.1..3.4`) · PR-13 (`30.9s`, M3 `max=3.9 ms`) | **L3 稳态帧优于干线基线 PASS** |

### 6.2 独立未计量 `pprof` CPU & GC 分配限制器摘要

通过独立运行 `-benchtime=2s -cpuprofile / -memprofile` 采样（未混入正式 5 轮计时）：
- **文档层 (`BenchmarkDocIncrementalEdit200KB`, `0.606 ms/op`)**：
  - CPU：`mygo/ui/markdown/parser.(*Document).edit` 占 **`48.69%` cum**，Go GC 后台标记 `runtime.gcBgMarkWorker` **`24.20%` cum**，`DocumentSession.refreshDerived` **`18.08%` cum**（`syncTopBlocksInPlace` `11.66%`、`advanceLineCursor` `7.29%`）。
  - 分配（`5,488.10 MB` 总采样）：上游 `parser.(*Document).edit` 独占 **`99.01%` (`5,434.03 MB`)**；`rope.ReplaceBytes` 仅 `0.51%`。说明纯增量 AST 瓶颈几乎全在上游全量切片重写，SpanMD 自身派生同步已压缩至微秒级。
- **渲染冷编译 (`BenchmarkSoak200KB_RenderCorpusCold`, `26.23 ms/op`)**：
  - CPU：`gomathgo/mathsvg.FromMathML` **`69.73%` cum**（`layout.SVG` `46.60%`、`strconv.FormatFloat`/`ftoa64` `23.81%` cum）。
  - 分配（`1,481.03 MB`）：`gomathgo/internal/opentype.(*cff).outline` **`50.25%` cum**（`charstring.add` **`42.62%` flat**），仅在缓存冷未命中时发生；命中 `ByteLRU` + `HandleCache` 后降为 `391.9 ns / 1 alloc`。
- **UI 全路径 (`BenchmarkDense200KB_UIFrameProfile`, `6.64 ms/op`)**：
  - CPU：主耗时均匀落于 MyGo 引擎主循环 `ui.(*engine).frame` **`50.63%` cum**（`layout` `43.42%`、`arrange/flex` `35.68%`、`reactive.Handle` `34.59%`）、CGo/Wayland/字体调用 `runtime.cgocall` `13.33%` cum 与编辑器行尾扫描 `view.rowEnd` `12.25%` cum / `rope.unitsForRunes` `11.71%` cum。
  - 分配（`1,295.36 MB`）：`bytealg.MakeNoZero` `22.56%`、`parser.(*Document).edit` `13.89%`、`DocumentSession.SerializedString` `8.64%`（主要在首次模式变更编辑后缓存重建）。

---

## 7. 门禁与最终视觉检查确认

- `CGO_ENABLED=0 go test -count=1 ./...`：**全量通过**
- `CGO_ENABLED=1 go test -race -count=1 ./...`：**全量通过（零 data race）**
- `./scripts/check-gates.sh`：**6/6 门禁 `exit 0`**（`I3/I6/I7/DAG/Pitfall`、零禁用 JS/Wasm 依赖、`go vet`、非竞态/竞态测试、三端 `CGO_ENABLED=0` 剥离体积严格位于 `<= 18/19/17 MiB` 预算内、`archive/rust-gpui/` 零改动）
- **终态视觉截图核验**：`soak-full-final.png`（`1896x1026`，Split 视图）实拍确认 Tier 0 矩阵/分式/积分/中文公式、`align` 多行公式、`\textcolor{#ff6b6b}` 显式着色、Tier 2 蓝框 SourcePill（`\ce{CO2 + H2O <=> H2CO3}`）、Tier 3 红框错误卡、Mermaid 暗色矢量图、55 项右栏大纲及底栏 `Split · LF · Ln 9, Col 1 · 838 blocks` 全部渲染锐利、零黑底隐身、零 `<text>` 死锁、零裁切。

---

## 8. 补充复测记录（`$interrogate` Batch 1：`fix/batch-1-p1-data-loss-and-pr15`，`2026-12-11`）

针对 `$interrogate` 审查暴露的 `PR-15.1`（`sameEditorBlocks` 忽略 `Content`/版本）、`PR-15.2`（`LivePreview` 滚轮与高视口窗口冻结）、`PR-15.3`（虚拟化 `ReadPane` `OutlineJump` 死代码）及 `PR-15.4`（Plan B 指标 `0.05` 边界与热缓存口径矛盾），在分支 `fix/batch-1-p1-data-loss-and-pr15` 完成修复后执行全链路复测（零抢焦点，静默工作区 `99`）：

- **5 轮热点基准（`CGO_ENABLED=0`）**：
  - `BenchmarkDocIncrementalEdit200KB`：5 轮 `0.6182 / 0.6111 / 0.6109 / 0.6106 / 0.6131 ms/op`，中位 **`0.6111 ms/op`**（`1.47 MB/op`, `29 allocs`, SLA `<= 1.0 ms` PASS）。
  - `BenchmarkDense200KB_UIFrameProfile`：5 轮 `8.3866 / 7.1395 / 6.9500 / 7.1961 / 7.2646 ms/op`，中位 **`7.1961 ms/op`**（`2.19 MB/op`, SLA `<= 8.3 ms` PASS）。
- **L3 回归（`./scripts/verify-all-l3.sh`，总耗时 `31,168 ms`，方案 A）**：
  - `M1`: `steady_n=2 p50=1.550ms interactive_max=2.000ms max=2.000ms`
  - `M2`: `steady_n=21 p50=0.500ms interactive_max=2.900ms max=15.700ms`（2 帧冷挂载 F3=`15.7ms` / F18=`9.5ms` `<= 20.0ms`）
  - `M3`: `steady_n=37 p50=0.300ms interactive_max=1.500ms max=4.100ms`（零超 `8.3ms`）
- **60s 长稳复测（`./scripts/verify-soak-200kb.sh --quick`，234,530 B 密集文档）**：
  - **帧率与内存**：`total=257`（`warmup_end=111`），`steady_non_gc=144` **`p50=1.700 ms`**、**`p95=7.500 ms`**（SLA `<= 8.3 ms` PASS，较修前 `--quick` `8.000 ms` 下降；`max=43.500 ms` 于 frame 194 布局尖峰），GC `warmed=17 stw_p99=1.610 ms`（`<= 15 ms` PASS），`VmRSS` 末 36s `278.02 -> 295.63 MiB` 漂移 **`+6.34%`**（`<= 10%` PASS），`HandleCache=157/256 hits=626 evictions=0`。
  - **Plan B / Tier2 修复后实测口径**：修复 `PR-15.3` 后 `Read` 大纲跳转在预热阶段真实滚动虚拟化 `ui.List`，60s 实机公式总调用从 `382` 增至 **`782`**（`520 / 200 / 42 / 20`；未命中 `150`: `90 / 50 / 7 / 3`）。其中确定性静态语料有效 `Tier2` 维持 **`4.23%` (`below_threshold`)**、实机去重未命中（`uncached`）为 **`4.76%`（`< 5%`）**；按修正后的全调用加权口径（`calls`），因含 `\ce`/`\pu` 章节在 `Read`/`Split` 重复滚动命中，实机总调用 `live_tier2_valid_rate` 为 **`5.51%`**（进入 `> 5%–8%` **`watch_band`** 观察带），仍明显低于 `> 8%` 的 Plan B 触发阈值（`PlanBTriggered(0.08) == false`）。
- **静态与构建门禁（`./scripts/check-gates.sh` 6/6 `exit 0`）**：7 包非竞态/`-race` 全绿；`bin/spanmd=17.79 MiB`、`bin/spanmd.exe=18.59 MiB`、`bin/spanmd-darwin-arm64=16.68 MiB`、`bin/spmdctl=3.30 MiB`（均在 `<= 18/19/17 MiB` 预算内）；`archive/rust-gpui/` 零改动。
