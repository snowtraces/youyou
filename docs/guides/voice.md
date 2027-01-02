# 本地语音识别（`internal/voice`）

独立 Go 包，为 呦呦 YOUYOU 提供本地 ASR，不依赖 Wails Service、不依赖项目的
storage/task 包。上层（Wails 绑定或 Agent Runtime）负责 base64 解码、界面状态与
是否把文本发送给 Agent；本包只做“WAV 字节 → 文本”。

## 1. 架构

```text
Manager ── Provider（Transcribe(ctx, wav) (string, error)）
  ├─ disabled   直接返回 ErrDisabled
  ├─ command    临时 WAV + 本地可执行文件 + stdout
  └─ sensevoice sherpa-onnx C API（Windows x64）
        └─ assetStore：校验/下载/哈希缓存/解压/资源清单
```

| 文件 | 职责 |
| --- | --- |
| `voice.go` | `Config`、`Provider`、`Manager`、配置校验/切换、错误哨兵 |
| `wav.go` | `DecodeWAV`：16-bit PCM WAV（单/双声道）解码 |
| `preprocess.go` | 16 kHz 单声道预处理（去直流/高通、带限重采样、双声道平均、响度归一） |
| `command.go` + `command_{windows,other}.go` | 命令型 Provider；Windows 下隐藏控制台窗口 |
| `sensevoice.go` | SenseVoice Provider：校验 WAV、按需准备资源、预处理 |
| `sensevoice_windows.go` | x/sys `LoadDLL` 调用 sherpa-onnx v1.13.8 C API；非 Windows 见 `sensevoice_other.go`（返回 `ErrUnsupported`） |
| `assets.go` | 固定资源清单、下载校验、临时文件/原子替换、运行库解压与 `runtime.json` |

`Manager` 用读写锁保存当前 `Config` 与 `Provider`。`UpdateConfig` 先校验新配置，
全部成功后才原子替换；已被 `TranscribeWAV` 取得的旧 Provider 会继续完成当前调用。
`DataDir` 不变时复用同一个 `assetStore`（保留哈希缓存与准备互斥锁）。

### 导出 API

```go
func NewManager(cfg Config) (*Manager, error)
func (m *Manager) Config() Config
func (m *Manager) UpdateConfig(cfg Config) error
func (m *Manager) TranscribeWAV(ctx context.Context, wav []byte) (string, error)
func (m *Manager) Prepare(ctx context.Context, progress func(Progress)) error
func (m *Manager) Status() Status
func DecodeWAV(data []byte) (Wave, error)
```

类型/常量：`Mode`（`ModeSenseVoice`/`ModeCommand`/`ModeDisabled`）、`Config`、
`Provider`、`Progress`、`Status`、`Wave`、`DefaultTimeoutSeconds`、
`MaxTimeoutSeconds`、`MaxWAVBytes`、`ResourceTokens`/`ResourceModel`/`ResourceRuntime`。
错误哨兵可用 `errors.Is` 判断：`ErrDisabled`、`ErrUnsupported`、`ErrInvalidConfig`、
`ErrInvalidWAV`、`ErrNoOutput`、`ErrTimeout`、`ErrOutputTooLarge`。

- `TranscribeWAV`：接受 16-bit PCM WAV（`[]byte`），返回去掉首尾空白/BOM 的文本。
  空文本在 SenseVoice 下返回 `""`，在 command 下是 `ErrNoOutput`。base64 由上层处理。
- `Prepare`：仅 SenseVoice 有实际工作；command/disabled 为 no-op 返回 `nil`。
  非 Windows 下 SenseVoice 返回 `ErrUnsupported`。
- `Status`：见第 3 节。`Prepare` 运行期间可安全并发调用，不会等待下载锁。

## 2. 配置

```json
{
  "mode": "sensevoice",
  "command": "",
  "args": [],
  "timeout_seconds": 60,
  "dataDir": "C:\\Users\\me\\AppData\\Roaming\\YOUYOU\\voice"
}
```

- `mode`：`sensevoice`、`command`、`disabled`；空串归一化为 `disabled`，其他值报
  `ErrInvalidConfig`。
- `command` + `args`：`command` 模式必填。`command` 必须非空（可执行文件绝对路径或
  PATH 中的名字）；`args` 至少一项包含 `{audio}`，每个参数内所有 `{audio}` 都替换为
  临时 WAV 的绝对路径。**不经过 shell**，参数按原样传给进程，不做引号/变量展开。
- `timeout_seconds`：默认 60，范围 0–86400（0 表示默认）；负数或超限报
  `ErrInvalidConfig`。**仅 command 模式使用**；SenseVoice 推理不受它限制。
- `dataDir`：SenseVoice 资源目录，空值时解析为
  `os.UserConfigDir()/YOUYOU/voice`（Windows 为 `%APPDATA%\YOUYOU\voice`），
  最终总是绝对路径。该配置字段的 JSON tag 是 `dataDir`（其余为 snake_case）。
- 启动/切换不会自动下载；只有 `Prepare` 或 SenseVoice `TranscribeWAV` 发现资源
  未就绪时才会联网。

示例（换成实际的本地 ASR CLI）：

```json
{
  "mode": "command",
  "command": "C:\\tools\\asr-cli.exe",
  "args": ["--input", "{audio}", "--output-format", "text"],
  "timeout_seconds": 120,
  "dataDir": "C:\\Users\\me\\AppData\\Roaming\\YOUYOU\\voice"
}
```

### command Provider 行为

1. 空音频或超过 `MaxWAVBytes`（32 MiB）返回 `ErrInvalidWAV`。
2. WAV 原始字节写入 `%TEMP%\youyou-voice-*.wav`（仅当前用户可读写）。
3. 替换 `{audio}` 后执行命令，捕获 stdout/stderr；不继承 stdin。
4. 成功时 stdout（上限 4 MiB）作为文本，去掉首尾空白与 UTF-8 BOM 后返回；内部
   换行保留。stdout 为空（仅空白）返回 `ErrNoOutput`；退出码非 0 的错误带 stderr
   摘要（最多 64 KiB 捕获、错误消息中摘要最多 512 字符）；stdout 超限返回
   `ErrOutputTooLarge`。
5. 超时由 `timeout_seconds` 控制，返回 `ErrTimeout`；上层 ctx 取消返回
   `context.Canceled`（或上层自己的 `context.DeadlineExceeded`）。
6. 无论成功、失败、超时或取消，返回前都 `os.Remove` 临时 WAV。Windows 下用
   `CREATE_NO_WINDOW` 避免弹出控制台窗口。

命令由用户自行配置，请只使用可信程序；其行为（包括是否联网、是否自行保存音频）
不受本包约束。

## 3. SenseVoice Provider

- 仅在 **Windows amd64** 可用（预编译运行库为 win-x64）。其他平台
  `Prepare`/`TranscribeWAV` 返回 `ErrUnsupported`；command/disabled 在非 Windows
  仍可编译使用。
- 首次 `TranscribeWAV` 若资源未就绪，会不带动画进度地自动 `Prepare`；UI 需要进度时
  先调用 `Prepare(ctx, fn)`。
- 每次调用创建 recognizer/stream，`language=auto`、启用 ITN、CPU 2 线程、provider
  为 `cpu`，整段（非流式）识别，返回文本去掉首尾空白。
- 全局 `sherpaCallMu` 串行化 `SetDllDirectory`、DLL 加载与推理；C 推理期间不可中断，
  只在进入前和解码后检查 ctx，取消后不会返回迟到的文本。
- C ABI 固定为 **sherpa-onnx v1.13.8**：`LoadDLL` 依次加载 `onnxruntime.dll`、
  `sherpa-onnx-c-api.dll`，调用
  `SherpaOnnxCreateOfflineRecognizer`/`CreateOfflineStream`/
  `AcceptWaveformOffline`/`DecodeOfflineStream`/`GetOfflineStreamResult` 及对应
  destroy 函数。配置缓冲区 608 字节零填充；字段偏移已对照 v1.13.8 的
  `sherpa-onnx/c-api/c-api.h`（x64）：`tokens=104`、`num_threads=112`、
  `provider=120`、`sense_voice.model=160`、`language=168`、`use_itn=176`。
  **升级 sherpa-onnx 时必须重新对照头文件并更新摘要/偏移。**

### WAV 输入与预处理

- `DecodeWAV`：仅 RIFF/WAVE、16-bit PCM（format tag 1）、1–2 声道、采样率
  4,000–384,000 Hz、数据完整且帧对齐；跳过 `LIST`/`JUNK` 等额外区块并处理奇数
  区块填充。输入上限 32 MiB（约 3 分钟 48 kHz 双声道 16-bit）。不修改调用方字节。
- 先解码校验，再按需准备资源，然后预处理为 16 kHz 单声道 float32：
  1. 每个声道在原始采样率减去均值，再过 30 Hz 一阶高通（去直流/话筒隆隆声）。
  2. Hann 窗 sinc 带限重采样到 16 kHz（半径 24 输入样本、1024 个分数相位、截止
     频率 `0.9 × min(1, 目标/源)` 倍 Nyquist）；下采样前先低通抗混叠；16 kHz 输入
     原样复制。
   3. 双声道在滤波/重采样后等权平均为单声道。**未引入**实验性双麦空间
     滤波（方向/相干性掩模）；静音、方位差或双麦反相录音不在本包保障范围内。
  4. 语音段响度归一：20 ms 帧 RMS，只统计不低于最响帧 −12 dB 且高于 −66 dBFS
     （0.0005）的活动帧，把有效 RMS 向 −20 dBFS（0.10）提升；最大增益 16 倍
     （+24 dB），受 0.96 峰值上限约束；不衰减正常响度，不放大数字静音/极低底噪。
- 浏览器应继续提交**设备原始采样率**的 WAV，不要把重采样放到 JS 里做最近邻抽样。

### 资源状态

`Status` 字段：`Mode`、`ModelReady`、`RuntimeReady`、`ModelBytes`、`RuntimeBytes`、
`Bytes`、`DataDir`。`ModelReady` 要求模型和词表都通过大小+摘要校验；`RuntimeReady`
要求三个 DLL 与 `dll/runtime.json` 记录的大小+SHA-256 一致且清单的归档摘要等于固定
值；`ModelBytes`/`RuntimeBytes`/`Bytes` 只统计通过校验的文件。两个 ready 字段始终
反映 `DataDir` 中的资源，与当前 `Mode` 无关（UI 按模式决定是否需要它们）。

## 4. 资源来源、版本与校验

下载目录布局（`DataDir`）：

```text
models\SenseVoice-Small\model.int8.onnx   # 上游 model_q8.onnx
models\SenseVoice-Small\tokens.txt
dll\onnxruntime.dll
dll\sherpa-onnx-c-api.dll
dll\sherpa-onnx-cxx-api.dll
dll\runtime.json                          # 归档摘要 + 三个 DLL 的大小/SHA-256
```

| 资源 | 来源 | 大小 | SHA-256 |
| --- | --- | ---: | --- |
| `model_q8.onnx` | ModelScope `xiaowangge/sherpa-onnx-sense-voice-small`，revision `86e8419945232992ca39d11fe98ede736531b977`，`FilePath=model_q8.onnx` | 239,234,116 B | `6887cdd6fc94c3e4cb5aea8b62dead45229643708d20b8ec8a4a736dfb45f6af` |
| `tokens.txt` | 同一模型/revision，`FilePath=tokens.txt` | 315,894 B | `f449eb28dc567533d7fa59be34e2abca8784f771850c78a47fb731a31429a1dc` |
| 运行库归档 | `k2-fsa/sherpa-onnx` **v1.13.8** 官方 GitHub Release 的 `sherpa-onnx-v1.13.8-win-x64-shared-MT-Release.tar.bz2` | 至少 10 MiB 才接受 | `6dffdc715a4465b989446a6105265d2cb345e7101591a17d35534b6758f6e8df` |
| 三个 DLL | 从上述归档中只按文件名提取，≥100,000 B/DLL | 解压时记录到 `runtime.json` | 首次校验归档后按实际 SHA-256 记录到 `runtime.json`，后续状态按记录复核 |

- 运行库归档为 24,805,859 B，对应 sherpa-onnx v1.13.8 官方 GitHub Release 资产；
  代码校验“至少 10 MiB + SHA-256”，摘要与上表一致。
- 模型/词表 URL 固定到 revision，不跟随可变 `master`：
  `https://www.modelscope.cn/api/v1/models/xiaowangge/sherpa-onnx-sense-voice-small/repo?Revision=86e8419945232992ca39d11fe98ede736531b977&FilePath=<name>`。
- 运行库先试官方 Release URL，失败依次使用 `https://gh-proxy.com/`、
  `https://ghproxy.net/`、`https://ghfast.top/` 前缀镜像。
- 模型/词表按“精确字节数 + SHA-256”校验；运行库归档按“≥10 MiB + SHA-256”校验。
  上游没有在代码内固定可验证的单 DLL 摘要，因此解压校验通过后把三个 DLL 的实际
  大小/SHA-256 与归档摘要写入 `dll/runtime.json`，此后 `RuntimeReady` 同时依赖
  该清单与归档固定摘要。清单不是本地管理员级安全边界。
- 下载：先写同目录唯一临时文件 `.voice-download-*`，边下边算 SHA-256；只有大小与
  摘要都通过才 `os.Rename` 覆盖正式文件。**校验失败、HTTP 失败、取消都不会覆盖旧
  文件**，失败路径删除临时文件。运行库先完整解压/校验到 `dll/.voice-extract-*`
  临时目录，三个 DLL 齐全后才逐个改名，最后写 `runtime.json`；坏归档/缺 DLL 不会
  改动已安装运行库和清单。归档本身不保留。
- `assetStore.prepareMu` 让同一 Manager 内的 `Prepare` 串行；第二个并发调用等第一
  个完成后复用已校验文件，不重复下载。`hashCache` 以 `路径+大小+mtime` 缓存摘要，
  避免每次识别/状态查询重读 239 MB 模型；文件内容或 mtime 变化后重新计算。
- `Prepare` 的 `progress` 每次回调描述一个资源：`Kind` 为 `tokens`/`model`/
  `runtime`，`Label` 为中文名，`Current/Total` 是该资源的字节进度（`Total=-1` 表示
  服务器未给出长度）；首次与结束事件必发，过程中约每 250 ms 节流。回调在准备锁内
  调用，可以调用 `Status()`，但不要在其中递归调用 `Prepare`/SenseVoice 转写。
- 单次下载尝试超时 30 分钟（ctx 仍可提前取消），不支持断点续传；首次完整准备约
  250 MB。下载失败会尝试下一地址，全部失败时错误包含各地址原因。

## 5. 隐私与安全

- **音频不上传、不写历史、不写日志。** SenseVoice 只在进程内存中解码/预处理
  （float 样本）并送入本地 C API；`DataDir` 只保存模型/运行库，不保存录音或文本。
- 本包唯一的网络访问发生在 SenseVoice 资源准备：仅向第 4 节固定的模型/运行库
  URL（及镜像）发起 `GET`；不会向任何其他地址发送数据，也不会把音频用于请求。
- command 模式会把 WAV 写到系统临时目录的 `0600` 文件，并在命令结束后（含超时、
  取消、失败）删除；命令运行期间该文件对该命令可读。命令自身的行为由用户配置决定。
- 传给 C API 的模型/词表/运行库路径来自 `DataDir`；运行库仅在通过 SHA-256/清单
  校验后才被 `LoadDLL`。`runtime.json` 与 `DataDir` 应只允许当前用户写入。
- 输入大小有上限（32 MiB），stdout/stderr/归档成员大小均有上限，避免无界内存。

## 6. 测试与已知限制

在 PowerShell 7 中运行：

```powershell
go test ./internal/voice/... -count=1
go test -race ./internal/voice/... -count=1
go vet ./internal/voice/...

# 非 Windows 交叉编译检查
$env:GOOS = "linux"
$env:GOARCH = "amd64"
go build ./internal/voice/...
Remove-Item Env:GOOS, Env:GOARCH
```

自动测试覆盖 WAV 编解码与非法输入、重采样/去直流/双声道平均、配置切换与并发安全、
命令型 Provider 的临时文件清理/超时/错误输出、固定资源 URL 与摘要、假资源下载/解压/
校验/镜像回退，以及并发 `Prepare` 与取消路径。最近一次仓库级结果见
[validation.md](../project/validation.md)。

**未覆盖：** 自动测试不下载真实的约 250 MiB 模型/运行库，也不做真实模型推理或长语音
准确率基准。相关验证需要用户主动触发资源下载后人工进行。

已知限制：

- **仅 Windows amd64** 支持 SenseVoice；单次只能处理完整 WAV，非流式、无部分结果、
  无 VAD；推理进行中不可取消；全局锁使 SenseVoice 推理串行。
- 预处理不含神经网络降噪/去混响、动态压缩或双麦空间滤波；强噪声、混响、多说话人
  与远场效果未优化。WAV 仅支持 16-bit PCM，采样率限制在 4 kHz–384 kHz。
- 上述资源 SHA-256 是与固定上游版本绑定的核验值；升级模型或运行库时必须重新核验并更新
  代码常量与本文档。
- `runtime.json` 记录的是首次解压后 DLL 的摘要，不是上游发布的固定单文件摘要；
  同一用户下的恶意程序改写清单不在防护范围。
- 没有跨进程/跨 Manager 的数据目录锁：多个进程同时 Prepare 同一 `DataDir` 可能
  重复下载；临时文件名唯一且仅在完整校验后改名，不会写入未校验内容。进程崩溃或
  断电可能遗留 `.voice-*` 临时文件/目录，目前不会自动清理。
- command 模式不做 shell 解析/环境变量展开；退出非 0 或空 stdout 即失败；Windows
  超时只终止直接子进程，子进程可能继续运行并短暂占用临时 WAV（删除为尽力而为）。
- 上层仍需自行完成 base64 解码、录音采集、配置持久化、`Prepare` 后台调度与进度事件转发；
  本包不写日志或历史。
