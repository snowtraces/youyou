package voice

import (
	"context"
	"fmt"
	"strings"
)

// senseVoiceProvider implements Provider for the local SenseVoice model. The
// asset store is shared with the Manager so switching away and back to
// SenseVoice keeps the hash cache and the preparation lock.
type senseVoiceProvider struct {
	assets *assetStore
}

// Prepare downloads and verifies anything missing from the SenseVoice resource
// set. It reports progress per resource through progress, which may be nil.
func (p *senseVoiceProvider) Prepare(ctx context.Context, progress func(Progress)) error {
	if err := checkSenseVoiceSupport(); err != nil {
		return err
	}
	return p.assets.prepare(ctx, progress)
}

// Transcribe validates the WAV, makes sure the resources are present (fetching
// them silently when needed), preprocesses the audio into 16 kHz mono, and runs
// SenseVoice in-process. Audio never leaves the machine.
func (p *senseVoiceProvider) Transcribe(ctx context.Context, wav []byte) (string, error) {
	if err := checkSenseVoiceSupport(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	wave, err := DecodeWAV(wav)
	if err != nil {
		return "", err
	}
	if len(wave.Channels) == 0 || len(wave.Channels[0]) == 0 {
		return "", fmt.Errorf("%w: 录音为空", ErrInvalidWAV)
	}

	status := p.assets.status()
	if !status.ModelReady || !status.RuntimeReady {
		if err := p.assets.prepare(ctx, nil); err != nil {
			return "", fmt.Errorf("准备 SenseVoice 资源失败: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	samples := preprocessWave(wave)
	if len(samples) == 0 {
		return "", fmt.Errorf("%w: 录音为空", ErrInvalidWAV)
	}
	text, err := recognizeSenseVoice(ctx, p.assets, samples)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(text), nil
}
