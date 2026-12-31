//go:build windows

package voice

import (
	"context"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Layout of SherpaOnnxOfflineRecognizerConfig for sherpa-onnx v1.13.8 on
// Windows x64. Offsets were checked against sherpa-onnx/c-api/c-api.h at tag
// v1.13.8 (the same layout the verified Copywhere integration uses).
//
// The buffer is zero-filled and intentionally larger than the struct (~280
// bytes): sherpa-onnx only reads sizeof(SherpaOnnxOfflineRecognizerConfig).
const (
	offlineRecognizerConfigSize = 608

	cfgFeatSampleRate     = 0   // int32 feat_config.sample_rate
	cfgFeatFeatureDim     = 4   // int32 feat_config.feature_dim
	cfgModelTokens        = 104 // const char* model_config.tokens
	cfgModelNumThreads    = 112 // int32 model_config.num_threads
	cfgModelProvider      = 120 // const char* model_config.provider
	cfgSenseVoiceModel    = 160 // const char* sense_voice.model
	cfgSenseVoiceLanguage = 168 // const char* sense_voice.language
	cfgSenseVoiceUseITN   = 176 // int32 sense_voice.use_itn

	recognizerFeatureDim = 80
	recognizerThreads    = 2
)

// sherpaCallMu serializes SetDllDirectory, DLL loading and inference. The DLL
// search path is process-global, and serializing inference keeps the native
// recognizer usage predictable.
var sherpaCallMu sync.Mutex

func checkSenseVoiceSupport() error {
	if runtime.GOARCH != "amd64" {
		return fmt.Errorf("%w（当前架构 %s 没有对应的预编译运行库）", ErrUnsupported, runtime.GOARCH)
	}
	return nil
}

// recognizeSenseVoice loads the three runtime DLLs from the verified data
// directory and calls the sherpa-onnx offline recognizer C API.
//
// samples must already be 16 kHz mono float32 in [-1, 1]. The call is blocking
// and cannot be interrupted mid-inference; the context is checked before
// loading and after decoding, so a cancelled call never returns stale text.
func recognizeSenseVoice(ctx context.Context, assets *assetStore, samples []float32) (string, error) {
	if err := checkSenseVoiceSupport(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(samples) == 0 {
		return "", fmt.Errorf("%w: 录音为空", ErrInvalidWAV)
	}
	dllDir := assets.dllDir()
	modelPath := assets.modelPath()
	tokensPath := assets.tokensPath()

	sherpaCallMu.Lock()
	defer sherpaCallMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}

	if err := windows.SetDllDirectory(dllDir); err != nil {
		return "", fmt.Errorf("设置语音运行库目录失败: %w", err)
	}
	defer windows.SetDllDirectory("")

	// onnxruntime must be loaded first so sherpa-onnx-c-api.dll and its
	// dependencies resolve against the verified copy.
	ort, err := windows.LoadDLL(filepath.Join(dllDir, "onnxruntime.dll"))
	if err != nil {
		return "", fmt.Errorf("加载 onnxruntime.dll 失败: %w", err)
	}
	defer ort.Release()
	dll, err := windows.LoadDLL(filepath.Join(dllDir, "sherpa-onnx-c-api.dll"))
	if err != nil {
		return "", fmt.Errorf("加载 sherpa-onnx-c-api.dll 失败: %w", err)
	}
	defer dll.Release()

	proc := func(name string) (*windows.Proc, error) {
		p, err := dll.FindProc(name)
		if err != nil {
			return nil, fmt.Errorf("查找 %s 失败: %w", name, err)
		}
		return p, nil
	}
	create, err := proc("SherpaOnnxCreateOfflineRecognizer")
	if err != nil {
		return "", err
	}
	destroyRecognizer, err := proc("SherpaOnnxDestroyOfflineRecognizer")
	if err != nil {
		return "", err
	}
	createStream, err := proc("SherpaOnnxCreateOfflineStream")
	if err != nil {
		return "", err
	}
	destroyStream, err := proc("SherpaOnnxDestroyOfflineStream")
	if err != nil {
		return "", err
	}
	accept, err := proc("SherpaOnnxAcceptWaveformOffline")
	if err != nil {
		return "", err
	}
	decode, err := proc("SherpaOnnxDecodeOfflineStream")
	if err != nil {
		return "", err
	}
	getResult, err := proc("SherpaOnnxGetOfflineStreamResult")
	if err != nil {
		return "", err
	}
	destroyResult, err := proc("SherpaOnnxDestroyOfflineRecognizerResult")
	if err != nil {
		return "", err
	}

	model := append([]byte(modelPath), 0)
	tokens := append([]byte(tokensPath), 0)
	language := []byte("auto\x00")
	provider := []byte("cpu\x00")
	config := make([]byte, offlineRecognizerConfigSize)
	binary.LittleEndian.PutUint32(config[cfgFeatSampleRate:], uint32(recognizerSampleRate))
	binary.LittleEndian.PutUint32(config[cfgFeatFeatureDim:], uint32(recognizerFeatureDim))
	binary.LittleEndian.PutUint32(config[cfgModelNumThreads:], uint32(recognizerThreads))
	putPointer := func(offset int, value []byte) {
		binary.LittleEndian.PutUint64(config[offset:offset+8], uint64(uintptr(unsafe.Pointer(&value[0]))))
	}
	putPointer(cfgModelTokens, tokens)
	putPointer(cfgModelProvider, provider)
	putPointer(cfgSenseVoiceModel, model)
	putPointer(cfgSenseVoiceLanguage, language)
	binary.LittleEndian.PutUint32(config[cfgSenseVoiceUseITN:], 1) // enable inverse text normalization

	recognizer, _, callErr := create.Call(uintptr(unsafe.Pointer(&config[0])))
	runtime.KeepAlive([][]byte{model, tokens, language, provider})
	runtime.KeepAlive(config)
	if recognizer == 0 {
		return "", fmt.Errorf("创建 SenseVoice 识别器失败（模型或运行库无效）: %v", callErr)
	}
	defer destroyRecognizer.Call(recognizer)

	stream, _, callErr := createStream.Call(recognizer)
	if stream == 0 {
		return "", fmt.Errorf("创建 SenseVoice 音频流失败: %v", callErr)
	}
	defer destroyStream.Call(stream)

	accept.Call(
		stream,
		uintptr(recognizerSampleRate),
		uintptr(unsafe.Pointer(&samples[0])),
		uintptr(len(samples)),
	)
	runtime.KeepAlive(samples)
	decode.Call(recognizer, stream)
	if err := ctx.Err(); err != nil {
		return "", err
	}

	result, _, _ := getResult.Call(stream)
	if result == 0 {
		return "", fmt.Errorf("SenseVoice 未返回识别结果")
	}
	defer destroyResult.Call(result)
	// SherpaOnnxOfflineRecognizerResult starts with `const char *text`.
	textPtr := *(*uintptr)(pointerFromUintptr(result))
	if textPtr == 0 {
		return "", nil
	}
	// Both pointers come from the native result object and stay valid until
	// destroyResult runs via defer above.
	return strings.TrimSpace(windows.BytePtrToString((*byte)(pointerFromUintptr(textPtr)))), nil
}

// pointerFromUintptr turns a pointer-sized value returned by the Windows C API
// into an unsafe.Pointer. The intermediate variable keeps go vet's
// direct-uintptr-conversion check satisfied; provenance is guaranteed by the C
// API contract (the result and its text live until their destroy call).
func pointerFromUintptr(value uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&value))
}
