# Pareto 前置筛选：算法审计、研究与性能评估报告（2026-12-23 首二轮，2026-12-24 三至七轮）

> 依据：用户《PhlogoGnosis Pareto Filter 算法审计、研究、优化与完整性能评估》任务书（2026-12-23）
> 与第二轮代码审查意见（修订 commit 见 PR #9）。
> 证据基准：`origin/main` `71be94c34725059fa54514ddade2e14904b59257` + 本 PR 改动。
> 所有性能数据来自本机 WSL2 实测（同条件基准，命令与原始输出见 §7），所有测试状态来自真实执行结果。

## 1. 结论（最终方案）

**采用「紧凑向量（AoS 行主序）+ 增量 Skyline」单一实现**（`selection/pareto.go` 的 `paretoFilter`），非混合方案：

- 每个候选的 Pareto 指标只做一次 O(n·m) map 读取，摊平成归一化 `[]float64`（HigherIsBetter 取负，IEEE-754 取负对有限值精确），后续支配判断在紧凑向量上进行，消除 O(n²m) 次 map 查询与字符串构造。
- **完整且有限**的候选进入增量 Skyline；缺任一指标或任一指标为 NaN/±Inf 的候选不参与支配（两个方向都不行），直接保留。**单个非有限候选不会触发全局 pairwise 降级**（上一轮实现有此问题，本轮已删除）。
- **决策流水线统一有限值边界（round 3）**：聚合只用 fresh 且有限、置信度合法的样本；非有限值与非法置信度在约束中 fail closed、在排序中视为不可用并排在有限值之后、不计入 confidence/gain/weights/runtime health（`5a4287b` 把非法置信度并入同一判据）；详见 §2.6。
- 增量 Skyline 逐点处理，维护当前前沿；被支配点记录**单个 witness**（独立 oracle 验证为真支配者）。
- 复杂度：最坏 O(n²·m)；实际比较成本为 O(m·Σᵢ|Fᵢ|)，其中 Fᵢ 是处理第 i 个候选时参与比较的当前前沿——**最终前沿大小不界定中间过程成本**（中间前沿可能先增大后被后来者清空）。空间 O(n·m)（原实现为 O(n²) `dominatedBy`）。

| 时间复杂度 | 空间复杂度 | 混合算法 | 复用已有排序 | 保留不完整/非有限候选 | 保留全部支配者 |
|---|---|---|---|---|---|
| 最坏 O(n²m)；实际 O(m·Σ|Fᵢ|) | O(nm)（原 O(n²)） | 否（单一实现） | 否（见 §4） | 是 | 否（单 witness，见 §2.5） |

## 2. 源码审计发现的问题与修复

| 文件 | 原问题 | 修复方式 | 验证测试 |
|---|---|---|---|
| `selection/decision.go` (`evaluate`) | **Pareto 专用指标从未进入指标聚合**：指标集只来自 `Constraints`/`RankKeys`/`WeightMetric`，`Pareto.Metrics` 中不在前三者的指标在 `ev.metrics` 缺失 → `dominates()` 恒 false → Pareto 层整体静默失效（基准实证 `excluded=0`） | Pareto-only 指标在 evaluate 中补聚合，但**不折叠进 confidence**、不参与硬约束/排名/MissingMetrics | `TestParetoOnlyMetricsAggregationWithoutConfidenceLeak`、`TestParetoOnlyMetricConfidenceDoesNotForceExploration`、bench sanity |
| `selection/decision.go` (`Decide`) | 排序发生在 Pareto 之前（被支配候选白排一遍） | Pareto 先行、幸存者再排序；`TestParetoOrderingCompatibility` 证明 Ranked/Excluded/Selected/Confidence/MissingMetrics 与旧序完全一致 | 同左 |
| `selection/decision.go` (`Decide`) | `Validate()==nil` 失败时**静默跳过** Pareto | 配置校验移入构造函数；`NewDecisionEngine` 保留原签名并把错误存为 `initErr`，`Decide` 在修改任何状态前返回该错误；`NewDecisionEngineChecked` 直接返回 error（见 §2.4） | `TestNewDecisionEngineInvalidConfigErrors`、`TestParetoConfigValidationExtended` |
| `selection/decision.go` (构造函数) | 保存 `*ParetoConfig` 指针与 Metrics 切片别名，构造后外部可变（竞态面） | 构造时 `clone()` 快照 | `TestParetoConfigSnapshotIsolation` |
| `selection/pareto.go` (`paretoFilter`) | `dominatedBy [][]PathID` 保存每个候选的**全部支配者**：O(n²) 额外空间 + 每支配者一条字符串；n=4096 correlated 实测 1.32 GB/op、8.0M allocs/op | 单 witness + 延迟构造 Excluded；`ExcludedPath.Reasons` 文档明确为"解释列表，不是全部支配者枚举契约"（见 §2.5） | 差分测试（kept/excluded 集合与顺序一致；witness 逐一用独立 oracle 复核） |
| `selection/pareto.go` (`paretoFilter`) | **上一轮**：任一 NaN/Inf 触发全局 pairwise 降级（1 个坏候选让 1024 个好候选失去 Skyline 性能） | 逐候选判断"完整且有限"：非有限候选与缺失候选一样直接保留、不参与支配；删除全局 fallback | `TestParetoNonFiniteMetrics`（12 用例）、`TestParetoNonFiniteDoesNotDegradeSkyline`（1024 有限 + 1 NaN，校验 Skyline 工作量 < n²/4） |
| `selection/pareto.go` (`dominates`) | 历史版本不拒绝 NaN/±Inf（NaN 使比较偶然成立/不成立） | 明确新契约：非有限值一律不建立支配；`dominates` 同步拒绝 | 同上 |
| `selection/pareto.go` (`Validate`) | 不查重复指标、放行带空白的指标名 | 空白名、前后空格、重复名均报错 | `TestParetoConfigValidationExtended` |

**未修改的语义**（差分测试证明）：严格支配定义、缺失指标永不支配/永不被支配、相等向量互不支配、`len(kept)==0 → return items,nil` 兜底、Exploration 不受 Pareto 影响、`ewma-v1` 历史 fixture 未动。

### 2.1 非有限值契约（本轮明确定义）

历史 `dominates()` **没有**拒绝 NaN/±Inf：NaN 与任何数比较 `>`、`<` 都为 false，会因其他维度的严格改进而偶然返回 true（或恰好 false）——旧行为不是可依赖的语义，所以本轮**不声称**与历史完全一致，而是明确新契约：

| 候选类型 | 是否保留 | 是否参与支配判断 |
|---|---|---|
| 所有指标存在且有限 | 正常判断 | 是 |
| 任意指标缺失 | 保留 | 否 |
| 任意指标为 NaN / +Inf / -Inf | 保留 | 否 |

完整有限候选之间仍执行严格 Pareto 支配。非有限候选不能支配完整候选，也不能被完整候选或其他不完整候选支配；它们的存在不影响完整候选的筛选结果。

### 2.2 `Observation.Validate` / 聚合路径审计

- `domain.NewMeasuredObservation()` 接受任意 `float64`（不检查 NaN/Inf）；`Observation.Validate()`（`domain/observation.go:229`）检查 state/value 一致、`MetricZero==0`、Confidence∈[0,1]、时间戳与 provenance，**不检查 NaN/Inf**（round 2 审计时点；2026-12-31 已收紧，见下方更新）。
- `aggregateMetric`/`aggregateValues` 不调用 `Observation.Validate()`；`scoring.Mean`/`Percentile` 对 NaN 会传播 NaN。因此非有限值**可能**出现在任何 RankValue 中，而不只 Pareto 指标。
- 本轮按任务要求**不修改 domain 数值合同**（会影响全部测量 API/适配器/用户），只在 Pareto 边界落实上述契约。`compareRank` 对 NaN 已有确定性行为（NaN 视为不等，返回 1），不在本轮改动范围；此点记录在 §8 剩余风险。

> **2026-12-31 更新**：上述第 1、3 条是 round 2/3 审计时点的状态。集成树
> `fix/pg1230-integrated` 的 `fix(evidence): reject illegal confidence as numeric
> decision evidence`（`5a4287b`）已收紧 domain 合同：`Observation.Validate()` 现拒绝
> value-carrying 状态的非有限 `Value` 与非有限/越界 `Confidence`（非 value 状态的零
> 置信度仍合法），`PassiveSample.Validate()` 拒绝非有限字段；selection 在未逐条调用
> `Validate` 的前提下同步过滤非法置信度并单列约束原因（见 §2.6、§8）。

### 2.3 非有限值不再全局降级（结构验证）

`TestParetoNonFiniteDoesNotDegradeSkyline`：1024 个 correlated 有限候选（前沿 1）+ 1 个 NaN 候选，断言：
- 保留集为 `{f1023, nan}`（1023 个有限候选被支配，NaN 保留）；
- 对同一提取逻辑的 Skyline 比较次数 < n²/4（若退化为 pairwise 则约 n² 次）。
测试使用测试文件内的 `extractValidVectors` + `dominatesVector` 计数，不向生产循环加计数器。

### 2.4 公共 API 兼容性（本轮恢复）

- **恢复** `NewDecisionEngine(policies, cfg) *DecisionEngine` 原签名（源码兼容；仓内旧调用点与外部代码无需修改）。
- **新增** `NewDecisionEngineChecked(policies, cfg) (*DecisionEngine, error)` 作为推荐入口；两者共享 `newDecisionEngine` 初始化逻辑，错误语义一致。
- 旧构造函数遇到非法 Pareto 配置时**不静默禁用**：错误保存在 `DecisionEngine.initErr`，`Decide()` 在状态修改前返回 `selection: invalid pareto configuration: ...`；`Current()`/内部状态不被触碰。
- 生产调用点（`adapters/mihomo/agent.go`、`adapters/xray/agent.go`、`cmd/phlogo-e2e/session.go`、`cmd/phlogognosis-demo/main.go`）改用 `NewDecisionEngineChecked` 并向上传播错误；adapter 测试保留旧 API 调用（编译兼容性验证）。
- 文档：`docs/api.md` 新增 "Selection engine constructor compatibility"；`docs/architecture.md` Pareto 段同步。

### 2.5 单 witness 的公共语义审计

- 原始字段注释：`ExcludedPath records why a candidate did not enter the ranking.`（`selection/decision.go:99`），**没有**承诺列出全部支配者；历史文档（旧 main `docs/architecture/DECISION-ENGINE.md`）原文是 "Dominated paths appear in `Recommendation.Excluded` with a domination reason"（单数），同样未承诺全量枚举。
- 消费方审计：`adapters/generic/session.go:548` 把 `ex.Reasons` 原样存入 `Details["excluded"]`；`cmd/phlogo-e2e/main.go:588` 与 `cmd/phlogognosis-demo/main.go:388` 仅 join/打印；测试只检查 `Reasons[0]` 含 "dominated"。无任何消费方依赖条数或全量支配者。
- 因此保留单 witness 方案，并在代码注释、`docs/api.md`、`docs/architecture.md` 明确说明：`Reasons` 是**非空解释列表**（Pareto 排除时一条已验证 witness；硬约束排除时为失败原因），不是完整支配者集合。差分测试逐个 witness 用独立 oracle 复核其确实支配被排除候选。

### 2.6 Non-finite values in the decision pipeline (round 3)

Round 2 isolated non-finite values at the Pareto filter, but NaN/±Inf could
still enter the rest of the decision pipeline through ordinary metric
aggregation. Round 3 closes the decision boundary without modifying the domain
contract at that time; a later `fix(evidence)` commit (`5a4287b`) also
tightened the domain validators (see item 1).

1. **Domain layer**: `NewMeasuredObservation` still accepts any `float64`; a later
   `fix(evidence)` commit (`5a4287b`) tightened `domain.Observation.Validate()`
   to reject non-finite values under value-carrying states and confidence that
   is non-finite or outside [0,1], and `domain.PassiveSample.Validate()` to
   reject non-finite fields. Raw observations may still carry NaN/±Inf until
   validated; selection does not call `Validate` per observation and is
   responsible for filtering them when consuming measurement values.
2. **Aggregation** (`aggregateMetricDetail`/`aggregateValues`): only fresh,
   finite samples with legal confidence participate in
   Mean/Median/P50/P95/P99/Min/Max and `AggLatest` (which picks the newest
   fresh usable observation). Non-finite and illegal-confidence samples are
   ignored; if no usable aggregate can be formed (all fresh samples invalid, or
   finite inputs overflow during aggregation) the metric stays `Present=false`
   (never zero). `evaluated.invalidMetrics` records the invalid kind internally
   (non-finite value vs illegal confidence) to distinguish it from missing
   data; public `RankValue` fields are unchanged.
3. **Hard constraints** (`ConstraintPresent`/`Min`/`Max`): require a usable
   finite present value with legal confidence; otherwise fail closed with reason
   `invalid non-finite metric: <name>` (or `invalid confidence for metric:
   <name>` for an illegal-confidence sample; `missing metric <name>` for
   genuinely missing data). `Constraint.Validate` rejects non-finite Min/Max
   thresholds; `WorkloadPolicy.Validate` rejects NaN `MinConfidence`.
4. **Ranking** (`compareRank`/`isUsableRankValue`): usable = `Present` &&
   finite. Usable values always sort before missing/non-finite values; two
   unusable values on the same key are equivalent and comparison continues
   with the next key (strict weak ordering verified exhaustively:
   irreflexivity, asymmetry, transitivity, equivalence transitivity, plus
   randomized multi-key sets). `sortEvaluated` keeps the PathID tie-break;
   finite ordering is unchanged.
5. **Confidence** (`metricConfidence`): only fresh finite values with legal
   confidence (finite and within [0,1]) count; since `5a4287b`, a value sample
   whose confidence is non-finite or out of range is not numeric decision
   evidence at all and cannot contribute a value either. A candidate whose rank
   keys are all invalid/non-finite has `presentKeys=0` → confidence 0 → the
   existing cold-start/Exploration path (never a healthy candidate); a NaN
   confidence cannot raise or bypass the gate.
6. **RelativeGain / hysteresis** (`relativeGainLexicographic`): returns
   `(gain, comparable)`; only keys usable on both sides participate, so
   NaN/±Inf never reach `scoring.RelativeGain`. When no usable key differs,
   the current path is retained with `comparable=false` (no switch, pending
   confirmations reset; `SwitchMargin=0` cannot bypass it). `+Inf` produced by
   `RelativeGain` from finite inputs (for example current ≤ 0 in a
   lower-is-better key) keeps its immediate-switch meaning.
7. **Weights** (`assignWeights`): only present finite weight-metric values
   enter the total; invalid entries get weight 0 and cannot pollute other
   candidates; if the finite sum overflows, weights are rescaled by the largest
   valid weight and re-summed (`84d0e5e`), falling back to equal weights only
   when no positive finite weight remains; all emitted weights are finite,
   non-negative and sum to 1.
8. **Runtime health** (`outcome`): reachability/loss-rate lookups and the
   fallback newest-observation evidence only accept fresh finite values with
   legal confidence (`MetricFailed` still counts as a failure regardless of
   confidence legality); NaN/±Inf and illegal confidence never count as a
   success or recovery sample and do not change `FailureThreshold` counts.
9. **Shared boundary**: Pareto and the rest of the decision pipeline use the
   same `isFiniteMetric` predicate and `isLegalConfidence` rule. Non-finite
   candidates are retained and never dominate in Pareto; non-finite metric
   values and illegal-confidence samples are never usable in constraints,
   ranking, confidence, gain, weights or runtime health.

### 2.7 DecisionConfig 阈值校验（round 4）

Round 3 封堵了测量值侧的 NaN/±Inf，但 `DecisionConfig.MinConfidence` /
`SwitchMargin` 本身没有初始化校验，两条绕过路径真实存在：

- `ev.confidence < minConfidence`：`minConfidence=NaN` 时恒 false，低置信候选
  绕过门槛直接进入 eligible（且 round 3 已过滤 NaN confidence，但 NaN gate
  本身仍是洞）。
- `gain < e.cfg.SwitchMargin`：`SwitchMargin=NaN` 时恒 false，不满足切换收益
  的候选落入 dwell/cooldown/confirmation 分支并可触发切换。

修复（`selection/decision.go`）：

- 新增导出方法 `DecisionConfig.Validate()`：`MinConfidence` 与 `SwitchMargin`
  必须有限且在 [0,1]（0 合法并保持原语义：无门槛 / 任意正收益通过）。该区间
  即仓库其他配置面（`config.DecisionConfig.Validate`、mihomo/xray adapter
  config、`WorkloadPolicy.Validate` 的 policy 级来源）已声明的同源合同，不是
  新发明；有限值行为不变——但此前从未被强制的越界有限值（负数、>1）现在同样
  fail closed（它们只会产生"门槛失效/永不切换"类错误行为，从未是被支持的配置）。
- `newDecisionEngine`（两个公共构造函数共享）在校验失败时返回包装错误
  `selection: invalid decision configuration: ...`；`NewDecisionEngineChecked`
  直接返回 (nil, err)，旧 `NewDecisionEngine` 签名不变、错误存 `initErr`，
  `Decide` 在状态修改前返回——两入口错误语义一致。
- 策略级回退（`policy.MinConfidence==0 → cfg.MinConfidence`）无需改动：构造期
  校验保证回退目标自身有效；policy 级值由 `WorkloadPolicy.Validate`（round 3）
  在 `Register` 时兜住。
- 端到端：`config.Config.Validate()` 对 `[0,1]` 的既有检查使用 `<0 || >1` 写法，
  在 round 4 时对 NaN 恒 false（放行），仅靠 selection 构造层兜底。**round 5 已
  在 config 层补 `math.IsNaN` 守卫**（±Inf 本就被 `<0||>1` 排除），现在 config 边界
  与 selection 边界都对该两字段 fail closed——直接构造的 `config.Config`（非仅
  JSON 解码）也能被完整校验。`Config.Validate()` 内做 `<0||>1` 范围检查的 float
  字段仅此两个（其余为 int/int64，不可能为 NaN）。**（本节为 round 4/5 时点
  记录；当时"无其他遗漏"结论不完整——round 7 又发现并闭合了 legacy
  `selection.Policy`（旧 Selector 绝对分数差 gate）与 `config.SelectionConfig`
  两处同类漏洞，最终审计范围以 §8 的 round-7 定稿表为准。）**

测试（`selection/numeric_safety_test.go`，round 4）：
`TestDecisionConfigValidate`（12 项非法 + 4 项合法边界）、
`TestNewDecisionEngineCheckedRejectsNonFiniteThresholds`（7 组 × checked/legacy
双入口 + `initErr` 不改状态断言）、
`TestNaNMinConfidenceCannotBypassGate`（对照：有限 gate 走低置信 Exploration；
NaN gate 构造失败 / Decide 报初始化错误）、
`TestNaNMarginCannotBypassSwitchGate`（NaN margin 拒绝构造；有限 margin 行为不
变）、`TestPolicyFallbackToInvalidConfigRejected`（回退目标必须有效；有限回退
0.3 正常生效）、`TestFiniteConfigBehaviorUnchanged`（margin 0 / gate 0 行为不
变）。

## 3. 论文调研结论（算法比较表，修正版）

| 论文 | 任务 | 复杂度 | 是否适合本仓库 | 主要理由 |
|---|---|---|---|---|
| Kung-Luccio-Preparata 1975 (JACM 22(4):469–476) | 第一层 Maxima（正是本任务） | 固定维 O(n log^{m-2} n)，2/3 维 O(n log n) | 理论参考，未采用 | 无缺失/非有限坐标处理、无支配者归因；n≤10³ 时收益被常数吃掉。原型实测（divide-conquer）在 192 用例中仅 5 次最快，中位比 compact 慢 1.2–1.3× |
| Roy/Islam/Deb 2016 Best Order Sort (GECCO'16) | **完整非支配排序**（所有层） | 预排序 O(nm log n) + 扫描 O(n²m) 最坏 | 否 | 本任务只要第一层；BOS 最坏等于现 O(n²) 还多付排序开销 |
| Markina/Buzdalov 2017 D&C×BOS 混合 (arXiv 1704.04205) | 完整非支配排序 | D&C O(n(log n)^{m-1}) | 否 | 同上：完整排序 vs 单层提取是不同任务；论文自己指出混合收益只在大 N 显现 |
| Ulloa 等 2024 (SoCS'17(1):208–212) | MOSP 内**集合支配检查**（dimension-wise SoA 布局 + SIMD） | 常数因子优化 | 数据布局未采用（见下）；SIMD 未做 | 当前实现是**紧凑的 AoS 行主序**（每个候选的 m 个值连续存放：`vals[p*m:(p+1)*m]`），**不是**论文的 dimension-wise SoA 布局（`byDim[dim][point]`），因此不能声称吸收了其 SoA/SIMD 设计。AoS 已消除 map 查询和分散访问。另做了同算法同数据的 SoA 原型（`paretoFilterSoA`，含 O(n·m) 转置成本）：12 组用例 AoS/SoA 中位比值 0.94–1.06（中位约 1.01），无稳定收益，故不引入生产（§4.2） |
| Eppstein 等 2025 (arXiv 2508.20489 §3, CCCG'25) | 2D Maxima，O(n(1+H(S)))（Range-Partition Entropy） | 输入熵自适应 | 未采用 | 仅 2D。**未计算/测量本仓库数据的 Range-Partition Entropy**，因此不声称"熵高"。可核实的事实：`DecisionEngine` 传给 `paretoFilter` 的是调用方候选顺序（Pareto 现在跑在排序之前），不是 RankKeys 排序后的顺序；benchmark 输入顺序是人工生成。原型 2d-sweep/2d-reuse-sorted 仅在 m=2 的部分用例以 ≤1.5× 微弱胜出（内部排序 O(n log n)），不足以抵消第二套实现与维护成本 |
| van der Hoog 等 2025 (arXiv 2512.06559) | 上述熵界匹配下界（v2 改题 Tight Adaptive Bounds for Convex Hulls） | 理论 | 否（纯理论） | 证明 #5 的界不可再改进；无可移植算法 |
| Karathanasis 等 2025 (ESA, LIPIcs 351.59:1-14) | **支配过滤（dominance-filtering）**：§3 给出通用增量式框架（顺序处理点、维护当前前沿 P、用数据结构加速 P 的支配检查）；§4 提出 ND⁺/QND⁺/TND⁺ 树；§5 给出 PlainNDred/PreND/SymND 等面向 **Pareto union / Minkowski sum** 的专用算法 | 树查询 / O(n²) 等 | 否（不引入 ND-tree） | **论文不只是 Minkowski Sum**：ND-tree 是通用增量 Pareto 前沿维护/支配查询索引（§3），其 union/sum 算法是该框架的应用。但当前项目是一次性对平集求第一层前沿、候选规模 n 典型几十到几千：ND-tree 需要建树/插入/删除/重平衡，论文实验规模是 100k 点级别；我们的实测（§5）显示紧凑向量 Skyline 在 n≤4096 已是 µs–ms 级，建树开销与代码复杂度不划算。因此结论是"当前规模/一次性形态不采用 ND-tree"，而不是"ND-tree 只适合 Minkowski Sum" |
| Gokaj 等 2026 (arXiv 2612.04317, 2026-12-02) | **Pareto Sum**（A+B 的 Minkowski 和取前沿），Sort & Skip 等 | 输出敏感 | 否 | 仓库无路径代价向量组合/Minkowski 需求；不引入 |
| ESA 2026 Imprecise Pareto Fronts (LIPIcs.ESA.2026.106) | 不精确点（区域）模型 | — | 否 | 本仓库缺失指标是"未知"而非"区域内待揭示"；模型不迁移 |

**理论 vs 实测的差异**：KLP/2D 扫描的理论优势在小 n、缺失分流、解释归因需求下被常数开销抵消；实测赢家是"预提取紧凑向量（AoS）+ 增量 skyline"这一工程化组合（同条件 58 用例中位加速 46.8×，最小 5.9×；按维中位：m=2 99.5×、m=4 54.4×、m=8 16.9×、m=16 11.6×）。

## 4. 候选算法实测对比（原型基准，192 用例）

`selection/pareto_candidates_test.go`：n∈{16,64,256,1024} × m∈{2,3,4,8} × 6 分布 × 缺失率{0,0.1}，全部先过 1338 用例差分对拍（与冻结 Oracle `candFilterOriginal`：kept/excluded 的 PathID 集合与顺序一致、reason 均为真支配者）。

| 算法 | 192 用例最快次数 | vs compact 中位数 | 结论 |
|---|---|---|---|
| Original pairwise（Oracle） | 0 | 24.1× 慢 | 基线 |
| Pairwise + early exit | 1 | 8.5× 慢 | 修内存但不修 map 查询 |
| **Compact incremental skyline（AoS）** | **64** | 1× | **采用** |
| SoA incremental skyline（原型，本轮新增） | — | 约 1.01×（12 用例 0.94–1.06） | 无稳定收益；转置成本 + 额外切片；不采用 |
| 2D sort & sweep | 40 | 1.05× 慢 | 仅 m=2 少数用例微弱领先 |
| 2D reuse-sorted | 82 | 0.97× | 快的 82 次几乎全在 m=2；需前置排序校验 |
| Divide & conquer (KLP 风格) | 5 | 1.3× 慢 | 理论好、常数差 |

### 4.1 未采用方案与理由

- **ND⁺-tree**：见 §3 对 ESA 2025 的修正分析（通用索引而非 Minkowski 专用；当前 n 规模与一次性形态不划算）。
- **SIMD/汇编**：Go 无可移植 SIMD 路径，任务不允许 unsafe/平台汇编。
- **SoA 布局**：§4.2 实测无收益。
- **并行化**：Decide 全程持 `e.mu`；n≤4096 单核已 µs–ms 级。

### 4.2 AoS vs SoA 原型实测（同数据同算法）

`BenchmarkParetoAoSvsSoA`，`-benchtime=50ms -count=5`，n∈{256,1024}，m∈{4,8}，dist∈{random,correlated,anti-correlated}。比值为 AoS 中位 / SoA 中位（>1 表示 SoA 更快）：

| 用例 | AoS ns/op | SoA ns/op | 比值 |
|---|---:|---:|---:|
| n256 m4 random | 108.7µs | 108.4µs | 1.00 |
| n256 m4 correlated | 94.9µs | 95.1µs | 1.00 |
| n256 m4 anti-correlated | 242.5µs | 232.4µs | 1.04 |
| n256 m8 random | 304.4µs | 323.6µs | 0.94 |
| n256 m8 correlated | 123.8µs | 118.2µs | 1.05 |
| n256 m8 anti-correlated | 291.8µs | 285.9µs | 1.02 |
| n1024 m4 random | 554.6µs | 525.6µs | 1.06 |
| n1024 m4 correlated | 409.5µs | 424.9µs | 0.96 |
| n1024 m4 anti-correlated | 2567.4µs | 2708.6µs | 0.95 |
| n1024 m8 random | 4296.8µs | 4266.8µs | 1.01 |
| n1024 m8 correlated | 577.9µs | 569.7µs | 1.01 |
| n1024 m8 anti-correlated | 4121.6µs | 3979.2µs | 1.04 |

结论：无稳定收益（中位比值约 1.01），SoA 额外分配转置切片（allocs 更多），不进入生产。

## 5. 性能对比（严格同条件）

环境：WSL2 Ubuntu（6.18.58.1-microsoft-WSL2），go1.26.8 linux/amd64，AMD Ryzen 7 8845HS（16 逻辑核）。基线为冻结的 `paretoFilterOriginal`（逐字拷贝原实现），数据由同一 `paretoBenchSpec`（同 seed、同分布、同缺失率、同方向、同输入顺序、同一 `[]evaluated`）生成；命令 `go test ./selection -run '^$' -bench 'Pareto' -benchmem -count=5`（Decide 用 `-benchtime=100ms`，其余 20ms）。中位数为 5 轮中位；benchstat 对照（`benchstat base.txt opt.txt`）见 §7。

说明：`dominates/op` / `metric-cmp/op` 是 harness 用冻结 Oracle 在同一数据集上统计的**全量成对工作计数**（每侧相同），用于刻画数据集，不代表优化算法实际执行的比较次数（Skyline 实际比较更少且依赖处理顺序）。

### 5.1 `paretoFilter` 单独（同条件，58 用例节选；完整 58 行见原始输出）

| n | m | 分布 | 缺失率 | Original ns/op | Optimized ns/op | 加速比 | Original B/op | Optimized B/op | allocs 变化 | 前沿 |
|---:|---:|---|---:|---:|---:|---:|---:|---:|---|---:|
| 16 | 2 | random | 0 | 153,770 | 9,977 | 15.4× | 16,032 | 10,752 | 104→36 | 3 |
| 64 | 2 | correlated | 0 | 3,342,316 | 23,804 | 140.4× | 347,334 | 45,024 | 2,416→140 | 1 |
| 64 | 4 | correlated | 0 | 1,416,765 | 29,317 | 48.3× | 337,904 | 46,048 | 2,348→140 | 1 |
| 256 | 3 | random | 0 | 10,079,481 | 131,165 | 76.8× | 1,433,456 | 179,216 | 9,708→504 | 12 |
| 256 | 4 | correlated | 0 | 18,638,334 | 152,654 | 122.1× | 5,053,040 | 182,384 | 33,152→524 | 2 |
| 256 | 4 | random | 0 | 10,577,985 | 162,443 | 65.1× | 852,032 | 178,352 | 5,726→452 | 38 |
| 256 | 4 | anti-correlated | 0 | 7,545,411 | 392,285 | 19.2× | 127,504 | 133,504 | 144→88 | 219 |
| 256 | 4 | duplicate | 0 | 5,703,266 | 962,258 | 5.9× | 263,888 | 128,848 | 1,256→77 | 224 |
| 256 | 4 | sorted | 0 | 9,901,319 | 120,983 | 81.8× | 5,309,184 | 182,496 | 34,924→526 | 1 |
| 256 | 4 | random | 10% | 5,135,195 | 113,415 | 45.3× | 393,904 | 152,816 | 2,390→299 | 114 |
| 256 | 4 | random | 50% | 4,463,823 | 72,222 | 61.8× | 114,896 | 120,304 | 28→18 | 252 |
| 256 | 16 | random | 0 | 10,345,327 | 889,512 | 11.6× | 113,216 | 146,224 | 6→11 | 255 |
| 1024 | 4 | correlated | 0 | 219,096,339 | 381,856 | 573.8× | 78,382,960 | 722,437 | 508,002→2,060 | 3 |
| 1024 | 4 | random | 0 | 123,680,150 | 448,188 | 276.0× | 11,142,432 | 713,028 | 73,557→1,892 | 87 |
| 1024 | 4 | anti-correlated | 0 | 97,933,903 | 2,974,307 | 32.9× | 641,152 | 593,408 | 1,988→779 | 643 |
| 1024 | 8 | correlated | 0 | 414,984,823 | 803,999 | 516.2× | 77,173,664 | 753,584 | 498,951→2,031 | 18 |
| 1024 | 8 | anti-correlated | 0 | 98,335,392 | 6,137,217 | 16.0× | 462,400 | 526,048 | 122→84 | 989 |
| 1024 | 4 | partially-sorted | 5%（biz） | 148,587,345 | 533,902 | 278.3× | 36,042,800 | 697,842 | 232,350→1,646 | 210 |

按维中位加速比（全部同条件配对）：m=2 99.5×（16 用例，12.2–405.6×）、m=4 54.4×（24 用例，5.9–573.8×）、m=8 16.9×（16 用例，11.5–516.2×）、m=3 76.8×（1 用例）、m=16 11.6×（1 用例）；全部 58 用例中位 46.8×，最小 5.9×。

### 5.2 完整 `DecisionEngine.Decide()`：公平基线（同流程，仅换 Pareto 算法）

基线通过 `decideWithPareto` 走**完全相同**的 evaluate 聚合（含 Pareto-only 指标）、confidence、排序、hysteresis、TopN 与输出逻辑，只把 Pareto 算法换成冻结的 pairwise Oracle；两侧 `excluded`/`front-size`/`ranked` 完全一致（benchstat 的 excluded 对照全部 `~`）。因此下表是"优化 Pareto 算法"带来的收益，不包含"修复 Pareto 指标聚合 bug"的影响。

| n | m | 分布 | 缺失率 | Original ns/op | Optimized ns/op | 加速比 | Original B/op | Optimized B/op | excluded | 前沿 | allocs 变化 |
|---:|---:|---|---:|---:|---:|---:|---:|---:|---:|---:|---|
| 16 | 4 | random | 0 | 97,753 | 85,622 | 1.1× | 63,203 | 60,468 | 10 | 6 | 374→335 |
| 16 | 4 | anti-correlated | 0 | 90,819 | 82,932 | 1.1× | 56,237 | 56,752 | 0 | 16 | 303→306 |
| 16 | 4 | correlated | 0 | 110,052 | 79,970 | 1.4× | 75,964 | 60,844 | 14 | 2 | 496→343 |
| 64 | 4 | random | 0 | 672,655 | 321,974 | 2.1× | 283,225 | 239,612 | 47 | 17 | 1,715→1,280 |
| 64 | 4 | anti-correlated | 0 | 570,192 | 334,266 | 1.7× | 222,817 | 224,667 | 4 | 60 | 1,189→1,190 |
| 64 | 4 | correlated | 0 | 844,912 | 323,472 | 2.6× | 537,493 | 242,319 | 62 | 2 | 3,533→1,310 |
| 256 | 4 | random | 0 | 6,911,609 | 1,241,929 | 5.6× | 1,687,193 | 967,738 | 229 | 27 | 10,723→5,106 |
| 256 | 4 | anti-correlated | 0 | 5,905,325 | 1,532,140 | 3.9× | 906,788 | 911,654 | 45 | 211 | 4,813→4,736 |
| 256 | 4 | correlated | 0 | 9,579,326 | 1,208,015 | 7.9× | 5,852,408 | 971,105 | 252 | 4 | 37,815→5,152 |
| 256 | 4 | random | 5% | 6,425,293 | 1,321,595 | 4.9× | 1,357,775 | 949,406 | 173 | 91 | 8,300→4,984 |
| 256 | 4 | random | 25% | 3,834,585 | 1,358,906 | 2.8× | 945,316 | 890,525 | 118 | 208 | 5,309→4,772 |
| 256 | 2 | anti-correlated | 0 | 5,582,710 | 1,276,594 | 4.4× | 951,993 | 930,056 | 141 | 115 | 5,094→4,673 |
| 256 | 8 | anti-correlated | 0 | 7,445,048 | 2,145,190 | 3.5× | 1,284,234 | 1,300,666 | 4 | 252 | 6,697→6,698 |
| 256 | 16 | anti-correlated | 0 | 8,545,260 | 3,252,134 | 2.6× | 2,061,767 | 2,094,394 | 0 | 256 | 9,239→9,244 |
| 1024 | 4 | random | 0 | 106,300,483 | 5,383,131 | 19.7× | 14,520,664 | 4,296,491 | 931 | 93 | 90,630→20,344 |
| 1024 | 4 | anti-correlated | 0 | 82,394,258 | 7,988,848 | 10.3× | 4,217,976 | 4,148,668 | 416 | 608 | 20,768→19,313 |
| 1024 | 4 | correlated | 0 | 157,924,275 | 5,166,519 | 30.6× | 82,126,824 | 4,305,860 | 1,015 | 9 | 527,255→20,512 |

（完整 `Decide()` 中聚合/排序/输出等固定成本占比不小，故小 n 的加速比小于单独 filter；n=16 仍 1.1–1.4×。本表为 round-3 数值安全修复后的重测；与 round-2 数值差异在运行方差与 ~3% 守卫成本内。）

### 5.3 聚合 + 排序 + Pareto 组合流水线（同条件）

| n | m | 分布 | Original ns/op | Optimized ns/op | 加速比 | Original B/op | Optimized B/op |
|---:|---:|---|---:|---:|---:|---:|---:|
| 16 | 2 | random | 76,768 | 26,831 | 2.9× | 48,272 | 38,512 |
| 16 | 4 | random | 90,629 | 29,722 | 3.0× | 41,552 | 38,816 |
| 16 | 8 | random | 103,257 | 43,530 | 2.4× | 52,625 | 53,648 |
| 64 | 2 | random | 753,248 | 102,773 | 7.3× | 289,200 | 150,160 |
| 64 | 4 | random | 566,444 | 128,334 | 4.4× | 194,016 | 150,481 |
| 64 | 8 | random | 640,454 | 209,992 | 3.0× | 208,096 | 211,281 |
| 256 | 2 | random | 6,696,371 | 480,598 | 13.9× | 3,010,244 | 591,746 |
| 256 | 4 | random | 6,272,352 | 512,620 | 12.2× | 1,313,876 | 595,444 |
| 256 | 8 | random | 7,371,175 | 975,242 | 7.6× | 839,973 | 837,089 |
| 1024 | 2 | random | 110,361,388 | 1,988,723 | 55.5× | 44,224,992 | 2,354,010 |
| 1024 | 4 | random | 92,843,280 | 2,358,523 | 39.4× | 12,591,024 | 2,369,306 |
| 1024 | 8 | random | 136,857,972 | 5,685,851 | 24.1× | 3,908,592 | 3,398,820 |

### 5.4 大 n（n=4096，m=4，同条件；单独报告测量成本）

`BenchmarkParetoLargeOriginal` / `BenchmarkParetoLargeOptimized` 使用同一 spec（n=4096、m=4、同分布/seed/顺序），`-benchtime=20ms -count=3`；Oracle 每 op 需 1.7–4.0 s（`b.N=1`），因此单独成组、不混入 5 轮矩阵：

| n | m | 分布 | Original ns/op | Optimized ns/op | 加速比 | Original B/op | Optimized B/op | allocs 变化 | 前沿 |
|---:|---:|---|---:|---:|---:|---:|---:|---|---:|
| 4096 | 4 | correlated | 4,010,132,531 | 2,098,597 | 1911× | 1,320,278,176 | 3,161,712 | 8,023,860→8,210 | 2 |
| 4096 | 4 | random | 2,573,975,971 | 2,749,223 | 936× | 171,225,584 | 3,142,336 | 1,091,924→7,864 | 175 |
| 4096 | 4 | anti-correlated | 1,960,836,711 | 20,552,283 | 95× | 4,405,248 | 2,742,032 | 23,616→4,957 | 1628 |

（3 轮单样本，末位波动约 ±15%；加速比按同条件中位计算。）

### 5.5 小规模与缺失率

- 小规模：n=16 m=2 random 15.4×；n=16 m=4 Decide 1.2–1.4×；最小 n=4 单测 1.6µs/3 allocs（上一轮数据，本轮语义改动不影响该路径）。未引入小规模回退。
- 缺失率（n=256 m=4 random）：miss 0 → 162µs、10% → 113µs、50% → 72µs（缺失候选直接保留、不参与支配，工作量下降）；同条件 Original 分别为 10.58ms、5.14ms、4.46ms，加速比 65.1×、45.3×、61.8×。

### 5.6 修复聚合 bug 的影响（非性能对比）

修复前（旧 main 行为）：Pareto-only 指标不聚合 → `excluded=0`、Pareto 层整体失效。修复后同一 `Decide()` 才会真正做支配筛选。这是**功能修复**，不构成优化加速比；其开销（多聚合若干指标）与上面 §5.2 的公平基线无关。

### 5.7 数值安全守卫的性能成本（round 3，修改前后同条件）

基线为 round-2 提交 `095eaa9`（未含数值安全修复），修改后为 round-3；
同一台机器（WSL2 go1.26.8 / Ryzen 7 8845HS）背靠背运行，`-benchtime=50ms
-count=5`，5 轮中位数，benchstat 对照（原始输出见 `docs/evidence/pareto-optimization/`）。
数据分布：`finite`（全部有限）、`nonfinite1/10/50`（1%/10%/50% 样本为
NaN/±Inf）、`allinvalid`（全部非有限）。

`DecisionEngine.Decide()`（n=64，4 指标/候选，含约束+2 RankKey+WeightMetric）：

| 分布 | Before ns/op | After ns/op | 变化 | Before B/op | After B/op | allocs |
|---|---:|---:|---:|---:|---:|---|
| finite | 317,217 | 326,235 | +2.8%（p=0.095，不显著） | 218,423 | 220,791 | 1,226→1,225 |
| nonfinite1 | 312,843 | 325,344 | +4.0% | 218,422 | 221,206 | 1,226→1,232 |
| nonfinite10 | 311,205 | 317,318 | +2.0% | 218,419 | 226,183 | 1,226→1,268 |
| nonfinite50 | 294,282 | 327,935 | +11.4% | 218,427 | 240,066 | 1,226→1,362 |
| allinvalid | 293,686 | 275,992 | −6.0% | 218,428 | 190,249 | 1,226→1,412 |

微基准（同条件，中位数）：

| 函数 / 分布 | Before | After | 变化 |
|---|---:|---:|---:|
| AggregateMetric / finite | 271.1 ns | 263.1 ns | −3.0% |
| AggregateMetric / allinvalid | 282.7 ns | 240.8 ns | −14.8% |
| AggregateMetricLatest / finite | 400.6 ns | 256.4 ns | −36.0%（不再重扫原始 series，直接取最新有限样本） |
| MetricConfidence / finite | 168.9 ns | 169.6 ns | +0.4%（不显著） |
| CompareRank / finite（4096 次直接调用） | 26.86 µs | 44.03 µs | +63.9%（单次比较 6.6→10.8 ns，绝对 +4 ns） |
| CompareRank / allinvalid | 30.62 µs | 104.87 µs | +242% |
| SortEvaluated / finite（64 项，3 keys） | 26.58 µs | 29.22 µs | +9.9% |
| SortEvaluated / nonfinite50 | 17.39 µs | 31.67 µs | +82% |
| AssignWeights / finite | 2.416 µs | 2.400 µs | −0.7%（不显著） |
| RelativeGainLexicographic / finite | 47.1 ns | 48.5 ns | +2.9% |
| RelativeGainLexicographic / nonfinite50 | 47.6 ns | 106.1 ns | +123%（跳过不可用 key 的预期成本） |

说明：`CompareRank` 微基准是 n² 直接调用（4096 次/op），放大了每 key 两个
有限值检查的固定成本；真实 `SortEvaluated`（64 项）为 +9.9%（约 +2.6µs/次），
完整 `Decide()` 有限数据为 +2.8% 且不显著（p=0.095），分配数量持平
（1,226→1,225），B/op +1.1%。正常有限数据的排序/决策行为与性能无明显回退；
非有限占比高时成本略升（预期，需做额外跳过/标记），正确性优先。

## 6. 测试体系与验证结果

- **round 4–7（阈值配置入口逐层闭合）**：见 §2.7 与 §8 审计表。round 4 补
  `DecisionConfig.Validate`；round 5 补 `config.Config.Validate` 对
  `decision.*` 的 NaN 守卫；round 6 补 mihomo/xray adapter `Config.Validate`
  对 `switch_margin` 的 NaN 守卫；round 7 补 legacy `selection.Policy`
  （绝对分数差语义，仅拒非有限）+ `NewSelectorChecked`/`initErr` 与
  `config.SelectionConfig` 有限校验，并完成六个公开数值入口的全仓审计表。
- **当前状态（head `c249d1a`，2026-12-24 实测）**：`selection` 61 Test + 2 Fuzz
  （63 PASS / 0 FAIL）；`config` 9 Test、`adapters/mihomo` 6 Test、
  `adapters/xray` 4 Test，全部 0 FAIL；全仓 `go test ./...` 21 包 ok、
  `go test -race ./...` exit 0、`gofmt -l .` 空、`go vet ./...` PASS。
  Fuzz 重跑 10s：`FuzzParetoFilter` 421,261 execs PASS、`FuzzDecideNonFinite`
  394,194 execs PASS（历轮计数 376K–475K 区间，均为同规模复测）。CI：每个
  head 提交的 `Go verify` 逐提交全绿，最新 run `51512708624`（attempt 2，
  attempt 1 为无关 `domain` 包 fuzz smoke 的 flaky 超时、重跑即绿）。
- **单元/差分**：`selection` 包测试（round 2：非有限值 12 用例、Skyline 结构测试、构造器兼容性 2 组、配置 12 组、快照隔离、语义矩阵 20 用例、缺失 8 用例、1500 轮 property 差分、集成测试、bench harness sanity/fair-config 测试；round 3 新增 `numeric_safety_test.go`：compareRank 严格弱序全组合 + 随机多 key、排序稳定性/有限排序兼容、aggregateMetric 有限聚合/AggLatest/溢出/stale、metricConfidence、outcome、约束 fail-closed、策略阈值校验、relativeGain 10 情形、assignWeights、runtime health 恢复/失败计数、Decide 端到端、全无效→Exploration、400 轮 property、`FuzzDecideNonFinite`）。独立 oracle（`referenceDominates`/`referencePareto`）与生产实现不共享判定代码；有限值/缺失值同时与冻结历史 Oracle 差分（1338 用例候选套件），非有限值按新契约由独立 oracle 验证。
- **Fuzz**：`FuzzParetoFilter -fuzztime=10s`（含 NaN/±Inf 注入）；`FuzzDecideNonFinite -fuzztime=10s`。
- **race**：`go test -race ./...`。
- **gofmt/vet**：`gofmt -l .` 空、`go vet ./...` 通过；`git diff --check` 干净。
- **CI**：新 commit 的 `Go verify`（gofmt+vet+build+tests+race、build-tag tests、windows unit subset、windows/macos compile-only）见 PR #9 检查；CI 链接记录在 `docs/evidence/pareto-optimization/README.md` 与 PR 描述。

（精确的测试计数、fuzz 执行数与 CI 链接见 `docs/evidence/pareto-optimization/README.md` 与 PR 描述。）

## 7. 最终变更

修改文件：

- `selection/pareto.go`：逐候选 complete+finite 分流（删除全局 `nonFinite` 降级与 `paretoFilterPairwise`）；复杂度注释改为 O(n²m) 最坏 / O(m·Σ|Fᵢ|) 实际 / O(nm) 空间；`dominates` 保持非有限值拒绝。
- `selection/decision.go`：恢复 `NewDecisionEngine` 原签名；新增 `NewDecisionEngineChecked` 与 `newDecisionEngine`；`DecisionEngine.initErr`；`Decide` 入口检查 `initErr`；`decideWithPareto` 内部管线（供公平 benchmark 基线复用）；`ExcludedPath.Reasons` 注释明确 witness 契约。
- 生产调用方：`adapters/mihomo/agent.go`、`adapters/xray/agent.go`、`cmd/phlogo-e2e/session.go`、`cmd/phlogognosis-demo/main.go` 使用 `NewDecisionEngineChecked`；adapter 测试保留旧 API 调用验证兼容性。
- `selection/pareto_test.go`：新增非有限值契约矩阵、Skyline 不降级结构测试、构造器兼容性/非法配置 `initErr` 测试、property/fuzz 注入非有限值。
- `selection/pareto_bench_test.go`：`fairParetoSpecs`/`decideFairSpecs`/`aggregateFairSpecs` 同条件矩阵；`BenchmarkParetoOriginalFilter`/`BenchmarkParetoFilter`、`BenchmarkDecideParetoOriginal`/`BenchmarkDecidePareto`、`BenchmarkAggregatePlusParetoPlusSortOriginal`/`BenchmarkAggregatePlusParetoPlusSort` 成对；`BenchmarkParetoLargeOriginal`/`BenchmarkParetoLargeOptimized`；sanity 测试扩展（公平基线等价、Pareto-only 聚合、PathID 唯一、确定性）。
- `selection/pareto_candidates_test.go`：新增 `paretoFilterSoA` 原型 + `BenchmarkParetoAoSvsSoA`；差分套件纳入 SoA。
- **round 3 数值安全**：`selection/decision.go`：`aggregateMetricDetail`（仅 fresh 有限样本参与聚合，`AggLatest` 取最新有限样本，聚合溢出视为 invalid）、`metricConfidence` 有限过滤、`compareRank` 严格弱序（`isUsableRankValue`）、约束 fail-closed（`invalid non-finite metric: <name>` 与 missing 区分、`evaluated.invalidMetrics` 内部标记）、`relativeGainLexicographic` 返回 `(gain, comparable)` 且跳过不可用 key、`assignWeights` 仅用有限权重并保证输出有限非负、`outcome`/`latestUsableObservation` 仅认 fresh 有限观测或 `MetricFailed`、`MissingMetrics` 不把 invalid 当 missing；`selection/policy.go`：Min/Max 阈值拒绝非有限、NaN MinConfidence 拒绝；`selection/pareto.go`：`isFiniteMetric` 改为单次指数位测试（内联热路径）。新增 `selection/numeric_safety_test.go`、`selection/numeric_bench_test.go`。
- **round 5（config 层）**：`config/config.go`：`Config.Validate` 对
  `Decision.MinConfidence`/`Decision.SwitchMargin` 增加 `math.IsNaN` 前置守卫
  （±Inf 由 `<0||>1` 已拒；错误消息不变）；新增 `config/config_test.go` 三个
  直接构造 Config 的边界测试。
- **round 6（adapter 层）**：`adapters/mihomo/config.go`、
  `adapters/xray/config.go`：各自 `Config.Validate` 的 `SwitchMargin` 检查加
  `math.IsNaN` 守卫（两 adapter 无 MinConfidence 字段）；新增
  `adapters/*/config_test.go` 直接构造 Config 调 `Validate()` 的边界测试 +
  `TestValidConfigBaselinePasses`（DefaultConfig 需补业务必填项的设计说明）。
- **round 7（legacy 入口 + 全仓审计）**：`selection/selection.go`：
  `Policy.Validate()`（`MinScore`/`SwitchMargin` 仅拒非有限——绝对分数差语义、
  不强加 [0,1]）、`NewSelectorChecked` + `Selector.initErr`（旧 `NewSelector`
  签名保留、`Decide` 报错先于状态修改）；`config/config.go`：
  `Config.Validate` 增补 `selection.min_score`/`selection.switch_margin` 有限
  校验（该块经全仓 grep 确认为遗留未接线字段，保留不删）；新增
  `selection/selector_numeric_test.go`（4 测试，双构造入口 + initErr 状态检查 +
  NaN gate 绕过对照）。rounds 5–7 每处守卫均做过严格红绿（恒假表达式替换守卫、
  保持编译，测试红于 "NaN accepted"）。
- 文档：`docs/architecture.md`（非有限值/构造器/witness 说明，含 Finite-value boundary）、`docs/api.md`（构造函数兼容 + witness 契约 + Numeric safety in selection + Selector 同模式）、`docs/configuration.md`（两类阈值家族：相对收益 [0,1] vs 绝对分数差 finite-only，六个公开入口清单）、`docs/testing.md`（新测试/基准命令）、`docs/pareto-optimization-report.md`（§2.6、§2.7、§5.7、§8 审计表、§9）、`docs/evidence/pareto-optimization/`（证据来源）。

**API 变化**：`NewDecisionEngine` 恢复原签名（无破坏性变化）；新增 `NewDecisionEngineChecked`。`ExcludedPath.Reasons` 保持 `[]string`，Pareto 排除时单 witness；原始文档从未承诺全量支配者枚举，已在注释与 docs 明确。round 3 未改任何导出类型/签名（`evaluated` 为内部类型，`RankValue` 结构未变）；行为变化仅限非有限数值的处理（见 §2.6）。

## 9. 证据与可复现（Evidence & reproducibility）

完整证据目录：`docs/evidence/pareto-optimization/`（原始 benchstat 输出、
环境、命令、数据生成与种子、CI 链接）。要点：

- **环境**：WSL2 Ubuntu `6.18.58.1-microsoft-standard-WSL2`，`go1.26.8 linux/amd64`，
  CPU `AMD Ryzen 7 8845HS`（16 逻辑核）。round 2/round 3 数据均在本机取得。
- **数据生成**：`selection/pareto_bench_test.go` 的 `fairParetoSpecs` /
  `decideFairSpecs` / `aggregateFairSpecs`（固定 `benchBaseSeed=20261223`，
  `benchSpec` 由 n/m/dist/miss/dirMix/business 哈希出确定性 seed，相同 spec
  对 Original 与 Optimized 生成同一 `[]evaluated`）；`selection/numeric_bench_test.go`
  固定 seed（1..5），5 种非有限分布；`selection/pareto_candidates_test.go`
  的 `candSeed` 固定确定性数据集。
- **命令**：测试/race/fuzz/benchmark 命令见本节下方与
  `docs/evidence/pareto-optimization/README.md`；原始 benchstat 输出文件按
  round 2（filter/decide/aggregate/large）与 round 3（numeric、fair decide）分列。
- **数值**：所有表格数字均来自上述原始输出（5 轮中位数；4096 大 n 为 3 轮
  `benchTime=20ms` 单样本，已标注）；benchstat 差异显著性以 `p` 值标注。

测试/基准命令：

```bash
go test ./selection -count=1
go test -race ./...
go test ./selection -run '^$' -fuzz=FuzzParetoFilter -fuzztime=10s
go test ./selection -run '^$' -bench 'Pareto' -benchmem -count=5
```

## 8. 剩余风险 / 未解决

- （2026-12-31 已闭合）`Observation.Validate()`（domain 合同）原不拒绝 NaN/Inf；集成树 `fix(evidence)`（`5a4287b`）已收紧：value-carrying 状态的 `Value` 必须有限，`Confidence` 必须有限且 ∈ [0,1]（非 value 状态零置信度仍合法），`PassiveSample.Validate()` 同样拒绝非有限字段。selection 仍不逐条调用 `Validate`，在聚合边界以同一判据过滤非有限值与非法置信度（round 3 + `5a4287b`）。非有限值与非法置信度不进入可用的 RankValue/排序/约束/confidence/gain/weights/health。
- `compareRank` 微基准因每 key 增加两次有限值位测试而变慢（单次比较约 6.6→10.8 ns；64 项排序 +9.9%，完整 Decide 有限数据 +2.8% 不显著）；如需进一步压缩可预计算 usability 位图，但当前绝对成本很小、保持实现简单。
- 4096 大 n 的 Original 单样本受 `benchtime` 限制（b.N=1，3 轮）；量级可靠、末位有波动，已标注。
- （round 7 已闭合）决策阈值配置入口的完整审计与闭合。此前几轮补了相对收益阈值（DecisionEngine 家族）的 NaN 守卫，但**遗漏了两处**：(a) 旧版 `selection.Selector` 的绝对分数差阈值 `Policy.MinScore`/`Policy.SwitchMargin`——`best < current + NaN` 恒 false，NaN margin 会绕过切换幅度门槛，`score < NaN` 恒 false 会绕过 `MinScore` 准入地板，而 `NewSelector(policy)` 对公开构造的非法 Policy 毫无校验；(b) 遗留 `config.SelectionConfig` 的 `MinScore`/`SwitchMargin` 完全未校验。round 7 补：`selection.Policy.Validate()`（仅拒绝非有限，**不强加 [0,1]**——它比较的是 `scoring.MultiScore` 绝对分数，语义不同于相对收益）、`NewSelectorChecked` + `Selector.initErr`（旧 `NewSelector` 单返回值签名保留，非法 Policy 由 `Decide` 报错前不触碰 states）、`Config.Validate` 增补 `selection.min_score`/`selection.switch_margin` 有限值校验。

  **阈值语义严格区分**（防误判）：`selection.DecisionConfig.SwitchMargin` / `config.DecisionConfig.SwitchMargin` / 两 adapter `Config.SwitchMargin` = **相对收益**门槛，合同 [0,1]；`selection.Policy.SwitchMargin` / `config.SelectionConfig.SwitchMargin` = 旧 Selector 的**绝对分数差**门槛（`Score.Value` 经 `clamp01` ∈ [0,1]，但 margin 本身是绝对单位、可 >1 或为负，只要求有限），二者不可混用同一 `[0,1]` 范围。

  **全仓 SwitchMargin/MinConfidence 公开入口审计表**（round 7 定稿）：

  | 类型 / 文件 | 字段 | 公开入口 | 独立校验 | NaN 处理 | ±Inf 处理 | 运行路径 |
  |---|---|---|---|---|---|---|
  | `selection.DecisionConfig` | MinConfidence, SwitchMargin | 是 | `Validate`（R4）+ Checked/initErr | 拒绝 | 拒绝（[0,1]） | DecisionEngine 活跃 |
  | `config.DecisionConfig` | MinConfidence, SwitchMargin | 是 | `Config.Validate`（R5） | 拒绝 | 拒绝（[0,1]） | JSON→DecisionEngine |
  | `config.SelectionConfig` | MinScore, SwitchMargin | 是（字段） | `Config.Validate`（R7 补） | 拒绝 | 拒绝 | **遗留**：全仓无读取路径（仅 Confirmations 被 Validate 自检），示例 config 用 `decision.switch_margin`；不删字段保兼容 |
  | `adapters/mihomo.Config` | SwitchMargin | 是 | `Config.Validate`（R6） | 拒绝 | 拒绝（[0,1]） | 相对收益；喂入 DecisionConfig |
  | `adapters/xray.Config` | SwitchMargin | 是 | `Config.Validate`（R6） | 拒绝 | 拒绝（[0,1]） | 相对收益；喂入 DecisionConfig |
  | `selection.WorkloadPolicy` | MinConfidence | 是 | `Validate`（R3） | 拒绝 | 拒绝（[0,1]） | Register 时校验 |
  | `selection.Policy`（legacy Selector） | MinScore, SwitchMargin | 是 | `Validate`（R7 补）+ Checked/initErr | 拒绝 | 拒绝 | 绝对分数差；NewSelector 调用方现为测试 |

  审计方法：全仓 grep `SwitchMargin`/`MinConfidence` 的声明/赋值/比较/校验点，逐一核对 `Config.Validate` 之外的构造与消费入口（不以"下游兜底"充作上游公开 API 已完成校验）。结论：六个公开入口的相对/绝对阈值现各自就地 fail-closed；`config.SelectionConfig` 确认为遗留未接线字段，按任务要求不删除、仅记录状态并补校验防御。
- 2D 熵自适应算法未实现（需要实际测量 Range-Partition Entropy 才有依据）；2D 原型保留在 `pareto_candidates_test.go`。
- `docs/compliance/`（旧 untracked 审计证据）按指示未纳入 PR。
