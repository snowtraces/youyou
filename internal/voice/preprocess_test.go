package voice

import (
	"math"
	"testing"
)

func testSine(rate, hz int, amp float64, count int) []float32 {
	out := make([]float32, count)
	for i := range out {
		out[i] = float32(amp * math.Sin(2*math.Pi*float64(hz)*float64(i)/float64(rate)))
	}
	return out
}

func testRMS(samples []float32) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, sample := range samples {
		sum += float64(sample) * float64(sample)
	}
	return math.Sqrt(sum / float64(len(samples)))
}

func testPeak(samples []float32) float64 {
	peak := 0.0
	for _, sample := range samples {
		if v := math.Abs(float64(sample)); v > peak {
			peak = v
		}
	}
	return peak
}

// testSpeechLike builds quiet "speech": 220 Hz + 660 Hz harmonics with a
// syllable envelope (360 ms voiced, 240 ms pause).
func testSpeechLike(rate, count int, amp float64) []float32 {
	out := make([]float32, count)
	for i := range out {
		ms := i * 1000 / rate
		if ms%600 >= 360 {
			continue
		}
		t := float64(i) / float64(rate)
		envelope := 0.55 + 0.45*math.Sin(2*math.Pi*3.1*t)
		wave := 0.7*math.Sin(2*math.Pi*220*t) + 0.3*math.Sin(2*math.Pi*660*t)
		out[i] = float32(amp * envelope * wave)
	}
	return out
}

func TestResampleTo16kPreservesDurationAndPassband(t *testing.T) {
	for _, tc := range []struct {
		name string
		rate int
	}{
		{name: "48000", rate: 48000},
		{name: "44100", rate: 44100},
		{name: "32000", rate: 32000},
		{name: "96000", rate: 96000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seconds := 2
			in := testSine(tc.rate, 1000, 0.2, tc.rate*seconds)
			got := resampleTo16k(in, tc.rate)
			if want := 16000 * seconds; len(got) != want {
				t.Fatalf("resampled length = %d, want %d", len(got), want)
			}
			ratio := testRMS(got) / testRMS(in)
			if ratio < 0.96 || ratio > 1.04 {
				t.Fatalf("1 kHz passband gain = %.4f, want close to 1", ratio)
			}
		})
	}
}

func TestResampleTo16kAttenuatesAboveNyquistBeforeDecimation(t *testing.T) {
	// Naive decimation of 48 kHz would fold 10 kHz to 6 kHz inside the speech
	// band. Band-limited resampling must suppress it instead.
	in := testSine(48000, 10000, 0.5, 48000)
	got := resampleTo16k(in, 48000)
	ratio := testRMS(got) / testRMS(in)
	if ratio > 0.01 {
		t.Fatalf("10 kHz aliasing residual is %.2f%% of input (want < 1%%)", ratio*100)
	}
}

func TestResampleTo16kCopies16kInputAndHandlesTinyInput(t *testing.T) {
	in := testSpeechLike(16000, 16000, 0.01)
	got := resampleTo16k(in, 16000)
	if len(got) != len(in) {
		t.Fatalf("16 kHz input length changed: %d != %d", len(got), len(in))
	}
	for i := range in {
		if got[i] != in[i] {
			t.Fatalf("16 kHz sample[%d] changed: %v != %v", i, got[i], in[i])
		}
	}
	got[0] = 99
	if in[0] == 99 {
		t.Fatal("resample returned a slice sharing the caller's backing array")
	}
	tiny := resampleTo16k([]float32{0.25}, 96000)
	if len(tiny) != 1 {
		t.Fatalf("tiny resampled length = %d, want 1", len(tiny))
	}
	if peak := testPeak(tiny); math.IsNaN(peak) || peak <= 0 || peak > 0.25 {
		t.Fatalf("tiny resampled peak = %v, want finite in (0, 0.25]", peak)
	}
}

func TestPreprocessWaveRemovesDCOffset(t *testing.T) {
	in := make([]float32, 16000)
	for i := range in {
		in[i] = 0.2
	}
	out := preprocessWave(Wave{SampleRate: 16000, Channels: [][]float32{in}})
	if len(out) != 16000 {
		t.Fatalf("output length = %d, want 16000", len(out))
	}
	if peak := testPeak(out); peak > 0.002 {
		t.Fatalf("DC offset residual peak = %.5f, want near 0", peak)
	}
}

func TestNormalizeLevelBoostsQuietSpeechWithPeakProtection(t *testing.T) {
	in := testSpeechLike(16000, 16000, 0.006)
	before := testRMS(in)
	if before > 0.01 {
		t.Fatalf("fixture is not quiet enough: RMS=%.4f", before)
	}
	got := normalizeLevel(in)
	after := testRMS(got)
	if after < before*6 {
		t.Fatalf("quiet speech not boosted enough: %.5f -> %.5f", before, after)
	}
	if peak := testPeak(got); peak > peakLimit+1e-6 {
		t.Fatalf("normalized peak = %.4f exceeds %.2f", peak, peakLimit)
	}
}

func TestNormalizeLevelLeavesSilenceAndLowNoiseAlone(t *testing.T) {
	silence := make([]float32, 16000)
	if peak := testPeak(normalizeLevel(silence)); peak != 0 {
		t.Fatalf("digital silence was amplified: peak=%v", peak)
	}
	noise := testSine(16000, 440, 0.0004, 16000)
	before := testRMS(noise)
	if after := testRMS(normalizeLevel(noise)); math.Abs(after-before) > 1e-9 {
		t.Fatalf("sub-threshold noise changed: %.6f -> %.6f", before, after)
	}
}

func TestNormalizeLevelCapsBoostAndProtectsPeak(t *testing.T) {
	quietSine := testSine(16000, 440, 0.001, 16000)
	before := testRMS(quietSine)
	ratio := testRMS(normalizeLevel(quietSine)) / before
	if ratio < maxGain-0.01 || ratio > maxGain+0.01 {
		t.Fatalf("boost = %.2f, want capped at %.0fx", ratio, maxGain)
	}

	spiky := testSpeechLike(16000, 16000, 0.01)
	spiky[8000] = 0.9
	inPeak := testPeak(spiky)
	got := normalizeLevel(spiky)
	if peak := testPeak(got); peak > peakLimit+1e-6 {
		t.Fatalf("spike-protected peak = %.4f exceeds %.2f", peak, peakLimit)
	}
	if ratio := testPeak(got) / inPeak; ratio > peakLimit/inPeak+0.01 {
		t.Fatalf("peak protection failed: input peak %.3f, output peak %.3f", inPeak, testPeak(got))
	}
}

func TestNormalizeLevelDoesNotAttenuateNormalLoudness(t *testing.T) {
	loud := testSine(16000, 440, 0.8, 16000)
	before := testRMS(loud)
	got := normalizeLevel(loud)
	if peak := testPeak(got); peak > peakLimit+1e-6 {
		t.Fatalf("normal loudness signal clipped: peak=%.4f", peak)
	}
	if after := testRMS(got); after < before*0.999 {
		t.Fatalf("normal loudness signal was attenuated: %.4f -> %.4f", before, after)
	}
}

func TestPreprocessWave48kQuietSpeechEndToEnd(t *testing.T) {
	seconds := 2
	in := testSpeechLike(48000, 48000*seconds, 0.006)
	originalFirst := in[0]
	out := preprocessWave(Wave{SampleRate: 48000, Channels: [][]float32{in}})
	if want := 16000 * seconds; len(out) != want {
		t.Fatalf("output length = %d, want %d (16 kHz mono)", len(out), want)
	}
	if in[0] != originalFirst {
		t.Fatal("preprocessWave modified the original recording slice")
	}
	if rms := testRMS(out); rms < 0.02 || rms < testRMS(in)*6 {
		t.Fatalf("48 kHz quiet input RMS after preprocessing = %.4f, want audible boost", rms)
	}
	if peak := testPeak(out); peak > peakLimit+1e-5 {
		t.Fatalf("preprocessed peak = %.4f exceeds %.2f", peak, peakLimit)
	}
}

func TestPreprocessWaveStereoAveragesChannelsAndRemovesDC(t *testing.T) {
	seconds := 1
	left := testSine(48000, 1000, 0.5, 48000*seconds)
	right := testSine(48000, 440, 0.25, 48000*seconds)
	leftBefore := append([]float32(nil), left...)
	rightBefore := append([]float32(nil), right...)

	stereo := preprocessWave(Wave{SampleRate: 48000, Channels: [][]float32{left, right}})
	if want := 16000 * seconds; len(stereo) != want {
		t.Fatalf("stereo output length = %d, want %d", len(stereo), want)
	}
	monoLeft := preprocessWave(Wave{SampleRate: 48000, Channels: [][]float32{left}})
	monoRight := preprocessWave(Wave{SampleRate: 48000, Channels: [][]float32{right}})
	// Both channels are loud enough that no normalization boost applies, so
	// the stereo result must be the arithmetic mean of the two mono results.
	if len(monoLeft) != len(stereo) || len(monoRight) != len(stereo) {
		t.Fatal("unexpected length mismatch between mono and stereo preprocessing")
	}
	sawSignal := false
	for i := range stereo {
		want := (monoLeft[i] + monoRight[i]) / 2
		if diff := math.Abs(float64(stereo[i] - want)); diff > 1e-5 {
			t.Fatalf("stereo mix at %d = %v, want average %v (diff %v)", i, stereo[i], want, diff)
		}
		if math.Abs(float64(stereo[i])) > 0.001 {
			sawSignal = true
		}
	}
	if !sawSignal {
		t.Fatal("stereo mix is unexpectedly silent")
	}
	for i := range left {
		if left[i] != leftBefore[i] || right[i] != rightBefore[i] {
			t.Fatal("preprocessWave modified its input channels")
		}
	}

	constOffset := make([]float32, 48000)
	for i := range constOffset {
		constOffset[i] = 0.3
	}
	dc := preprocessWave(Wave{SampleRate: 48000, Channels: [][]float32{constOffset, append([]float32(nil), constOffset...)}})
	if peak := testPeak(dc); peak > 0.002 {
		t.Fatalf("stereo DC residual peak = %.5f, want near 0", peak)
	}
}

func TestPreprocessDecodedStereoWAVProduces16kMono(t *testing.T) {
	rate := 48000
	frames := rate
	left := make([]int16, frames)
	right := make([]int16, frames)
	for i := 0; i < frames; i++ {
		v := 0.3 * math.Sin(2*math.Pi*440*float64(i)/float64(rate))
		left[i] = int16(v * 32767)
		right[i] = left[i]
	}
	wave, err := DecodeWAV(buildWAV(rate, [][]int16{left, right}))
	if err != nil {
		t.Fatalf("DecodeWAV: %v", err)
	}
	out := preprocessWave(wave)
	if len(out) != 16000 {
		t.Fatalf("output length = %d, want 16000", len(out))
	}
	if rms := testRMS(out); rms < 0.05 {
		t.Fatalf("output RMS = %.4f, want a recognisable sine signal", rms)
	}
	if peak := testPeak(out); peak > peakLimit+1e-5 {
		t.Fatalf("output peak = %.4f exceeds %.2f", peak, peakLimit)
	}
}
