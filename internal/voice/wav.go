package voice

import (
	"encoding/binary"
	"fmt"
)

// MaxWAVBytes bounds the WAV input accepted by DecodeWAV and the providers.
// 32 MiB is roughly three minutes of 48 kHz stereo 16-bit audio.
const MaxWAVBytes = 32 << 20

const (
	minWAVSampleRate = 4000
	maxWAVSampleRate = 384000
)

// Wave is decoded linear PCM: one or two channels of float samples in [-1, 1).
// Channels always have the same length.
type Wave struct {
	SampleRate int
	Channels   [][]float32
}

// DecodeWAV parses a RIFF/WAVE file containing 16-bit PCM. Mono and stereo
// files at 4 kHz–384 kHz are accepted; sample data must be complete and
// frame-aligned. Extra RIFF chunks (LIST, JUNK, fact, ...) are skipped.
//
// DecodeWAV does not modify data and does not resample. Use the Manager (or
// preprocessWave internally) to obtain the 16 kHz mono stream the recognizer
// expects.
func DecodeWAV(data []byte) (Wave, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return Wave{}, fmt.Errorf("%w: 缺少 RIFF/WAVE 头", ErrInvalidWAV)
	}
	if len(data) > MaxWAVBytes {
		return Wave{}, fmt.Errorf("%w: 录音超过 %d 字节上限", ErrInvalidWAV, MaxWAVBytes)
	}

	var (
		haveFmt  bool
		haveData bool
		format   uint16
		channels uint16
		rate     uint32
		bits     uint16
		pcm      []byte
	)
	for at := 12; at+8 <= len(data); {
		id := string(data[at : at+4])
		size := int(binary.LittleEndian.Uint32(data[at+4 : at+8]))
		start := at + 8
		if size < 0 || size > len(data)-start {
			return Wave{}, fmt.Errorf("%w: 区块 %q 数据截断", ErrInvalidWAV, id)
		}
		chunk := data[start : start+size]
		switch id {
		case "fmt ":
			if len(chunk) < 16 {
				return Wave{}, fmt.Errorf("%w: fmt 区块长度不足", ErrInvalidWAV)
			}
			format = binary.LittleEndian.Uint16(chunk[0:2])
			channels = binary.LittleEndian.Uint16(chunk[2:4])
			rate = binary.LittleEndian.Uint32(chunk[4:8])
			bits = binary.LittleEndian.Uint16(chunk[14:16])
			haveFmt = true
		case "data":
			pcm = chunk
			haveData = true
		}
		at = start + size
		if size%2 == 1 { // RIFF chunks are word aligned.
			at++
		}
	}
	if !haveFmt {
		return Wave{}, fmt.Errorf("%w: 缺少 fmt 区块", ErrInvalidWAV)
	}
	if format != 1 || (channels != 1 && channels != 2) || bits != 16 {
		return Wave{}, fmt.Errorf("%w: 仅支持 16 位 PCM 单声道或双声道", ErrInvalidWAV)
	}
	if rate < minWAVSampleRate || rate > maxWAVSampleRate {
		return Wave{}, fmt.Errorf("%w: 不支持的采样率 %d Hz", ErrInvalidWAV, rate)
	}
	if !haveData || len(pcm) < 2 {
		return Wave{}, fmt.Errorf("%w: 缺少音频采样", ErrInvalidWAV)
	}
	channelCount := int(channels)
	frameBytes := channelCount * 2
	if len(pcm)%frameBytes != 0 {
		return Wave{}, fmt.Errorf("%w: 采样数据不是完整帧", ErrInvalidWAV)
	}

	frames := len(pcm) / frameBytes
	wave := Wave{SampleRate: int(rate), Channels: make([][]float32, channelCount)}
	for c := range wave.Channels {
		wave.Channels[c] = make([]float32, frames)
	}
	for i := 0; i < frames; i++ {
		for c := 0; c < channelCount; c++ {
			off := (i*channelCount + c) * 2
			sample := int16(binary.LittleEndian.Uint16(pcm[off : off+2]))
			wave.Channels[c][i] = float32(sample) / 32768
		}
	}
	return wave, nil
}
