package voice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestNewManagerNormalizesConfigAndValidates(t *testing.T) {
	t.Setenv("AppData", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	m, err := NewManager(Config{})
	if err != nil {
		t.Fatalf("NewManager(empty): %v", err)
	}
	cfg := m.Config()
	if cfg.Mode != ModeDisabled {
		t.Fatalf("empty mode = %q, want %q", cfg.Mode, ModeDisabled)
	}
	if cfg.TimeoutSeconds != DefaultTimeoutSeconds {
		t.Fatalf("default timeout = %d, want %d", cfg.TimeoutSeconds, DefaultTimeoutSeconds)
	}
	if !filepath.IsAbs(cfg.DataDir) || filepath.Base(cfg.DataDir) != "voice" {
		t.Fatalf("default DataDir = %q, want an absolute .../YOUYOU/voice path", cfg.DataDir)
	}

	if _, err := m.TranscribeWAV(context.Background(), []byte("anything")); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled TranscribeWAV error = %v, want ErrDisabled", err)
	}
	if err := m.Prepare(context.Background(), nil); err != nil {
		t.Fatalf("Prepare in disabled mode = %v, want nil", err)
	}
	status := m.Status()
	if status.Mode != ModeDisabled || status.ModelReady || status.RuntimeReady || status.Bytes != 0 {
		t.Fatalf("disabled status = %+v, want an empty disabled status", status)
	}
	if status.DataDir != cfg.DataDir {
		t.Fatalf("status DataDir = %q, want %q", status.DataDir, cfg.DataDir)
	}

	// Relative DataDir is resolved against the working directory.
	t.Chdir(t.TempDir())
	relDir := "relative-voice-data"
	rm, err := NewManager(Config{Mode: ModeDisabled, DataDir: relDir})
	if err != nil {
		t.Fatalf("NewManager(relative data dir): %v", err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(wd, relDir); rm.Config().DataDir != want {
		t.Fatalf("relative DataDir resolved to %q, want %q", rm.Config().DataDir, want)
	}

	invalid := []Config{
		{Mode: "bogus"},
		{Mode: ModeCommand, Args: []string{"{audio}"}},
		{Mode: ModeCommand, Command: "   ", Args: []string{"{audio}"}},
		{Mode: ModeCommand, Command: "tool"},
		{Mode: ModeCommand, Command: "tool", Args: []string{"input.wav"}},
		{Mode: ModeCommand, Command: "tool", Args: []string{"-f", "input.wav"}},
		{Mode: ModeSenseVoice, TimeoutSeconds: -1},
		{Mode: ModeSenseVoice, TimeoutSeconds: MaxTimeoutSeconds + 1},
	}
	for _, cfg := range invalid {
		if _, err := NewManager(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("NewManager(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
}

func TestConfigReturnsDefensiveCopy(t *testing.T) {
	args := []string{"-f", "{audio}", "--extra"}
	m, err := NewManager(Config{
		Mode:           ModeCommand,
		Command:        "tool",
		Args:           args,
		TimeoutSeconds: 7,
		DataDir:        t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	args[1] = "mutated-caller-slice"
	if got := m.Config().Args[1]; got != "{audio}" {
		t.Fatalf("manager kept caller's Args slice: %q", got)
	}
	if got := m.Config().TimeoutSeconds; got != 7 {
		t.Fatalf("explicit timeout = %d, want 7", got)
	}
	copied := m.Config()
	copied.Args[1] = "mutated-returned-slice"
	if got := m.Config().Args[1]; got != "{audio}" {
		t.Fatalf("Config exposed internal Args slice: %q", got)
	}
}

func TestManagerSwitchesProviders(t *testing.T) {
	enableCommandHelper(t)
	ctx := context.Background()
	wav := testSpeechWAV()

	m, _ := newCommandManager(t, "echo", 30)
	dir := m.Config().DataDir
	if text, err := m.TranscribeWAV(ctx, wav); err != nil || text != "你好，世界" {
		t.Fatalf("command transcription = %q, %v", text, err)
	}

	// command -> disabled
	if err := m.UpdateConfig(Config{Mode: ModeDisabled, DataDir: dir}); err != nil {
		t.Fatalf("UpdateConfig(disabled): %v", err)
	}
	if _, err := m.TranscribeWAV(ctx, wav); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled transcription error = %v, want ErrDisabled", err)
	}
	if err := m.Prepare(ctx, nil); err != nil {
		t.Fatalf("Prepare in disabled mode = %v, want nil", err)
	}

	// disabled -> a different command provider
	if err := m.UpdateConfig(Config{
		Mode:           ModeCommand,
		Command:        os.Args[0],
		Args:           helperArgs("bom"),
		TimeoutSeconds: 30,
		DataDir:        dir,
	}); err != nil {
		t.Fatalf("UpdateConfig(command): %v", err)
	}
	if text, err := m.TranscribeWAV(ctx, wav); err != nil || text != "带 BOM 的结果" {
		t.Fatalf("command transcription after switch = %q, %v", text, err)
	}

	// A rejected update must leave the working provider untouched.
	if err := m.UpdateConfig(Config{Mode: "nope", DataDir: dir}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("invalid mode update error = %v, want ErrInvalidConfig", err)
	}
	if err := m.UpdateConfig(Config{Mode: ModeCommand, Command: "tool", DataDir: dir}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("command without {audio} update error = %v, want ErrInvalidConfig", err)
	}
	if text, err := m.TranscribeWAV(ctx, wav); err != nil || text != "带 BOM 的结果" {
		t.Fatalf("rejected update disturbed active provider: %q, %v", text, err)
	}

	// command -> sensevoice. Only the mode/status path is exercised here; the
	// empty data dir must not trigger a real 250 MB download.
	if err := m.UpdateConfig(Config{Mode: ModeSenseVoice, TimeoutSeconds: 30, DataDir: dir}); err != nil {
		t.Fatalf("UpdateConfig(sensevoice): %v", err)
	}
	status := m.Status()
	if status.Mode != ModeSenseVoice {
		t.Fatalf("status mode = %q, want sensevoice", status.Mode)
	}
	if status.ModelReady || status.RuntimeReady {
		t.Fatalf("fresh data dir unexpectedly ready: %+v", status)
	}
	if got := m.Config().Mode; got != ModeSenseVoice {
		t.Fatalf("Config mode = %q, want sensevoice", got)
	}
}

func TestManagerConcurrentTranscribeAndSwitch(t *testing.T) {
	enableCommandHelper(t)
	ctx := context.Background()
	wav := testSpeechWAV()
	commandCfg := Config{
		Mode:           ModeCommand,
		Command:        os.Args[0],
		Args:           helperArgs("echo"),
		TimeoutSeconds: 30,
		DataDir:        t.TempDir(),
	}
	disabledCfg := Config{Mode: ModeDisabled, DataDir: commandCfg.DataDir}
	m, err := NewManager(commandCfg)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := m.TranscribeWAV(ctx, wav); err != nil {
		t.Fatalf("initial command transcription: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 3; j++ {
				text, err := m.TranscribeWAV(ctx, wav)
				if err == nil {
					if text != "你好，世界" {
						t.Errorf("unexpected transcript %q", text)
					}
					continue
				}
				if !errors.Is(err, ErrDisabled) {
					t.Errorf("unexpected transcription error: %v", err)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 8; j++ {
			if err := m.UpdateConfig(disabledCfg); err != nil {
				t.Errorf("UpdateConfig(disabled): %v", err)
			}
			if err := m.UpdateConfig(commandCfg); err != nil {
				t.Errorf("UpdateConfig(command): %v", err)
			}
		}
	}()
	wg.Wait()
}

func TestManagerPrepareSenseVoiceWithFakeAssetsAndSharedDataDir(t *testing.T) {
	fake := newFakeAssetSet(t)
	dir := t.TempDir()
	m, err := NewManager(Config{Mode: ModeSenseVoice, DataDir: dir})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	// Point the manager's asset store at the fake sources before first use.
	store := m.assets
	store.sources = fake.sources

	var events []Progress
	if err := m.Prepare(context.Background(), func(p Progress) { events = append(events, p) }); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("Prepare reported no progress")
	}
	status := m.Status()
	if status.Mode != ModeSenseVoice || !status.ModelReady || !status.RuntimeReady {
		t.Fatalf("status after Prepare = %+v, want ready sensevoice", status)
	}
	if want := fake.expectedModelBytes(); status.ModelBytes != want {
		t.Fatalf("ModelBytes = %d, want %d", status.ModelBytes, want)
	}
	if want := fake.expectedRuntimeBytes(); status.RuntimeBytes != want {
		t.Fatalf("RuntimeBytes = %d, want %d", status.RuntimeBytes, want)
	}
	if status.Bytes != status.ModelBytes+status.RuntimeBytes {
		t.Fatalf("Bytes = %d, want ModelBytes+RuntimeBytes", status.Bytes)
	}

	// Switching mode without changing DataDir reuses the store (and its cache
	// plus preparation lock), so no re-download or re-hash is necessary.
	if err := m.UpdateConfig(Config{
		Mode:           ModeCommand,
		Command:        "tool",
		Args:           []string{"{audio}"},
		TimeoutSeconds: 30,
		DataDir:        dir,
	}); err != nil {
		t.Fatalf("UpdateConfig(command): %v", err)
	}
	if m.assets != store {
		t.Fatal("same DataDir should reuse the existing asset store")
	}
	status = m.Status()
	if status.Mode != ModeCommand || !status.ModelReady || !status.RuntimeReady {
		t.Fatalf("status after switching to command = %+v", status)
	}
	before := fake.snapshotHits()
	if err := m.Prepare(context.Background(), nil); err != nil {
		t.Fatalf("Prepare in command mode = %v, want nil", err)
	}
	if after := fake.snapshotHits(); len(after) != len(before) || after["/tokens"] != before["/tokens"] ||
		after["/model"] != before["/model"] || after["/runtime.tar.bz2"] != before["/runtime.tar.bz2"] {
		t.Fatalf("Prepare in command mode touched downloads: before=%v after=%v", before, after)
	}

	// Changing DataDir must create a fresh store that reports not ready.
	other := t.TempDir()
	if err := m.UpdateConfig(Config{Mode: ModeSenseVoice, DataDir: other}); err != nil {
		t.Fatalf("UpdateConfig(new data dir): %v", err)
	}
	if m.assets == store {
		t.Fatal("new DataDir should create a new asset store")
	}
	status = m.Status()
	if status.DataDir != other || status.ModelReady || status.RuntimeReady || status.Bytes != 0 {
		t.Fatalf("status for fresh data dir = %+v, want not ready", status)
	}
}

func TestSentinelErrorsAreDistinct(t *testing.T) {
	sentinels := []error{ErrDisabled, ErrUnsupported, ErrInvalidConfig, ErrInvalidWAV, ErrNoOutput, ErrTimeout, ErrOutputTooLarge}
	for i, a := range sentinels {
		if a == nil || strings.TrimSpace(a.Error()) == "" {
			t.Fatalf("sentinel %d has an empty message", i)
		}
		for j, b := range sentinels {
			if i != j && errors.Is(a, b) {
				t.Fatalf("sentinels %d and %d are not distinct", i, j)
			}
		}
	}
}
