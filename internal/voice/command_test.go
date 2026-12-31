package voice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testSpeechWAV() []byte {
	return buildWAV(16000, [][]int16{{100, -100, 200, -200, 50, -50}})
}

// TestCommandHelperProcess is not a real test when run normally. It is invoked
// as a child process by the command provider tests (the standard Go helper
// process pattern) so those tests exercise a real executable and stdout/stderr
// without depending on any tool installed on the machine.
func TestCommandHelperProcess(t *testing.T) {
	if os.Getenv("VOICE_HELPER_PROCESS") != "1" {
		return
	}
	sep := -1
	for i, arg := range os.Args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+2 >= len(os.Args) {
		fmt.Fprintln(os.Stderr, "helper: missing -- mode audio")
		os.Exit(2)
	}
	mode := os.Args[sep+1]
	audio := os.Args[sep+2]
	if logPath := os.Getenv("VOICE_HELPER_LOG"); logPath != "" {
		_ = os.WriteFile(logPath, []byte(audio), 0o600)
	}
	switch mode {
	case "echo":
		fmt.Print("  你好，世界  \r\n")
	case "bom":
		fmt.Print("\ufeff  带 BOM 的结果  \n")
	case "sha":
		data, err := os.ReadFile(audio)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(4)
		}
		sum := sha256.Sum256(data)
		fmt.Print(hex.EncodeToString(sum[:]))
	case "same-args":
		if sep+3 < len(os.Args) && os.Args[sep+2] == os.Args[sep+3] {
			fmt.Print("same")
		} else {
			fmt.Print("different")
		}
	case "empty":
		fmt.Print(" \n\t")
	case "huge":
		_, _ = os.Stdout.Write([]byte(strings.Repeat("x", maxCommandStdout+1)))
	case "fail":
		fmt.Fprint(os.Stderr, "something went wrong")
		os.Exit(3)
	case "sleep":
		time.Sleep(10 * time.Second)
		fmt.Print("late result")
	default:
		fmt.Fprintln(os.Stderr, "helper: unknown mode", mode)
		os.Exit(2)
	}
	os.Exit(0)
}

// helperArgs builds an executable argument list for the test binary itself.
func helperArgs(mode string, extra ...string) []string {
	args := []string{"-test.run=^TestCommandHelperProcess$", "--", mode, "{audio}"}
	return append(args, extra...)
}

func enableCommandHelper(t *testing.T) {
	t.Helper()
	t.Setenv("VOICE_HELPER_PROCESS", "1")
}

func newCommandManager(t *testing.T, mode string, timeoutSeconds int, extra ...string) (*Manager, Config) {
	t.Helper()
	cfg := Config{
		Mode:           ModeCommand,
		Command:        os.Args[0],
		Args:           helperArgs(mode, extra...),
		TimeoutSeconds: timeoutSeconds,
		DataDir:        t.TempDir(),
	}
	m, err := NewManager(cfg)
	if err != nil {
		t.Fatalf("NewManager(command): %v", err)
	}
	return m, cfg
}

func TestCommandProviderTranscribesStdoutAndDeletesTempWAV(t *testing.T) {
	enableCommandHelper(t)
	logPath := filepath.Join(t.TempDir(), "audio-path.txt")
	t.Setenv("VOICE_HELPER_LOG", logPath)

	m, _ := newCommandManager(t, "echo", 30)
	wav := testSpeechWAV()
	text, err := m.TranscribeWAV(context.Background(), wav)
	if err != nil {
		t.Fatalf("TranscribeWAV: %v", err)
	}
	if text != "你好，世界" {
		t.Fatalf("transcript = %q, want %q", text, "你好，世界")
	}
	rawPath, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("helper did not record the audio path: %v", err)
	}
	audioPath := strings.TrimSpace(string(rawPath))
	if audioPath == "" || !strings.HasSuffix(strings.ToLower(audioPath), ".wav") {
		t.Fatalf("helper got unexpected audio path %q", audioPath)
	}
	if _, err := os.Stat(audioPath); !os.IsNotExist(err) {
		t.Fatalf("temporary WAV still exists after transcription: %v", err)
	}
}

func TestCommandProviderWritesExactWAVBytes(t *testing.T) {
	enableCommandHelper(t)
	m, _ := newCommandManager(t, "sha", 30)
	wav := testSpeechWAV()
	text, err := m.TranscribeWAV(context.Background(), wav)
	if err != nil {
		t.Fatalf("TranscribeWAV: %v", err)
	}
	if want := sha256Hex(wav); text != want {
		t.Fatalf("command saw different bytes than the caller passed: sha %q, want %q", text, want)
	}
}

func TestCommandProviderReplacesEveryAudioPlaceholder(t *testing.T) {
	enableCommandHelper(t)
	m, _ := newCommandManager(t, "same-args", 30, "{audio}")
	text, err := m.TranscribeWAV(context.Background(), testSpeechWAV())
	if err != nil {
		t.Fatalf("TranscribeWAV: %v", err)
	}
	if text != "same" {
		t.Fatalf("both template positions should resolve to the same WAV: got %q", text)
	}
}

func TestCommandProviderTrimsBOMAndWhitespace(t *testing.T) {
	enableCommandHelper(t)
	m, _ := newCommandManager(t, "bom", 30)
	text, err := m.TranscribeWAV(context.Background(), testSpeechWAV())
	if err != nil {
		t.Fatalf("TranscribeWAV: %v", err)
	}
	if text != "带 BOM 的结果" {
		t.Fatalf("transcript = %q, want BOM and whitespace trimmed", text)
	}
}

func TestCommandProviderRejectsEmptyAudio(t *testing.T) {
	m, _ := newCommandManager(t, "echo", 30)
	_, err := m.TranscribeWAV(context.Background(), nil)
	if !errors.Is(err, ErrInvalidWAV) {
		t.Fatalf("empty audio error = %v, want ErrInvalidWAV", err)
	}
	_, err = m.TranscribeWAV(context.Background(), make([]byte, MaxWAVBytes+1))
	if !errors.Is(err, ErrInvalidWAV) {
		t.Fatalf("oversized audio error = %v, want ErrInvalidWAV", err)
	}
}

func TestCommandProviderErrors(t *testing.T) {
	enableCommandHelper(t)
	ctx := context.Background()
	wav := testSpeechWAV()

	t.Run("empty stdout", func(t *testing.T) {
		m, _ := newCommandManager(t, "empty", 30)
		_, err := m.TranscribeWAV(ctx, wav)
		if !errors.Is(err, ErrNoOutput) {
			t.Fatalf("error = %v, want ErrNoOutput", err)
		}
	})

	t.Run("non-zero exit includes stderr", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "audio-path.txt")
		t.Setenv("VOICE_HELPER_LOG", logPath)
		m, _ := newCommandManager(t, "fail", 30)
		_, err := m.TranscribeWAV(ctx, wav)
		if err == nil {
			t.Fatal("a failing command must return an error")
		}
		if !strings.Contains(err.Error(), "something went wrong") {
			t.Fatalf("error %q does not include stderr diagnostics", err)
		}
		if errors.Is(err, ErrNoOutput) || errors.Is(err, ErrTimeout) {
			t.Fatalf("error %v misclassified a non-zero exit", err)
		}
		rawPath, readErr := os.ReadFile(logPath)
		if readErr != nil {
			t.Fatalf("helper did not record the audio path: %v", readErr)
		}
		if _, statErr := os.Stat(strings.TrimSpace(string(rawPath))); !os.IsNotExist(statErr) {
			t.Fatalf("temporary WAV still exists after a failed command: %v", statErr)
		}
	})

	t.Run("stdout over limit", func(t *testing.T) {
		m, _ := newCommandManager(t, "huge", 30)
		_, err := m.TranscribeWAV(ctx, wav)
		if !errors.Is(err, ErrOutputTooLarge) {
			t.Fatalf("error = %v, want ErrOutputTooLarge", err)
		}
	})

	t.Run("missing executable", func(t *testing.T) {
		m, err := NewManager(Config{
			Mode:    ModeCommand,
			Command: filepath.Join(t.TempDir(), "definitely-not-an-asr.exe"),
			Args:    []string{"{audio}"},
			DataDir: t.TempDir(),
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		if _, err := m.TranscribeWAV(ctx, wav); err == nil {
			t.Fatal("missing executable must return an error")
		}
	})
}

func TestCommandProviderTimeoutAndCancellation(t *testing.T) {
	enableCommandHelper(t)
	ctx := context.Background()
	wav := testSpeechWAV()

	t.Run("provider timeout kills command and removes temp file", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "audio-path.txt")
		t.Setenv("VOICE_HELPER_LOG", logPath)
		p := &commandProvider{
			command: os.Args[0],
			args:    helperArgs("sleep"),
			timeout: 150 * time.Millisecond,
		}
		start := time.Now()
		_, err := p.Transcribe(ctx, wav)
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("error = %v, want ErrTimeout", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("timeout took %s, command was probably not killed", elapsed)
		}
		rawPath, readErr := os.ReadFile(logPath)
		if readErr != nil {
			t.Fatalf("helper did not record the audio path: %v", readErr)
		}
		if _, statErr := os.Stat(strings.TrimSpace(string(rawPath))); !os.IsNotExist(statErr) {
			t.Fatalf("temporary WAV still exists after timeout: %v", statErr)
		}
	})

	t.Run("parent cancellation returns context.Canceled", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "audio-path.txt")
		t.Setenv("VOICE_HELPER_LOG", logPath)
		runCtx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(150*time.Millisecond, cancel)
		p := &commandProvider{
			command: os.Args[0],
			args:    helperArgs("sleep"),
			timeout: 30 * time.Second,
		}
		_, err := p.Transcribe(runCtx, wav)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		rawPath, readErr := os.ReadFile(logPath)
		if readErr != nil {
			t.Fatalf("helper did not record the audio path: %v", readErr)
		}
		if _, statErr := os.Stat(strings.TrimSpace(string(rawPath))); !os.IsNotExist(statErr) {
			t.Fatalf("temporary WAV still exists after cancellation: %v", statErr)
		}
	})

	t.Run("manager timeout_seconds reaches provider", func(t *testing.T) {
		m, _ := newCommandManager(t, "sleep", 1)
		start := time.Now()
		_, err := m.TranscribeWAV(ctx, wav)
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("error = %v, want ErrTimeout", err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("manager timeout took %s", elapsed)
		}
	})
}

func TestCappedBufferKeepsLimitAndFlagsTruncation(t *testing.T) {
	b := &cappedBuffer{limit: 5}
	if n, err := b.Write([]byte("abc")); err != nil || n != 3 {
		t.Fatalf("first write = %d, %v", n, err)
	}
	if n, err := b.Write([]byte("defg")); err != nil || n != 4 {
		t.Fatalf("overflow write = %d, %v", n, err)
	}
	if b.String() != "abcde" {
		t.Fatalf("buffer = %q, want first 5 bytes", b.String())
	}
	if !b.truncated {
		t.Fatal("truncation was not flagged")
	}
	exact := &cappedBuffer{limit: 3}
	_, _ = exact.Write([]byte("xyz"))
	if exact.truncated {
		t.Fatal("a write exactly at the limit must not be flagged as truncated")
	}
}
