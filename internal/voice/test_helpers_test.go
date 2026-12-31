package voice

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// buildWAV creates a canonical 16-bit PCM RIFF/WAVE file. channels[c][i] are
// samples of channel c at frame i.
func buildWAV(rate int, channels [][]int16) []byte {
	if len(channels) == 0 {
		return nil
	}
	frames := len(channels[0])
	chCount := len(channels)
	dataSize := frames * chCount * 2
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(chCount))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(rate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(rate*chCount*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(chCount*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	for i := 0; i < frames; i++ {
		for c := 0; c < chCount; c++ {
			_ = binary.Write(&buf, binary.LittleEndian, uint16(channels[c][i]))
		}
	}
	return buf.Bytes()
}

// insertWAVChunks inserts extra chunks before the data chunk and fixes the
// RIFF size field. Odd-sized chunks are padded as required by RIFF.
func insertWAVChunks(t *testing.T, wav []byte, chunks ...struct {
	id      string
	payload []byte
}) []byte {
	t.Helper()
	if len(wav) < 44 {
		t.Fatal("canonical WAV too short")
	}
	var extra bytes.Buffer
	for _, c := range chunks {
		extra.WriteString(c.id)
		_ = binary.Write(&extra, binary.LittleEndian, uint32(len(c.payload)))
		extra.Write(c.payload)
		if len(c.payload)%2 == 1 {
			extra.WriteByte(0)
		}
	}
	out := make([]byte, 0, len(wav)+extra.Len())
	out = append(out, wav[:36]...)
	out = append(out, extra.Bytes()...)
	out = append(out, wav[36:]...)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	return out
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func mustWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// overwriteAndBumpMtime replaces a file with same-sized content and forces a
// distinct modification time so hash-cache invalidation is deterministic on
// every filesystem (even one with coarse timestamp granularity).
func overwriteAndBumpMtime(t *testing.T, path string, data []byte, bump time.Duration) {
	t.Helper()
	mustWriteFile(t, path, data)
	later := time.Now().Add(bump)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

func readDirFileNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
