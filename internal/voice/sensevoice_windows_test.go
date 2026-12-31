//go:build windows

package voice

import (
	"errors"
	"runtime"
	"testing"
)

// TestSenseVoiceConfigLayoutMatchesV1138 guards the hand-maintained C struct
// offsets. The values were checked against sherpa-onnx/c-api/c-api.h at tag
// v1.13.8 on x64; a mismatch here would make the recognizer read garbage.
func TestSenseVoiceConfigLayoutMatchesV1138(t *testing.T) {
	wantOffsets := []struct {
		name string
		got  int
		want int
	}{
		{"feat_config.sample_rate", cfgFeatSampleRate, 0},
		{"feat_config.feature_dim", cfgFeatFeatureDim, 4},
		{"model_config.tokens", cfgModelTokens, 104},
		{"model_config.num_threads", cfgModelNumThreads, 112},
		{"model_config.provider", cfgModelProvider, 120},
		{"model_config.sense_voice.model", cfgSenseVoiceModel, 160},
		{"model_config.sense_voice.language", cfgSenseVoiceLanguage, 168},
		{"model_config.sense_voice.use_itn", cfgSenseVoiceUseITN, 176},
	}
	for _, tc := range wantOffsets {
		if tc.got != tc.want {
			t.Errorf("%s offset = %d, want %d for sherpa-onnx v1.13.8 x64", tc.name, tc.got, tc.want)
		}
	}
	// Confirmed sizeof(SherpaOnnxOfflineRecognizerConfig) for v1.13.8 x64 is
	// well below the zero-padded buffer (the buffer intentionally matches the
	// verified 608-byte Copywhere allocation).
	if offlineRecognizerConfigSize < 280 {
		t.Fatalf("config buffer = %d bytes, want at least 280 for v1.13.8 x64", offlineRecognizerConfigSize)
	}
	for _, offset := range []int{cfgModelTokens, cfgModelProvider, cfgSenseVoiceModel, cfgSenseVoiceLanguage} {
		if offset%8 != 0 || offset+8 > offlineRecognizerConfigSize {
			t.Errorf("pointer field offset %d is misaligned or outside the buffer", offset)
		}
	}
	for _, offset := range []int{cfgFeatSampleRate, cfgFeatFeatureDim, cfgModelNumThreads, cfgSenseVoiceUseITN} {
		if offset%4 != 0 || offset+4 > offlineRecognizerConfigSize {
			t.Errorf("int32 field offset %d is misaligned or outside the buffer", offset)
		}
	}
}

func TestCheckSenseVoiceSupportOnCurrentArchitecture(t *testing.T) {
	err := checkSenseVoiceSupport()
	if runtime.GOARCH == "amd64" {
		if err != nil {
			t.Fatalf("windows/amd64 should be supported: %v", err)
		}
		return
	}
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-amd64 support check = %v, want ErrUnsupported", err)
	}
}
