// Package voice provides local speech-to-text for YOUYOU.
//
// The package has no dependency on Wails or on the application's storage. A
// Manager owns the current configuration and delegates transcription to a
// replaceable Provider:
//
//   - "sensevoice": fully local SenseVoice inference through sherpa-onnx
//     (Windows x64 only). Models and the runtime are fetched on demand from
//     fixed sources, verified, and cached under Config.DataDir.
//   - "command": runs a local executable, passing it a temporary WAV file, and
//     reads the transcript from stdout.
//   - "disabled": refuses transcription without doing any work.
//
// Recorded audio is never uploaded and never written to history. SenseVoice
// processes audio in memory; the command provider writes only a short-lived
// temporary WAV which is removed when the command finishes.
package voice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultTimeoutSeconds is used by the command provider when
	// Config.TimeoutSeconds is zero.
	DefaultTimeoutSeconds = 60
	// MaxTimeoutSeconds bounds Config.TimeoutSeconds. It is deliberately far
	// above any realistic local transcription time and prevents duration
	// overflow for absurd configuration values.
	MaxTimeoutSeconds = 24 * 60 * 60

	audioPlaceholder = "{audio}"
)

// Mode selects which transcription backend Manager uses.
type Mode string

const (
	// ModeSenseVoice runs the bundled SenseVoice model locally.
	ModeSenseVoice Mode = "sensevoice"
	// ModeCommand runs a user supplied local command.
	ModeCommand Mode = "command"
	// ModeDisabled turns speech recognition off.
	ModeDisabled Mode = "disabled"
)

// Progress kinds reported by Prepare. Each callback describes one resource;
// Current and Total are that resource's byte counts (Total is -1 when unknown).
const (
	ResourceTokens  = "tokens"
	ResourceModel   = "model"
	ResourceRuntime = "runtime"
)

// Config is the persisted/configured voice recognition settings.
//
// Mode "command" requires Command and at least one Args element containing the
// "{audio}" placeholder. TimeoutSeconds applies only to the command provider.
// DataDir is where SenseVoice models and runtime files are kept; when empty it
// resolves to <user config dir>/YOUYOU/voice.
type Config struct {
	Mode           Mode     `json:"mode"`
	Command        string   `json:"command,omitempty"`
	Args           []string `json:"args,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
	DataDir        string   `json:"dataDir,omitempty"`
}

// Provider is a replaceable transcription backend. wav is a complete WAV file
// (16-bit PCM, mono or stereo, any sample rate) as produced by the browser.
type Provider interface {
	Transcribe(ctx context.Context, wav []byte) (string, error)
}

// Progress is a single resource progress update emitted by Prepare.
type Progress struct {
	Kind    string `json:"kind"` // ResourceTokens, ResourceModel or ResourceRuntime
	Label   string `json:"label"`
	Current int64  `json:"current"`
	Total   int64  `json:"total"` // -1 when the server did not report a size
}

// Status describes the current mode and SenseVoice resource integrity.
//
// ModelReady means both the model and tokens passed size and SHA-256 checks.
// RuntimeReady means the three DLLs match the hashes recorded when the verified
// runtime archive was unpacked. Bytes fields only count files that passed
// verification. ModelReady and RuntimeReady always describe the resources in
// DataDir, regardless of Mode; callers decide whether the current mode needs
// them (ModeSenseVoice needs both).
type Status struct {
	Mode         Mode   `json:"mode"`
	ModelReady   bool   `json:"model_ready"`
	RuntimeReady bool   `json:"runtime_ready"`
	ModelBytes   int64  `json:"model_bytes"`
	RuntimeBytes int64  `json:"runtime_bytes"`
	Bytes        int64  `json:"bytes"`
	DataDir      string `json:"data_dir"`
}

// Sentinel errors. Errors returned by Manager and the providers wrap one of
// these where applicable so callers can use errors.Is.
var (
	ErrDisabled       = errors.New("语音识别已关闭")
	ErrUnsupported    = errors.New("SenseVoice 本地识别仅支持 Windows x64")
	ErrInvalidConfig  = errors.New("语音配置无效")
	ErrInvalidWAV     = errors.New("录音不是受支持的 16 位 PCM WAV")
	ErrNoOutput       = errors.New("识别命令没有产生输出")
	ErrTimeout        = errors.New("识别超时")
	ErrOutputTooLarge = errors.New("识别命令输出超过上限")
)

// Manager owns the active configuration and provider. All exported methods
// are safe for concurrent use. Calls already in flight keep using the provider
// they started with when UpdateConfig switches providers.
type Manager struct {
	mu       sync.RWMutex
	cfg      Config
	provider Provider
	assets   *assetStore
}

// NewManager validates cfg, resolves its defaults and returns a ready Manager.
// No network access or disk write happens until Prepare or a SenseVoice
// transcription needs resources.
func NewManager(cfg Config) (*Manager, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	assets := newAssetStore(cfg.DataDir)
	return &Manager{
		cfg:      cfg,
		provider: newProvider(cfg, assets),
		assets:   assets,
	}, nil
}

// Config returns a defensive copy of the normalized configuration.
func (m *Manager) Config() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneConfig(m.cfg)
}

// UpdateConfig validates cfg and atomically switches the provider. On error the
// previous configuration and provider remain active. When DataDir is unchanged
// the existing asset cache and preparation lock are kept, so switching between
// modes does not re-hash or re-download models.
func (m *Manager) UpdateConfig(cfg Config) error {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	assets := m.assets
	if assets == nil || assets.dataDir != cfg.DataDir {
		assets = newAssetStore(cfg.DataDir)
	}
	m.cfg = cfg
	m.provider = newProvider(cfg, assets)
	m.assets = assets
	return nil
}

// TranscribeWAV decodes a 16-bit PCM WAV (mono or stereo, any supported sample
// rate) and returns the trimmed transcript from the active provider. base64
// decoding, if any, belongs in the caller.
func (m *Manager) TranscribeWAV(ctx context.Context, wav []byte) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	provider := m.provider
	m.mu.RUnlock()
	if provider == nil {
		return "", ErrDisabled
	}
	return provider.Transcribe(ctx, wav)
}

// Prepare makes the current mode ready. Only SenseVoice has resources to
// prepare; for command and disabled modes it is a no-op returning nil. progress
// may be nil. Concurrent Prepare calls are serialized, and a call that finds
// everything already verified performs no download.
func (m *Manager) Prepare(ctx context.Context, progress func(Progress)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	provider := m.provider
	m.mu.RUnlock()
	if p, ok := provider.(interface {
		Prepare(context.Context, func(Progress)) error
	}); ok {
		return p.Prepare(ctx, progress)
	}
	return nil
}

// Status verifies the SenseVoice resources in DataDir (using a size/mtime hash
// cache) and reports the active mode. It is safe to call while Prepare runs.
func (m *Manager) Status() Status {
	m.mu.RLock()
	cfg, assets := m.cfg, m.assets
	m.mu.RUnlock()
	if assets == nil {
		return Status{Mode: cfg.Mode, DataDir: cfg.DataDir}
	}
	status := assets.status()
	status.Mode = cfg.Mode
	status.DataDir = cfg.DataDir
	return status
}

func newProvider(cfg Config, assets *assetStore) Provider {
	switch cfg.Mode {
	case ModeSenseVoice:
		return &senseVoiceProvider{assets: assets}
	case ModeCommand:
		return &commandProvider{
			command: cfg.Command,
			args:    append([]string(nil), cfg.Args...),
			timeout: time.Duration(cfg.TimeoutSeconds) * time.Second,
		}
	default:
		return disabledProvider{}
	}
}

// normalizeConfig validates user input and fills defaults without touching the
// manager, so a bad UpdateConfig can never disturb the running configuration.
func normalizeConfig(cfg Config) (Config, error) {
	if cfg.Mode == "" {
		cfg.Mode = ModeDisabled
	}
	switch cfg.Mode {
	case ModeDisabled:
	case ModeSenseVoice:
	case ModeCommand:
		if strings.TrimSpace(cfg.Command) == "" {
			return cfg, fmt.Errorf("%w: command 模式必须配置 command", ErrInvalidConfig)
		}
		hasAudio := false
		for _, arg := range cfg.Args {
			if strings.Contains(arg, audioPlaceholder) {
				hasAudio = true
				break
			}
		}
		if !hasAudio {
			return cfg, fmt.Errorf("%w: command 模式的 args 至少有一项必须包含 %s 占位符", ErrInvalidConfig, audioPlaceholder)
		}
	default:
		return cfg, fmt.Errorf("%w: 未知 mode %q（可用值：sensevoice、command、disabled）", ErrInvalidConfig, cfg.Mode)
	}
	if cfg.TimeoutSeconds < 0 || cfg.TimeoutSeconds > MaxTimeoutSeconds {
		return cfg, fmt.Errorf("%w: timeout_seconds 必须在 0 到 %d 之间", ErrInvalidConfig, MaxTimeoutSeconds)
	}
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = DefaultTimeoutSeconds
	}
	if cfg.DataDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return cfg, fmt.Errorf("无法定位语音资源目录: %w", err)
		}
		cfg.DataDir = filepath.Join(base, "YOUYOU", "voice")
	}
	abs, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return cfg, fmt.Errorf("无法解析语音资源目录: %w", err)
	}
	cfg.DataDir = abs
	cfg.Args = append([]string(nil), cfg.Args...)
	return cfg, nil
}

func cloneConfig(cfg Config) Config {
	cfg.Args = append([]string(nil), cfg.Args...)
	return cfg
}

type disabledProvider struct{}

func (disabledProvider) Transcribe(context.Context, []byte) (string, error) {
	return "", ErrDisabled
}
