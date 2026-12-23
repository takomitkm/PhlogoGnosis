# Pareto 前置筛选：算法审计、研究与性能评估报告（2026-12-23）

> 依据：用户《PhlogoGnosis Pareto Filter 算法审计、研究、优化与完整性能评估》任务书（2026-12-23）。
> 证据基准：`origin/main` `71be94c34725059fa54514ddade2e14904b59257` + 本 PR 改动。
> 所有性能数据来自本机 WSL2 实测（命令与原始输出见 §6），所有测试状态来自真实执行结果。

## 1. 结论（最终方案）

**采用「紧凑向量 + 增量 Skyline（含缺失分流）」单一实现**（`selection/pareto.go` 的 `paretoFilter`），非混合方案：

- 每个候选的 Pareto 指标只做一次 O(n·m) map 读取，摊平成归一化 `[]float64`（HigherIsBetter 取负，IEEE-754 取负精确、无溢出），后续支配判断全部在紧凑向量上进行，消灭 O(n²m) 次 map 查询与字符串构造。
- 完整/缺失候选分流：缺任一 Pareto 指标的候选不参与支配（与原语义一致：双向都无法建立支配），直接保留。
- 增量 Skyline 逐点处理，维护当前前沿；被支配点记录**单个 witness**（证明其为支配者的一个真实前沿成员）。
- 非有限值（NaN/±Inf）回退到精确 pairwise 路径（严格支配在 NaN 下不传递，skline witness 可能失效）；`dominates()` 同样补上了非有限值拒绝。
- 复杂度：时间最坏 O(n²·m)（anti-correlated 大前沿时），平均接近 O(n·k·m)（k=前沿大小）；空间 O(n·m)（替代原来的 O(n²) `dominatedBy`）。

| 时间复杂度 | 空间复杂度 | 混合算法 | 复用已有排序 | 保留不完整候选 | 保留全部支配者 |
|---|---|---|---|---|---|
| 最坏 O(n²m)，平均 ~O(nkm) | O(nm)（原 O(n²)） | 否（单一实现） | 否（见 §4.5） | 是（语义保持） | 否（单 witness，兼容性变化见 §5） |

## 2. 源码审计发现的问题与修复

| 文件 | 原问题 | 修复方式 | 验证测试 |
|---|---|---|---|
| `selection/decision.go` (`evaluate`) | **Pareto 专用指标从未进入指标聚合**：指标集只来自 `Constraints`/`RankKeys`/`WeightMetric`，`Pareto.Metrics` 中不在前三者的指标在 `ev.metrics` 缺失 → `dominates()` 恒 false → Pareto 层整体静默失效（审计确认，基准 `excluded=0` 而 front-size>0 实证） | Pareto-only 指标在 evaluate 中补聚合，但**不折叠进 confidence**、不参与硬约束/排名/MissingMetrics | `TestParetoOnlyMetricsAggregationWithoutConfidenceLeak`、`TestParetoOnlyMetricConfidenceDoesNotForceExploration`、bench harness sanity |
| `selection/decision.go` (`Decide`) | 排序发生在 Pareto 之前（`sortEvaluated` → `paretoFilter`），被支配候选白排一遍 | Pareto 先行、对幸存者排序；`TestParetoOrderingCompatibility` 证明 Ranked/Excluded/Selected/Confidence/MissingMetrics 与旧序完全一致 | 同左 |
| `selection/decision.go` (`Decide`) | `e.cfg.Pareto.Validate() == nil` 失败时**静默跳过** Pareto | 配置验证移到 `NewDecisionEngine`（返回 error）；`paretoSpec` 在构造时预计算方向符号 | `TestParetoConfigValidationExtended`（含空白名、前后空格、重复指标、非法方向、构造后修改原配置） |
| `selection/decision.go` (`NewDecisionEngine`) | 保存 `*ParetoConfig` 指针与 Metrics 切片别名，构造后外部可变（数据竞争面） | 构造时 `clone()` 快照 | `TestParetoConfigSnapshotIsolation` |
| `selection/pareto.go` (`paretoFilter`) | `dominatedBy [][]PathID` 保存**每个候选的全部支配者**：O(n²) 额外空间 + 每个支配者一个字符串；n=4096 correlated 实测 1.32 GB/op、8.0M allocs/op | 单 witness + 延迟构造 Excluded；保留 `Reasons` 非空且可验证为真支配者 | 差分测试（kept/excluded 集合与顺序完全一致；witness 逐一用独立 oracle 复核） |
| `selection/pareto.go` (`dominates`) | NaN/±Inf 不被拒绝：NaN 让支配偶然成立或不成立的路径不可解释 | 非有限值一律不建立支配（pairwise 与紧凑路径一致） | `TestParetoNonFiniteMetrics` |
| `selection/pareto.go` (`Validate`) | 不查重复指标、放行带空白的指标名 | 空白名、前后空格、重复名均报错 | `TestParetoConfigValidationExtended` |

**未修改的语义**（全部由差分测试证明）：严格支配定义、缺失指标永不支配/永不被支配、相等向量互不支配、`len(kept)==0 → return items,nil` 兜底（数学上在有限值下不可达，但保留）、Exploration 不受 Pareto 影响、`ewma-v1` golden 未动。

## 3. 论文调研结论（算法比较表）

对每篇论文阅读了算法描述/复杂度/实验部分（一手或全文 HTML；KLP/BOS 的复杂度经 Markina&Buzdalov 全文交叉验证）：

| 论文 | 任务 | 复杂度 | 是否适合本仓库 | 主要理由 |
|---|---|---|---|---|
| Kung-Luccio-Preparata 1975 (JACM 22(4):469–476) | 第一层 Maxima（正是本任务） | 固定维 O(n log^{m-2} n)，2/3 维 O(n log n) | 理论参考，未采用 | 无缺失坐标处理、无支配者归因；n≤10³ 时收益被常数吃掉；分治+递归内存复杂度高。原型实测（divide-conquer）在全部 192 个用例中仅 5 次最快，中位数比 compact 慢 1.2–1.3× |
| Roy/Islam/Deb 2016 Best Order Sort (GECCO'16) | **完整非支配排序**（所有层） | 预排序 O(nm log n) + 扫描 O(n²m) 最坏 | 否 | 本任务只要第一层；BOS 最坏等于现 O(n²) 还多付排序开销 |
| Markina/Buzdalov 2017 D&C×BOS 混合 (arXiv 1704.04205) | 完整非支配排序 | D&C O(n(log n)^{m-1}) | 否 | 同上：完整排序 vs 单层提取是不同任务；论文自己指出混合收益只在大 N 显现 |
| Ulloa 等 2024 (SoCS'17(1):208–212) | MOSP 内**集合支配检查**（SoA 布局 + SIMD） | 常数因子优化 | 思路已吸收（SoA/紧凑布局），SIMD 未做 | 紧凑 `[]float64` 布局正是其 dimension-wise 思想的普通 Go 版；Go 无可移植 SIMD（无 unsafe/汇编约束），先测普通实现——compact 已把支配判断摊到连续内存，CPU profiling 未显示比较占主导（n≤4096 时 map/分配开销先饱和） |
| Eppstein 等 2025 (arXiv 2508.20489 §3, CCCG'25) | 2D Maxima，O(n(1+H(S))) | 输入熵自适应 | 未采用 | 仅 2D；本仓库指标维 2–16 且测量输出无序（H 高）；原型 2d-sweep/2d-reuse-sorted 仅在 m=2 的部分用例以 ≤1.5× 微弱胜出，不抵两套实现的维护成本 |
| van der Hoog 等 2025 (arXiv 2512.06559) | 上面的**下界证明**（v2 改题 Tight Adaptive Bounds for Convex Hulls） | 理论 | 否（纯理论） | 证明 #5 的界不可再改进；无可移植算法 |
| Karathanasis 等 2025 (ESA, LIPIcs 351.59:1-14) | 两个 Pareto 集的 **Union/Minkowski Sum** 支配过滤（ND⁺/QND⁺/TND⁺ 树、PlainNDred/PreND/SymND） | 树查询 | 否 | 问题形状不同：本仓库是一次性平集筛选，不是增量合并两个已 Pareto 集；PlainNDred 的 O(n²) 最坏等于朴素法还要付建树；n=100k 才是其实验规模 |
| Gokaj 等 2026 (arXiv 2612.04317, 2026-12-02) | **Pareto Sum**（A+B 的 Minkowski 和取前沿），Sort & Skip 等 | 输出敏感 | 否 | 仓库无路径代价向量组合/Minkowski 需求；不得为引用新论文而引入 |
| ESA 2026 Imprecise Pareto Fronts (LIPIcs.ESA.2026.106) | 不精确点（区域）模型 | — | 否 | 本仓库缺失指标是"未知"，不是"区域内待揭示"；模型不迁移 |

**理论 vs 实测的差异**：KLP/2D 扫描的理论优势在小 n、缺失分流、解释归因需求下全部被常数开销抵消；实测赢家是"预提取紧凑向量 + 增量 skyline"这一最朴素的工程化组合（每维度 48 用例中位加速 18.8–26.2×，最少 2.4×）。

## 4. 候选算法实测对比（原型基准，192 用例）

`selection/pareto_candidates_test.go`：n∈{16,64,256,1024} × m∈{2,3,4,8} × 6 分布 × 缺失率{0,0.1}，全部先过 1338 用例差分对拍（与冻结 Oracle `candFilterOriginal`：kept/excluded 的 PathID 集合与顺序一致、reason 均为真支配者）。

| 算法 | 192 用例最快次数 | vs compact 中位数 | 结论 |
|---|---|---|---|
| Original pairwise（Oracle） | 0 | 24.1× 慢 | 基线 |
| Pairwise + early exit | 1 | 8.5× 慢 | 修内存但不修 map 查询 |
| **Compact incremental skyline** | **64** | 1× | **采用** |
| 2D sort & sweep | 40 | 1.05× 慢 | 仅 m=2 少数用例微弱领先 |
| 2D reuse-sorted | 82 | 0.97× | 快的 82 次几乎全在 m=2；省不掉独立实现与前置校验 |
| Divide & conquer (KLP 风格) | 5 | 1.3× 慢 | 理论好、常数差 |

未进入原型实现的方案与理由：ND⁺-tree（建树+rebalance 在 n≤4096 不回本，且问题形状不符）；SIMD/汇编（Go 无可移植路径，不允许 unsafe）；并行化（Decide 全程持 `e.mu`，且 n≤4096 单核已 µs–ms 级）。

## 5. 性能对比（优化前 → 优化后，生产代码）

环境：WSL2 Ubuntu (6.18.58.1-microsoft-standard-WSL2)，go1.26.8 linux/amd64，AMD Ryzen 7 8845HS 16 逻辑核；命令 `go test ./selection -run '^$' -bench ... -benchmem`；基线为冻结的 `paretoFilterOriginal`（逐字拷贝原实现），数据取 3–5 轮中位数。

### 5.1 `paretoFilter` 单独（中位加速 18.8–26.2× 每维）

| n | m | 分布 | Original ns/op | Optimized ns/op | 加速比 | Original B/op | Optimized B/op | allocs 变化 |
|---:|---:|---|---:|---:|---:|---:|---:|---|
| 16 | 2 | random | 23,840 | 5,322 | 4.5× | 17,264 | 10,656 | 117→35 |
| 64 | 2 | sorted | 489,000 | 20,354 | 24.0× | 320,771 | 45,536 | 2,466→153 |
| 256 | 3 | correlated | 8,529,951 | 102,729 | 83.0× | 4,610,944 | 187,043 | 33,599→540 |
| 256 | 4 | partially-sorted | 10,362,326 | 83,257 | 124.5× | 3,553,600 | 181,520 | 23,315→509 |
| 256 | 4 | correlated | 13,612,520 | 87,214 | 156.1× | 5,053,040 | 182,416 | 33,152→525 |
| 256 | 4 | duplicate | 5,569,405 | 226,404 | 24.6× | 263,888 | 128,880 | 1,256→78 |
| 256 | 4 | anti-correlated（大前沿） | 5,572,883 | 239,704 | 23.2× | 127,504 | 133,536 | 144→89 |
| 1024 | 4 | correlated | 147,028,674 | 321,089 | 457.9× | 70,362,912 | 818,688 | 508,815→2,088 |
| 1024 | 4 | anti-correlated | 77,834,827 | 2,549,000 | 30.5× | 634,000 | 701,056 | 2,099→831 |
| 1024 | 8 | correlated | 192,823,788 | 709,850 | 271.6× | 69,130,960 | 947,388 | 498,781→2,040 |
| 4096 | 8 | anti-correlated | 2,137,985,235² | 208,273,074³ | ~10.3×²³ | 4,405,248 | 2,180,448 | 23,616→776³ |
| 4096 | 2 | random | 3,068,028,474⁴ | 3,518,090⁴ | ~872×⁴ | 171,225,584 | 3,095,079 | 1,091,924→8,191⁴ |
| 4096 | 16 | correlated | —⁵ | 5,191,371⁵ | — | — | 3,544,416 | 8,021⁵ |

² 基线行取 `n4096_m4_anti-correlated`（冻结基线矩阵在 n=4096 的 m 扫描为 m=4）；优化版生产矩阵在 n=4096 的分布扫描为 m=8 anti-correlated。同分布、优化版维度更高（前沿更大，是优化版的最坏档），加速比按同分布保守估计。
³ 优化行取 `n4096_m8_anti-correlated`（3 轮：211.3M / 208.3M / 176.1M ns/op，中位 208.3M，末位波动约 ±17%）。
⁴ 基线行取 `n4096_m4_random`，优化行取 `n4096_m2_random`（生产矩阵 n 扫描的 m=2 档）；维度不同，数值对比为同分布跨维度参考，非严格同条件。
⁵ 生产基准矩阵在 n=4096 的分布扫描为 m=16（correlated/anti-correlated/chain），冻结基线的 n=4096 行只有 m=4，无 m=16 同条件基线，故仅报优化版绝对值与 allocs；该规模的同维匹配对拍由 §4 候选原型矩阵的 n=1024 档覆盖。

其余行取 3–5 轮中位数；4096 行受 `benchtime` 限制为 1–4 iterations，量级可靠、末位数字有波动。完整原始输出命令见 §7。

### 5.2 完整 `DecisionEngine.Decide()`（Pareto 修复前后）

修复后 Pareto-only 指标真正参与支配（`excluded` 从 0 变为正确值），开销增加来自新增的指标聚合（这是把"从未生效的层"修成"生效的层"，不是回归）：

| n | m | 分布 | 修复前 ns/op（excluded=0，层失效） | 修复后 ns/op（excluded 正确） | B/op 变化 |
|---:|---:|---|---:|---:|---|
| 16 | 4 | random | 100,170 | 74,733 | 55,036→60,136 |
| 64 | 4 | random | 543,564 | 322,265 | 215,594→237,208 |
| 256 | 4 | random | 4,480,376 | 1,243,454 | 863,438→957,392 |
| 1024 | 4 | random | 73,054,183 | 5,302,479 | 3,906,248→4,278,466 |
| 256 | 4 | random miss25% | 3,181,408 | 1,467,932 | 847,472→888,354 |

（修复前 n≥256 的 Decide 变慢主因是旧 Pareto 的 O(n²) `dominatedBy`；修复后反而更快，因为旧实现在 correlated/sorted 数据上分配数百万个中间对象——见 §5.1 的 allocs 列。）

### 5.3 聚合+排序+Pareto 组合流水线

| n | m | Original ns/op | Optimized ns/op | 备注 |
|---:|---:|---:|---:|---|
| 16 | 2 | 38,500 | 28,979 | 组合流水线基准（AggregatePlusParetoPlusSort，3–5 轮中位） |
| 64 | 2 | 150,100 | 115,490 | |
| 256 | 2 | 591,700 | 554,098 | |
| 1024 | 2 | 118,022,701（原型矩阵 original 行） | 490,122 | 生产矩阵与冻结基线在该档无 m=2 行，Original 值取候选原型矩阵同规格用例 |

### 5.4 小规模（真实使用最可能落点）

n=4: 1,584 ns/op（3 allocs）；n=16 m=8 anti-correlated: 6,366–7,095 ns/op（6 allocs）vs 原实现 15,430 ns/op（2 allocs，但 O(n²) 时间）。最小 n 下优化版仍 2–9× 更快，未引入小规模回退。

### 5.5 缺失率影响

miss=50% 时（random n256 m4）：5.69 万 ns/op、120K B/op、19 allocs（缺失候选直接保留、不参与支配），比 miss=0 的 9.8 万 ns/op 更快——分流正确且顺手。

## 6. 测试体系与验证结果

- **新增/重写测试**：`selection/pareto_test.go`（语义矩阵 20 用例 + 缺失 8 用例 + 非有限值 + 配置 12 组 + 快照隔离 + 1500 轮 property 差分 + `FuzzParetoFilter`）；`selection/pareto_integration_test.go`（Pareto-only 聚合/置信度隔离/排序兼容/滞回 failover/探索不受影响/不完整候选保留）；`selection/pareto_candidates_test.go`（6 算法 × 1338 差分用例 + 原型基准）；`selection/pareto_bench_test.go`（冻结 Oracle + 全矩阵基准 + harness 自检）。独立 oracle（`referenceDominates`/`referencePareto`）与生产实现不共享判定代码。
- **单元测试**：selection 包 29 个 Test 全部 PASS（`go test ./selection -count=1 -v`：29 PASS / 0 FAIL）。
- **差分测试**：property 1500 轮（1–16 维、随机方向/缺失/重复/乱序）+ 候选原型 1338 用例，全部与 oracle 一致。
- **Fuzz**：`FuzzParetoFilter -fuzztime=10s` 396,087 execs、0 失败（seed 语料 3 条 + 基线覆盖通过）。
- **race**：`go test -race ./...` 全仓 PASS（exit 0）；`go test -race ./selection` 单独 PASS。
- **gofmt/vet**：`gofmt -l .` 空、`go vet ./...` 通过；`git diff --check` 干净。
- 全仓 `go test ./...` 22 包 ok、0 FAIL。

## 7. 最终变更

修改文件（`git diff --stat` 摘要）：

- `selection/pareto.go`（+214 行改动）：重写为紧凑向量 + 增量 skyline；`paretoSpec`/`preparePareto`/`clone`；NaN/Inf 拒绝；配置校验加强；保留 `dominates()` 原签名（+非有限值拒绝）。
- `selection/decision.go`：`NewDecisionEngine` 返回 `(*DecisionEngine, error)` 并克隆 Pareto 配置；`Decide` 中 Pareto 移到排序前、用预验证的 `e.pareto`；`evaluate` 聚合 Pareto-only 指标（不进 confidence）。
- 调用方适配构造函数签名：`adapters/mihomo/agent.go`、`adapters/xray/agent.go`、`cmd/phlogo-e2e/session.go`、`cmd/phlogognosis-demo/main.go`、各 adapter 测试（错误向上传播，无静默吞掉）。
- `selection/decision_test.go`：helper 适配新签名（`engineWithNow`/`engineWithNowT`）。
- 新增测试/基准文件：`selection/pareto_test.go`（重写扩展）、`selection/pareto_integration_test.go`、`selection/pareto_candidates_test.go`、`selection/pareto_bench_test.go`。
- 文档：`docs/architecture.md`（Pareto 边界段）、`docs/testing.md`（Pareto 测试说明）、本报告 `docs/pareto-optimization-report.md`。

**API 变化**：`NewDecisionEngine` 签名增加 error 返回（唯一破坏性变化；所有仓内调用方已适配；nil/禁用 Pareto 的行为逐位不变）。`ExcludedPath.Reasons` 从"每个支配者一条"变为"单个 witness 一条"——已审计全部消费方（`adapters/generic/session.go` 存 map、`cmd/phlogo-e2e` join、demo join、测试只查前缀），无消费方依赖条数。

测试命令：

```bash
go test ./selection -count=1            # 单元 + 差分 + 集成
go test -race ./...                     # 并发
go test ./selection -run '^$' -fuzz=FuzzParetoFilter -fuzztime=10s
go test ./selection -run '^$' -bench 'Pareto' -benchmem -benchtime=20ms
```

## 8. 未解决的问题

- `BenchmarkDecidePareto` 在 n≥256 的原始（修复前）数据为单样本（1 iteration），修复后为多轮中位；4096 行为 1–4 iterations，末位波动已在表中标注。
- Windows/macOS 原生未测（本机无 Go 工具链；与仓库现状一致，最终验证走 GitHub Actions `go-verify.yml`，本次改动未推送）。
- 是否把 2D 复用排序路径（m=2 少数用例 ≤1.5×）作为第二实现引入：按"不为极端形状增加所有普通请求的维护成本"原则**不引入**；若未来 Pareto 固定两指标且候选上千，可从 `pareto_candidates_test.go` 原型直接晋级。
