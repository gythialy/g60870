# 性能基线（编解码热路径）

> **状态：** F12.1 的已提交基线，用作 F12.3 回归门禁的参照。重跑 §1 中的命令，
> 并在与代码相同的变更里更新本文件，这样评审时就能在引发变化的改动旁边看到
> 对应的差值。

范围：IEC 104 编解码热路径 —— `iec` 中的 ASDU 编码与解码，以及 `apci` 中的 APCI
帧编码与解析。预算来自 [`architecture.md`](./architecture.md) §15；关于解码内存
分配的未决问题记录在 §5.5，门禁的措辞记录在
[`feature-breakdown.md`](../product/feature-breakdown.md) 的 F12.1 中。

FT1.2 编解码、按类型划分的编码矩阵、抓包旁路，以及 F12.2 的端到端数字**不**在
本文件中；它们有自己的基线。

---

## 1. 这些数字是如何产生的

```sh
go test ./iec/ ./apci/ -run XXX -bench . -benchmem -count=3
```

下面的数值是该基准测试**三次运行的中间值**；B/op 与 allocs/op 在各次运行之间
完全一致。`-run XXX` 把测试排除在测量之外，`-benchmem` 报告内存分配，
`-count=3` 抑制调度器噪声。

| 项目 | 值 |
| --- | --- |
| Go 版本 | `go1.27.4 darwin/arm64`（`go.mod` 中的 `go` 指令：1.26） |
| CPU | Apple M5 Pro，`GOMAXPROCS` 18 |
| 库依赖 | 仅标准库 |

测量规则：

- 主循环是 `for b.Loop()`，因此初始化被排除在外，循环体也不会被优化掉；每个
  基准测试都调用 `b.ReportAllocs()`。
- `AppendTo` 与 `DecodeInto` 系列复用循环之前就已分配好的缓冲区 —— 这正是会话
  在写入和读入自己的帧缓冲区时所走的路径。
- 便利系列（`Encode`、`Decode`，以及 APCI 的 `Encode`）让结果逃逸，因为保留字节
  的调用方确实要付这个代价。丢弃结果的基准测试会让编译器把结果分配到栈上，
  从而报告一个没人真正付出的成本。
- `127` 这两个用例是协议的对象上限（`maxObjects`）。在 3 字节信息对象地址的
  情形下，这样的 ASDU 是 514 字节，超过 APCI I 帧能承载的 249 字节 ASDU，所以
  这两行测量的是编解码器在对象上限处的表现，而不是现实中的帧。`127-sq` 用例
  （136 字节）是现实的。
- ASDU 形态：`M_SP_NA_1`，传送原因 `spontaneous`，公共地址 1，头部 2/2/3
  （`iec.IEC104Fields`）。I 帧载荷：64 字节。

## 2. `iec` —— ASDU 编码与解码

```text
BenchmarkAppendTo/single-18     18.70 ns/op    24 B/op     1 allocs/op
BenchmarkAppendTo/127-sq-18    483.4  ns/op    24 B/op     1 allocs/op
BenchmarkAppendTo/127-18       582.4  ns/op    24 B/op     1 allocs/op
BenchmarkEncode/single-18       60.29 ns/op   280 B/op     2 allocs/op
BenchmarkEncode/127-sq-18      512.1  ns/op   280 B/op     2 allocs/op
BenchmarkEncode/127-18         670.0  ns/op  1688 B/op     4 allocs/op
BenchmarkDecodeInto/single-18   29.70 ns/op    72 B/op     2 allocs/op
BenchmarkDecodeInto/127-sq-18   1135  ns/op  3096 B/op   128 allocs/op
BenchmarkDecodeInto/127-18      1387  ns/op  3096 B/op   128 allocs/op
BenchmarkDecode/single-18       32.62 ns/op    88 B/op     3 allocs/op
BenchmarkDecode/127-sq-18       1289  ns/op  5144 B/op   129 allocs/op
BenchmarkDecode/127-18          1525  ns/op  5144 B/op   129 allocs/op
```

| 基准测试 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `AppendTo/single` | 18.70 | 24 | 1 |
| `AppendTo/127-sq` | 483.4 | 24 | 1 |
| `AppendTo/127` | 582.4 | 24 | 1 |
| `Encode/single` | 60.29 | 280 | 2 |
| `Encode/127-sq` | 512.1 | 280 | 2 |
| `Encode/127` | 670.0 | 1688 | 4 |
| `DecodeInto/single` | 29.70 | 72 | 2 |
| `DecodeInto/127-sq` | 1135 | 3096 | 128 |
| `DecodeInto/127` | 1387 | 3096 | 128 |
| `Decode/single` | 32.62 | 88 | 3 |
| `Decode/127-sq` | 1289 | 5144 | 129 |
| `Decode/127` | 1525 | 5144 | 129 |

## 3. `apci` —— 帧解析与编码

```text
BenchmarkParse/I-18         3.466 ns/op     0 B/op   0 allocs/op
BenchmarkParse/S-18         3.224 ns/op     0 B/op   0 allocs/op
BenchmarkParse/U-18         3.200 ns/op     0 B/op   0 allocs/op
BenchmarkAppendTo/I-18      4.159 ns/op     0 B/op   0 allocs/op
BenchmarkAppendTo/S-18      2.439 ns/op     0 B/op   0 allocs/op
BenchmarkAppendTo/U-18      2.521 ns/op     0 B/op   0 allocs/op
BenchmarkEncode/I-18       78.03  ns/op   256 B/op   1 allocs/op
BenchmarkEncode/S-18       74.86  ns/op   256 B/op   1 allocs/op
BenchmarkEncode/U-18       78.08  ns/op   256 B/op   1 allocs/op
```

| 基准测试 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `Parse/I` | 3.466 | 0 | 0 |
| `Parse/S` | 3.224 | 0 | 0 |
| `Parse/U` | 3.200 | 0 | 0 |
| `AppendTo/I` | 4.159 | 0 | 0 |
| `AppendTo/S` | 2.439 | 0 | 0 |
| `AppendTo/U` | 2.521 | 0 | 0 |
| `Encode/I` | 78.03 | 256 | 1 |
| `Encode/S` | 74.86 | 256 | 1 |
| `Encode/U` | 78.08 | 256 | 1 |

便利的 `Encode` 成本约为复用缓冲区的 `AppendTo` 的 18 倍，其中几乎全部来自
`Frame.Encode` 分配的 255 字节帧缓冲区（`make([]byte, 0, 2+MaxLen)`，向上取整到
256 字节的尺寸等级）。在链路写入器内部，真正运行的是 `AppendTo` 这条路径。

## 4. 门禁

目标值取自 F12.1（按 `architecture.md` §5.5 的解释），以及本基线的状态：

| 路径 | 门禁 | 实测 | 状态 |
| --- | --- | --- | --- |
| ASDU 编码，使用调用方缓冲区的 `AppendTo` | 0 次分配 | 1 次分配，24 B | **不通过** |
| ASDU 解码，使用复用对象缓冲区的 `DecodeInto` | 0 次分配 | 2 + n 次分配（每个对象 48 B + 24 B） | **不通过** |
| ASDU 解码，便利的 `Decode` | ≤ 1 次分配 | 单个对象 3 次分配（n 个对象为 2 + n 次） | **按字面不通过**，符合“每个信息对象一个装箱对象”的解读 |
| APCI 帧解析，`Parse` | 0 次分配 | 0 次分配 | 通过 |
| APCI 帧编码，`AppendTo` | 0 次分配 | 0 次分配 | 通过 |
| 单对象编码预算（§15） | ≤ 500 ns | 18.70 ns | 通过 |
| 帧编解码预算（§15） | ≤ 200 ns | 3.2–4.2 ns | 通过 |

门禁目前没有达成，所以还无法强制执行 —— 把它记录在这里，是为了让回归门禁有
一个参照点，并让差距可见，而不是靠假设。

### 4.1 这些分配来自哪里

用 `go tool pprof -sample_index=alloc_space` 对 `-bench BenchmarkAppendTo/single`
与 `-bench BenchmarkDecodeInto/single` 测量：

| 分配点 | 字节 | 原因 |
| --- | ---: | --- |
| `iec.NewEncoder` | 24 | `encodeValue` 的 `*Encoder` 逃逸：注册表调用 `c.Encode(e, o)`（`asdu.go`）使该参数泄漏，因此每个 ASDU 都会把编码器分配到堆上，包括那些根本不会走到该分支的内置类型 |
| `iec.NewDecoder` | 48 | `*Decoder` 游标从 `DecodeInto`/`Decode` 逃逸，每次调用分配一次堆内存 |
| `iec.decodeValue` | 24 | 每个信息对象一个装箱的 `iec.Object` —— 这是设计使然（D2），是密封接口的代价，也是 `DecodeInto` 只能消除*切片*与*头部*分配的原因 |
| 便利的 `Decode` | +16（1 个对象），+2048（127 个） | 在 `DecodeInto` 之上：调用方不提供缓冲区时，每次调用必须分配的对象切片，每个接口槽 16 B。返回的 `*ASDU` 在这里留在栈上；在保留它的调用方那里会逃逸，而这些基准测试并没有强制这一点 |

其中两项可以在不改动 API 的情况下修好：把编码器留在调用方的栈上（逃逸是由
一次接口调用造成的，而不是编码器的布局），解码器游标同理。每个对象的装箱则
不行，而 §5.5 已经否决了能把这一问题掩盖起来的对象池。

## 5. CI 策略（F12.3）

- **先警告，后阻断。** 前两个版本中该任务只报告、不失败；此后超出阈值的回归会
  让构建失败。开关是 `.github/workflows/ci.yaml` 顶部的 `BENCH_GATE_BLOCKING`
  常量：基准测试任务的结论已经能传到聚合的 `ci` 任务，所以改动就只有翻转这
  一个值。保持其为 `0` 的依据以及翻转它的前提，都在
  [`scripts/bench-gate.sh`](https://github.com/gythialy/g60870/blob/main/scripts/bench-gate.sh) 的文件头里（#48）。
- 门禁在丢弃一次预热运行之后，用 `-benchtime=100x -count=10 -benchmem` 测量，
  丢弃每个基准测试的第一个样本，并取中间值（绝不用单个样本）。该规程记录在
  基线文件头中，用不同规程记录的基线会被拒绝，而不是拿来比较。
- 只有当机器就是记录基线的那一台*并且*校准通过时，才会强制执行时间列：对未
  改动的代码树跑两次，其各基准测试的最大差异即噪声本底，两者必须在半个预算
  之内一致。否则门禁会打印
  `time gate: skipped (measurement noise X% > budget/2)` 并只报告差值而不强制
  执行。在记录基线的机器上，固定 100 次迭代时本底为 17–132 %，在
  `-benchtime=100ms` 时为 5.7–7.5 %，因此基于时长的规程与重新录制的基线，是
  时间列的下一个增量。
- 分配次数精确比较，并在每台机器上强制执行：即使 ns/op 持平，allocs/op 的变化
  也算回归。
- 回归会按基准测试名称连同差值一起报告；阈值是 20 %，即 `feature-breakdown.md`
  F12.3 要求点名受影响基准测试的那个水平。

## 6. 复现一次比较

```sh
# baseline (also regenerates §2 and §3)
go test ./iec/ ./apci/ -run XXX -bench . -benchmem -count=3

# one benchmark while iterating
go test ./iec/ -run XXX -bench 'AppendTo/single' -benchmem

# whole-tree sweep, as wired into the Makefile (bench target)
go test -run='^$' -bench=. -benchmem ./...
```

上面这些都不是门禁的命令。要复现 CI 所比较的内容，或重新录制已提交的参照，
请使用门禁本身（§5）：

```sh
scripts/bench-gate.sh                     # what a review and CI run
scripts/bench-gate.sh --write-baseline    # re-record scripts/bench-baseline.txt
```

只有在同一台机器和同一个 Go 版本上，数字才可比较；核心数不同的容器或笔记本会
产生不同的绝对水平，只有同一次运行内的比值才有意义。

## 更新 2026-12-01：消除编码器逃逸

编码器经由 `encodeValue` 内部的扩展注册表调用逃逸，这导致每帧一次堆分配。已
注册类型现在走单独的 `appendRegistered` 路径，`DecodeInto` 也有对应的
`decodeRegistered` 拆分，因此热路径永远不会把间接调用交给编解码器。

| 基准测试 | 之前 | 之后 |
| --- | --- | --- |
| `AppendTo/single` | 18.70 ns，24 B，1 次分配 | **16.08 ns，0 B，0 次分配** |
| `AppendTo/127-sq` | 483.4 ns，24 B，1 次分配 | **463.6 ns，0 B，0 次分配** |
| `AppendTo/127` | 582.4 ns，24 B，1 次分配 | **465.5 ns，0 B，0 次分配** |
| `DecodeInto/single` | 29.70 ns，72 B，2 次分配 | **21.76 ns，24 B，1 次分配** |
| `DecodeInto/127` | 1387 ns，3096 B，128 次分配 | **1366 ns，3048 B，127 次分配** |
| `Decode/single` | 32.62 ns，88 B，3 次分配 | **24.33 ns，40 B，2 次分配** |

门禁状态：编码已达成。DecodeInto 仍然为每个对象分配一个对象，因为 `[]Object`
存储的是接口值，每个具体对象都要装箱。要消除它，需要由调用方提供带类型的
存储：一个 `Arena`，每种对象类型一个切片，在解码前按帧声明的对象数量预留，
好让指针保持有效。这是下一个增量；上面的测量是当前的事实，不是估算。

## 更新 2026-12-01：arena 解码，零分配（#30）

上面承诺的增量已经落地。`iec.Arena` 为每种具体对象类型持有一个切片；
`DecodeArena(dst, buf, ar, b, fl)` 按帧声明的对象数量预留 arena 并解码进去，而
`decodeValue` 中按类型的访问器要么用 `put` 把值放进 arena 切片，要么在 arena
为 nil 时把它装箱到堆上。`DecodeInto` 保持其签名与分配特征：它以 nil arena 调用
`DecodeArena`。

```sh
go test ./iec/ -run XXX -bench 'DecodeInto|Decode$|DecodeArena' -benchmem -count=5
```

五次运行的中间值，Apple M5 Pro，`go1.27.4 darwin/arm64`：

| 基准测试 | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `DecodeArena/single` | 17.68 | **0** | **0** |
| `DecodeArena/single-sq` | 18.27 | **0** | **0** |
| `DecodeArena/127-sq` | 687.2 | **0** | **0** |
| `DecodeArena/127` | 928.0 | **0** | **0** |

同样这几帧走分配路径的结果，来自同一次运行：

| 形态 | `DecodeInto`（分配） | `DecodeArena` | 加速比 |
| --- | --- | --- | ---: |
| single | 22.49 ns，24 B，1 次分配 | 17.68 ns，0 B，0 次分配 | 1.27× |
| 127-sq | 1223 ns，3048 B，127 次分配 | 687.2 ns，0 B，0 次分配 | 1.78× |
| 127 | 1411 ns，3048 B，127 次分配 | 928.0 ns，0 B，0 次分配 | 1.52× |

### 门禁状态

| 路径 | 门禁 | 实测 | 状态 |
| --- | --- | --- | --- |
| ASDU 解码，使用预留的 arena 与对象缓冲区的 `DecodeArena` | 0 次分配 | 每种形态都是 0 次分配、0 B | **通过** |
| ASDU 解码，使用复用对象缓冲区的 `DecodeInto` | 0 次分配 | 每个对象 1 次分配、24 B | 记录为分配型便利路径，本次增量未改变 |
| ASDU 解码，便利的 `Decode` | ≤ 每个对象 1 次分配 | 2 + n 次分配 | 未变化 |

§4 的解码门禁对 `DecodeArena` 已经达成。有两项检查把它固定住，而不是仅仅报告
它：当 `testing.AllocsPerRun` 与其循环之后报告的零不一致时，
`BenchmarkDecodeArena` 会失败；`TestDecodeArenaIsAllocationFree` 在单元测试运行
中断言同样的事情，因此开始让对象逃逸的编译器变更会让 CI 失败，而不是悄悄把
数字放大。

### 这个零覆盖了什么，没覆盖什么

- 覆盖：对象结构体本身、对象切片（复用 `buf`）以及解码器游标。
- 未覆盖：**时标**。`SinglePoint`、`DoublePoint`、`StepPosition`、`Bitstring32`、
  `Normalized`、`Scaled`、`Float`、`Counter` 与 `ProtectionEvent` 携带一个仍按
  对象装箱的 `*CP56Time2a`，因此在两条路径上 `_TA_1`/`_TB_1`/`_TC_1` 类型都要为
  每个对象花一次分配。给 arena 加一个时标切片是下一个增量；它需要在同一次调用
  中为每种对象类型增加第二个槽位，这是设计决策，而不是重命名。
- 未覆盖：`File` 与 `Raw` 的载荷拷贝（它是载荷唯一的拷贝，因此保留）、通过其
  编解码器解码的已注册扩展类型，以及首次向 arena 解码时对它的预留。

### 分配路径上的代价

`DecodeInto` 精确保持其分配次数和字节数，但它的实际耗时在 127 对象的形态上
发生了变化。与由前一个提交构建、在同一次会话中测量的相同基准测试相比：
`DecodeInto/127-sq` 1104 → 1223 ns（+10.8 %），`Decode/127-sq` 1278 → 1351 ns
（+5.7 %），`DecodeInto/127` 1394 → 1411 ns（+1.2 %），`DecodeInto/single` 23.06
→ 22.49 ns（−2.5 %）。两条路径现在共享同一个解码主体，每个对象带一次 nil 检查
的访问器；要找回最后约 10 % 的差距，就意味着把 `decodeValue` 中的每个复合字面
量都复制一份，每条路径一份，而本次变更刻意不为此付出代价。已按 §5 的要求点名
报告；低于 20 % 的阈值。

### 生命周期规则

返回的 ASDU 指向 arena 内部以及 `buf` 内部。`Arena` 必须比 ASDU 活得更久，再次
为同一类型调用 `Reserve` —— 或再次向同一个 arena 解码 —— 会使较早结果的那些
对象失效。为不同类型预留是安全的，这也正是一个 arena 能容纳多个已解码 ASDU 的
原因：只有该类型的切片会增长。

## 更新 2026-12-01：门禁测量的是另一件事（#48）

`scripts/bench-baseline.txt` 已按 #48 引入的规程重新录制 ——
`-benchtime=100x -count=10 -benchmem`，丢弃一次预热运行，丢弃每个基准测试的第一
个样本 —— 因此该文件与它所比较的运行是同一个实验。上面的 §1–§4，以及本次更新
之前的每一次更新，都是较早那条命令（`-bench . -benchmem -count=3`，无预热、
无校准）的记录，并按当时测量的结果保留；两者不可互换，这就是门禁拒绝头部写着
不同规程的基线的原因。

代码树未改动，因此下面每一处差异都是测量。九个保留样本的中间值，同一台机器：

| 基准测试 | 较早的记录 | #48 规程 | 差异 |
| --- | ---: | ---: | ---: |
| `Parse/I` | 3.466 | 6.25 | +80 % |
| `Parse/S` | 3.224 | 6.66 | +107 % |
| `AppendTo/I` | 4.159 | 6.66 | +60 % |
| `AppendTo/single` | 16.08 | 15.00 | −6.7 % |
| `AppendTo/127-sq` | 463.6 | 503.8 | +8.7 % |
| `DecodeArena/single` | 17.68 | 57.09 | +223 % |
| `DecodeArena/127` | 928.0 | 989.6 | +6.6 % |
| `DecodeInto/single` | 22.49 | 64.17 | +185 % |
| `Decode/single` | 24.33 | 69.59 | +186 % |
| `Encode/I` | 78.03 | 114.6 | +47 % |

三点，其中没有一个是回归：

1. 分配列完全一致（`AppendTo` 与 `DecodeArena` 为 0，`Encode/*` 为 1，分配型解码
   路径为 127/128），这正是门禁在每台机器上强制执行的部分。
2. 百分比最大的地方正是基准测试最小的地方，这是遗留的问题，而非代码的性质：
   在固定的 100 次迭代下，一个 4 ns 的基准测试只被测量了 400 ns，而在本机上同一
   代码树的两次连续运行差异达 17–132 %（§5）。较早的记录不是同一个实验：§1 让
   benchtime 停留在 Go 的默认值，每个样本一秒，这很安静，但门禁从未这样跑过
   —— 门禁跑的是 5 个样本共 200 次迭代，于是报告了虚假的回归而不是噪声本底。
   保留固定迭代次数是因为它让两次运行做等量的工作，而校准才是让它保持诚实的
   东西。
3. 基于时长的 benchtime 能解决它。同样的两次运行用 `-benchtime=100ms` 测得的噪声
   本底为 7.5 %（另一次尝试为 5.7 %），门禁的时间列随之激活并通过，这就是 §5 中
   记为下一个增量的那个增量。
