//go:build !windows

package voice

import "context"

func checkSenseVoiceSupport() error {
	return ErrUnsupported
}

func recognizeSenseVoice(context.Context, *assetStore, []float32) (string, error) {
	return "", ErrUnsupported
}
