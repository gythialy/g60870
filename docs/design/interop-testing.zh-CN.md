# 互操作性测试

## 对端

`e2e/interop_test.go` 使用 `github.com/otfabric/go-iec60870-5`（MIT）作为
独立实现。它只是测试依赖：库本身仍然没有任何标准库之外的运行时依赖。

选择该对端的原因是它独立实现了相同的三层：
`asdu`（应用层）、`iec104/apci`（104 组帧）和 `ft12`（101 组帧），并且它
公布了自己针对 lib60870-C、j60870 等的互操作证据。

## 比较内容

| 测试 | 覆盖范围 |
| --- | --- |
| `TestASDUInteropAllStandardFrames` | `e2e/testdata/frames.txt` 中的每个标准类型：对端解码该帧，然后重新编码；字节必须一致。 |
| `TestAPCIInteropWithThirdParty` | I 帧、S 帧以及全部六种 U 功能，逐字节。 |
| `TestFT12InteropWithThirdParty` | 单字符、固定和可变 FT 1.2 帧。 |
| `Test104AllFramesEndToEnd` | 每个标准 ASDU 都经真实 104 会话；对端收到相同的字节。 |
| `TestInterop*`（`interop_contract_test.go`） | 别处构建的对端所期望的帧布局与握手，用字面字节固定：被控站永不发送 STARTDT act；信息对象不带地址的那些类型，读写时都不带地址，既包括 lib60870 使用的仅值形式，也包括 go-iecp5 写入的带地址形式；`C_RD_NA_1` 保留其地址。 |
| `Test101AllFramesEndToEnd` | 每个标准 ASDU 都经 PTY 上的 FT 1.2 线路；对端收到相同的字节。 |

帧列表由与 `iec/vectors_test.go` 相同的字面量生成。
`iec` 拥有规范向量；`e2e/testdata/frames.txt` 是共享副本，
使链路测试无需 import 仅测试用的符号就能重放它们。

## 各对端在系统地址上不一致

系统信息对象只有元素本身 —— `C_IC_NA_1` 是一个 QOI，
`M_EI_NA_1` 是一个 COI —— 而 IEC 60870-5-101 未为其定义信息对象地址。
lib60870 遵循这一点；go-iecp5（以及 `interop_test.go` 使用的参考 Go 编解码）
为每个类型都写地址，其解码器会拒绝没有地址的帧。参数类型 110-113 不受影响：在各
实现中它们的地址都是对象的一部分。

因此解码接受两种形式，编码则选定一种：默认用标准形式，通过
`iec.EncodeOptions{SystemIOA: true}` 使用带地址形式。
`e2e/interop_thirdparty_test.go` 用该选项驱动 go-iecp5 的客户端与服务端；
`e2e/interop_contract_test.go` 用字面字节固定标准形式（#85）。

## 已知差异

这些差异被记录，而不是隐藏：

1. **FT 1.2 可变长长度域。** 对端按 `L = C + A + data` 计算，并忽略校验和字节。
   IEC 60870-5-1 把 `L` 定义为长度域之后的每个字节（含校验和），因此本库发出的
   `L` 比它大 1。测试显式断言这一差异并记录日志。
2. **`C_SC_TA_1` 的 QU 位。** 对端会把选择命令的限定词位规范化（我们的向量用的是
   保留值 `QU=2` 短脉冲）。头部与地址一致；测试记录这一个字节的差异。
3. **文件传输类型 120–127。** 对端没有为它们建模；测试跳过它们，由本地线缆向量 +
   链路测试覆盖。
4. **无地址的系统类型。** 对端为每个类型都写信息对象地址。IEC 60870-5-101 未对
   `M_EI_NA_1`、`C_IC_NA_1`、`C_CI_NA_1`、`C_CS_NA_1`、`C_TS_NA_1`、
   `C_RP_NA_1`、`C_CD_NA_1` 和 `C_TS_TA_1` 定义地址，因此测试跳过它们；`iec`
   同时覆盖标准形式与带地址形式（`TestAddrlessVectorsAcceptAddressBearingForm`）。
   `C_RD_NA_1` 和参数类型 110-113 保留其地址：它命名了该对象（issue #89）。

## 运行

```bash
go test ./e2e -v
```

第三方模块在 `go.mod` 中固定版本；有意更新它后重跑整套测试。出现新的差异就是一个
发现：在改动测试之前，先判定是本库错还是对端错。
