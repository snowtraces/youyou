package voice

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

func TestDecodeWAVMonoSamplesAndInputImmutability(t *testing.T) {
	wav := buildWAV(48000, [][]int16{{-32768, -16384, 0, 16384, 32767}})
	original := append([]byte(nil), wav...)
	wave, err := DecodeWAV(wav)
	if err != nil {
		t.Fatalf("DecodeWAV: %v", err)
	}
	if wave.SampleRate != 48000 {
		t.Fatalf("SampleRate = %d, want 48000", wave.SampleRate)
	}
	if len(wave.Channels) != 1 || len(wave.Channels[0]) != 5 {
		t.Fatalf("decoded shape = %d channels, first length %d", len(wave.Channels), len(wave.Channels[0]))
	}
	want := []float32{-1, -0.5, 0, 0.5, 32767.0 / 32768.0}
	for i, w := range want {
		if diff := math.Abs(float64(wave.Channels[0][i] - w)); diff > 1e-6 {
			t.Fatalf("sample[%d] = %v, want %v (diff %v)", i, wave.Channels[0][i], w, diff)
		}
	}
	if !bytes.Equal(wav, original) {
		t.Fatal("DecodeWAV modified its input buffer")
	}
	// The returned samples must not alias the input WAV bytes.
	wave.Channels[0][0] = 99
	if !bytes.Equal(wav, original) {
		t.Fatal("mutating decoded samples changed the input buffer")
	}
}

func TestDecodeWAVStereoDeinterleavesChannels(t *testing.T) {
	left := []int16{100, 200, 300}
	right := []int16{-100, -200, -300}
	wav := buildWAV(44100, [][]int16{left, right})
	wave, err := DecodeWAV(wav)
	if err != nil {
		t.Fatalf("DecodeWAV: %v", err)
	}
	if wave.SampleRate != 44100 {
		t.Fatalf("SampleRate = %d, want 44100", wave.SampleRate)
	}
	if len(wave.Channels) != 2 {
		t.Fatalf("channels = %d, want 2", len(wave.Channels))
	}
	for i := range left {
		if got, want := wave.Channels[0][i], float32(left[i])/32768; got != want {
			t.Fatalf("left[%d] = %v, want %v", i, got, want)
		}
		if got, want := wave.Channels[1][i], float32(right[i])/32768; got != want {
			t.Fatalf("right[%d] = %v, want %v", i, got, want)
		}
	}
}

func TestDecodeWAVSkipsExtraChunksAndOddPadding(t *testing.T) {
	base := buildWAV(16000, [][]int16{{1, -2, 3, -4}})
	wav := insertWAVChunks(t, base,
		struct {
			id      string
			payload []byte
		}{id: "JUNK", payload: []byte{1, 2, 3}},
		struct {
			id      string
			payload []byte
		}{id: "LIST", payload: []byte("INFOsome metadata")},
	)
	wave, err := DecodeWAV(wav)
	if err != nil {
		t.Fatalf("DecodeWAV with extra chunks: %v", err)
	}
	if len(wave.Channels) != 1 || len(wave.Channels[0]) != 4 {
		t.Fatalf("decoded %d channels, length %d", len(wave.Channels), len(wave.Channels[0]))
	}
	for i, want := range []int16{1, -2, 3, -4} {
		if got := wave.Channels[0][i]; got != float32(want)/32768 {
			t.Fatalf("sample[%d] = %v, want %v", i, got, float32(want)/32768)
		}
	}
}

func TestDecodeWAVRejectsInvalidInputs(t *testing.T) {
	canonical := buildWAV(16000, [][]int16{{1, 2, 3, 4, 5, 6, 7, 8}})
	mutate := func(fn func([]byte) []byte) []byte {
		cp := append([]byte(nil), canonical...)
		return fn(cp)
	}
	setDataSize := func(wav []byte, size uint32) []byte {
		binary.LittleEndian.PutUint32(wav[40:44], size)
		return wav
	}
	cases := []struct {
		name string
		wav  []byte
	}{
		{name: "empty", wav: nil},
		{name: "not RIFF", wav: []byte("this is not a wav file at all")},
		{name: "missing WAVE magic", wav: mutate(func(w []byte) []byte { copy(w[8:12], "AVI "); return w })},
		{name: "missing fmt chunk", wav: mutate(func(w []byte) []byte { copy(w[12:16], "JUNK"); return w })},
		{name: "missing data chunk", wav: mutate(func(w []byte) []byte { copy(w[36:40], "JUNK"); return w })},
		{name: "8-bit PCM", wav: mutate(func(w []byte) []byte { binary.LittleEndian.PutUint16(w[34:36], 8); return w })},
		{name: "24-bit PCM", wav: mutate(func(w []byte) []byte { binary.LittleEndian.PutUint16(w[34:36], 24); return w })},
		{name: "float format", wav: mutate(func(w []byte) []byte { binary.LittleEndian.PutUint16(w[20:22], 3); return w })},
		{name: "zero channels", wav: mutate(func(w []byte) []byte { binary.LittleEndian.PutUint16(w[22:24], 0); return w })},
		{name: "three channels", wav: mutate(func(w []byte) []byte { binary.LittleEndian.PutUint16(w[22:24], 3); return w })},
		{name: "zero sample rate", wav: mutate(func(w []byte) []byte { binary.LittleEndian.PutUint32(w[24:28], 0); return w })},
		{name: "sample rate too low", wav: mutate(func(w []byte) []byte { binary.LittleEndian.PutUint32(w[24:28], 3999); return w })},
		{name: "sample rate too high", wav: mutate(func(w []byte) []byte { binary.LittleEndian.PutUint32(w[24:28], 384001); return w })},
		{name: "empty data", wav: mutate(func(w []byte) []byte { return setDataSize(w[:44], 0) })},
		{name: "odd data size", wav: mutate(func(w []byte) []byte { return setDataSize(w, uint32(len(w)-45)) })},
		{name: "truncated data", wav: canonical[:len(canonical)-3]},
		{name: "data size beyond file", wav: mutate(func(w []byte) []byte { return setDataSize(w, 1<<20) })},
		{name: "stereo misaligned frames", wav: func() []byte {
			w := buildWAV(16000, [][]int16{{1, 2, 3}, {4, 5, 6}})
			return setDataSize(w, 10) // 10 bytes is even but not a whole 4-byte stereo frame
		}()},
		{name: "too large", wav: func() []byte {
			w := make([]byte, MaxWAVBytes+1)
			copy(w, canonical)
			return w
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeWAV(tc.wav)
			if err == nil {
				t.Fatal("DecodeWAV accepted invalid input")
			}
			if !errors.Is(err, ErrInvalidWAV) {
				t.Fatalf("error %v does not wrap ErrInvalidWAV", err)
			}
		})
	}
}

func TestDecodeWAVAcceptsSampleRateBounds(t *testing.T) {
	for _, rate := range []int{4000, 384000} {
		wave, err := DecodeWAV(buildWAV(rate, [][]int16{{1, 2}}))
		if err != nil {
			t.Fatalf("rate %d rejected: %v", rate, err)
		}
		if wave.SampleRate != rate {
			t.Fatalf("SampleRate = %d, want %d", wave.SampleRate, rate)
		}
	}
}
