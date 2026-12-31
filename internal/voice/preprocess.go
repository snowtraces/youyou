package voice

import "math"

const (
	// recognizerSampleRate is the only sample rate SenseVoice consumes.
	recognizerSampleRate = 16000
	// targetRMS is about -20 dBFS, the level quiet speech is lifted towards.
	targetRMS = 0.10
	// maxGain limits the compensation to about +24 dB, so very low level noise
	// is not turned into loud "speech".
	maxGain = 16.0
	// peakLimit leaves about -0.35 dBFS of headroom for 16-bit PCM output.
	peakLimit = 0.96
	// minActiveRMS is the absolute floor below which nothing is boosted. Quiet
	// room noise is usually below -60 dBFS.
	minActiveRMS = 0.0005
	// highPassHz removes DC offset and microphone rumble below speech pitch.
	highPassHz = 30.0

	resampleHalfWidth = 24
	resamplePhases    = 1024
	// resampleCutoff is the anti-alias low-pass cutoff as a fraction of Nyquist.
	resampleCutoff = 0.90
)

// preprocessWave converts a decoded recording into the 16 kHz mono float stream
// expected by SenseVoice:
//
//  1. Every channel gets DC removal and a 30 Hz first-order high-pass at the
//     original sample rate.
//  2. Every channel is resampled to 16 kHz with band-limited Hann-windowed sinc
//     interpolation, so downsampling does not fold high frequency noise into
//     the speech band.
//  3. Stereo channels (already bypassing browser AEC/NS/AGC) are averaged into
//     one mono channel. The spatial filtering experiment from Copywhere is not
//     carried over.
//  4. Speech-active frames below the target level are amplified with a static
//     gain; peak headroom is preserved and normal-loudness audio is left alone.
//
// The input Wave is never modified.
func preprocessWave(wave Wave) []float32 {
	if len(wave.Channels) == 0 || wave.SampleRate <= 0 {
		return nil
	}
	// Copy every channel before filtering so the caller's decoded data stays
	// intact. Use the shortest channel length defensively.
	n := len(wave.Channels[0])
	for _, ch := range wave.Channels[1:] {
		if len(ch) < n {
			n = len(ch)
		}
	}
	if n == 0 {
		return nil
	}
	resampled := make([][]float32, 0, len(wave.Channels))
	for _, ch := range wave.Channels {
		work := append([]float32(nil), ch[:n]...)
		removeLowFrequency(work, wave.SampleRate)
		resampled = append(resampled, resampleTo16k(work, wave.SampleRate))
	}
	if len(resampled) == 0 {
		return nil
	}
	mixed := resampled[0]
	if len(resampled) > 1 {
		outLen := len(resampled[0])
		for _, ch := range resampled[1:] {
			if len(ch) < outLen {
				outLen = len(ch)
			}
		}
		mixed = make([]float32, outLen)
		for _, ch := range resampled {
			for i := 0; i < outLen; i++ {
				mixed[i] += ch[i]
			}
		}
		scale := float32(1 / float64(len(resampled)))
		for i := range mixed {
			mixed[i] *= scale
		}
	}
	return normalizeLevel(mixed)
}

// removeLowFrequency subtracts the channel mean and then applies a one-pole
// high-pass (DC blocker) at highPassHz. Subtracting the mean first avoids a
// start-up transient that level normalization could mistake for quiet speech.
func removeLowFrequency(samples []float32, sampleRate int) {
	if len(samples) == 0 || sampleRate <= 0 {
		return
	}
	var mean float64
	for _, sample := range samples {
		mean += float64(sample)
	}
	mean /= float64(len(samples))
	for i := range samples {
		samples[i] = float32(float64(samples[i]) - mean)
	}
	r := math.Exp(-2 * math.Pi * highPassHz / float64(sampleRate))
	var prevIn, prevOut float64
	for i, sample := range samples {
		in := float64(sample)
		out := in - prevIn + r*prevOut
		prevIn = in
		prevOut = out
		samples[i] = float32(out)
	}
}

// resamplePCM resamples with a Hann-windowed sinc kernel. The cutoff follows
// the target Nyquist rate when downsampling, so frequencies above 8 kHz are
// filtered out instead of aliasing into the speech band.
func resamplePCM(samples []float32, fromRate, toRate int) []float32 {
	if len(samples) == 0 {
		return nil
	}
	if fromRate == toRate {
		return append([]float32(nil), samples...)
	}
	if fromRate <= 0 || toRate <= 0 {
		return nil
	}

	ratio := float64(toRate) / float64(fromRate)
	outLen := int(math.Round(float64(len(samples)) * ratio))
	if outLen < 1 {
		outLen = 1
	}
	kernel := newResampleKernel(ratio)
	taps := kernel.taps
	radius := kernel.halfWidth
	out := make([]float32, outLen)
	for i := range out {
		pos := float64(i) / ratio
		base := int(math.Floor(pos))
		frac := pos - float64(base)
		phase := int(frac*resamplePhases + 0.5)
		if phase >= resamplePhases {
			phase = 0
			base++
		}
		weights := kernel.weights[phase*taps : (phase+1)*taps]
		var sum float64
		for k := -radius; k <= radius; k++ {
			idx := base + k
			if idx < 0 || idx >= len(samples) {
				continue
			}
			sum += float64(samples[idx]) * float64(weights[k+radius])
		}
		out[i] = float32(sum)
	}
	return out
}

func resampleTo16k(samples []float32, sampleRate int) []float32 {
	return resamplePCM(samples, sampleRate, recognizerSampleRate)
}

type resampleKernel struct {
	halfWidth int
	taps      int
	weights   []float32
}

func newResampleKernel(ratio float64) resampleKernel {
	// ratio = output rate / input rate; only downsampling lowers the cutoff.
	cutoff := resampleCutoff * math.Min(1, ratio)
	radius := resampleHalfWidth
	taps := radius*2 + 1
	weights := make([]float32, resamplePhases*taps)
	for phase := 0; phase < resamplePhases; phase++ {
		frac := float64(phase) / float64(resamplePhases)
		row := weights[phase*taps : (phase+1)*taps]
		var sum float64
		for k := -radius; k <= radius; k++ {
			t := float64(k) - frac
			v := 0.0
			if t > -float64(radius) && t < float64(radius) {
				arg := math.Pi * cutoff * t
				sinc := 1.0
				if arg != 0 {
					sinc = math.Sin(arg) / arg
				}
				window := 0.5 * (1 + math.Cos(math.Pi*t/float64(radius)))
				v = cutoff * sinc * window
			}
			row[k+radius] = float32(v)
			sum += v
		}
		for j := range row {
			row[j] = float32(float64(row[j]) / sum)
		}
	}
	return resampleKernel{halfWidth: radius, taps: taps, weights: weights}
}

// normalizeLevel applies a static gain derived from speech-like frames (those
// within about -12 dB of the loudest frame). It never attenuates, never boosts
// below the absolute floor, caps boost at maxGain and prevents clipping by
// limiting the gain to peakLimit/peak. Digital silence stays silent.
//
// samples are modified in place and returned.
func normalizeLevel(samples []float32) []float32 {
	if len(samples) == 0 {
		return samples
	}
	const frameSize = recognizerSampleRate / 50 // 20 ms
	frames := (len(samples) + frameSize - 1) / frameSize
	frameRMS := make([]float64, 0, frames)
	maxFrameRMS := 0.0
	for start := 0; start < len(samples); start += frameSize {
		end := start + frameSize
		if end > len(samples) {
			end = len(samples)
		}
		var sum float64
		for _, sample := range samples[start:end] {
			sum += float64(sample) * float64(sample)
		}
		rms := math.Sqrt(sum / float64(end-start))
		frameRMS = append(frameRMS, rms)
		if rms > maxFrameRMS {
			maxFrameRMS = rms
		}
	}
	if maxFrameRMS < minActiveRMS {
		return samples
	}

	activeThreshold := math.Max(minActiveRMS, maxFrameRMS*0.25)
	var energy float64
	var activeSamples int
	for i, start := 0, 0; start < len(samples); i, start = i+1, start+frameSize {
		if frameRMS[i] < activeThreshold {
			continue
		}
		end := start + frameSize
		if end > len(samples) {
			end = len(samples)
		}
		for _, sample := range samples[start:end] {
			energy += float64(sample) * float64(sample)
		}
		activeSamples += end - start
	}
	if activeSamples == 0 {
		return samples
	}
	activeRMS := math.Sqrt(energy / float64(activeSamples))
	if activeRMS >= targetRMS {
		return samples
	}
	gain := math.Min(targetRMS/activeRMS, maxGain)
	peak := 0.0
	for _, sample := range samples {
		if v := math.Abs(float64(sample)); v > peak {
			peak = v
		}
	}
	if peak > 0 {
		gain = math.Min(gain, peakLimit/peak)
	}
	if gain <= 1 {
		return samples
	}
	for i := range samples {
		samples[i] = float32(float64(samples[i]) * gain)
	}
	return samples
}
