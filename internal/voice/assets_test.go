package voice

import (
	"archive/tar"
	"bytes"
	"compress/bzip2"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeAssetSet is a tiny, network-isolated stand-in for the real (~250 MB)
// SenseVoice resources. It serves fake tokens, a fake model and the real
// bzip2-compressed tar fixture from testdata.
type fakeAssetSet struct {
	server  *httptest.Server
	sources assetSources
	tokens  []byte
	model   []byte
	archive []byte
	dlls    map[string][]byte

	mu    sync.Mutex
	hits  map[string]int
	delay time.Duration
}

func newFakeAssetSet(t *testing.T) *fakeAssetSet {
	t.Helper()
	archive, err := os.ReadFile(filepath.Join("testdata", "runtime.tar.bz2"))
	if err != nil {
		t.Fatalf("read runtime fixture: %v", err)
	}
	f := &fakeAssetSet{
		tokens:  []byte("0 <blank>\n1 \u2581hello\n2 \u2581world\n"),
		model:   []byte("fake-sensevoice-model-payload-for-tests"),
		archive: archive,
		dlls:    readRuntimeDLLs(t, archive),
		hits:    make(map[string]int),
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	f.sources = assetSources{
		tokensURLs:  []string{f.server.URL + "/tokens"},
		tokensSHA:   sha256Hex(f.tokens),
		tokensSize:  int64(len(f.tokens)),
		modelURLs:   []string{f.server.URL + "/model"},
		modelSHA:    sha256Hex(f.model),
		modelSize:   int64(len(f.model)),
		runtimeURLs: []string{f.server.URL + "/runtime.tar.bz2"},
		runtimeSHA:  sha256Hex(f.archive),
		runtimeMin:  int64(len(f.archive)),
		dllMin:      1, // fixture DLLs are tiny on purpose
		dllNames:    append([]string(nil), runtimeDLLNames...),
	}
	return f
}

func (f *fakeAssetSet) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits[r.URL.Path]++
	delay := f.delay
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	var body []byte
	switch r.URL.Path {
	case "/tokens":
		body = f.tokens
	case "/model":
		body = f.model
	case "/runtime.tar.bz2":
		body = f.archive
	default:
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(body)
}

func (f *fakeAssetSet) setDelay(d time.Duration) {
	f.mu.Lock()
	f.delay = d
	f.mu.Unlock()
}

func (f *fakeAssetSet) hitCount(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

func (f *fakeAssetSet) snapshotHits() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]int, len(f.hits))
	for k, v := range f.hits {
		out[k] = v
	}
	return out
}

func (f *fakeAssetSet) expectedModelBytes() int64 {
	return int64(len(f.tokens) + len(f.model))
}

func (f *fakeAssetSet) expectedRuntimeBytes() int64 {
	var total int64
	for _, name := range runtimeDLLNames {
		total += int64(len(f.dlls[name]))
	}
	return total
}

func readRuntimeDLLs(t *testing.T, archive []byte) map[string][]byte {
	t.Helper()
	tr := tar.NewReader(bzip2.NewReader(bytes.NewReader(archive)))
	out := make(map[string][]byte)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read runtime fixture: %v", err)
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read runtime fixture member %s: %v", header.Name, err)
		}
		out[filepath.Base(header.Name)] = data
	}
	for _, name := range runtimeDLLNames {
		if len(out[name]) == 0 {
			t.Fatalf("runtime fixture is missing %s", name)
		}
	}
	return out
}

// buildTar produces an uncompressed tar for tests that substitute the archive
// reader with an identity reader.
func buildTar(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, data := range files {
		header := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newTestServer(t *testing.T, status int, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

var identityArchiveReader = func(r io.Reader) io.Reader { return r }

func snapshotDir(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string][]byte)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[entry.Name()] = data
	}
	return out
}

func TestDefaultAssetSourcesArePinnedAndFresh(t *testing.T) {
	src := defaultAssetSources()
	if len(src.tokensURLs) != 1 {
		t.Fatalf("tokens URL count = %d, want 1", len(src.tokensURLs))
	}
	if !strings.Contains(src.tokensURLs[0], "Revision="+senseVoiceRevision) ||
		!strings.Contains(src.tokensURLs[0], "FilePath=tokens.txt") ||
		strings.Contains(src.tokensURLs[0], "master") {
		t.Fatalf("tokens URL is not pinned to the verified revision: %s", src.tokensURLs[0])
	}
	if len(src.modelURLs) != 1 ||
		!strings.Contains(src.modelURLs[0], "Revision="+senseVoiceRevision) ||
		!strings.Contains(src.modelURLs[0], "FilePath=model_q8.onnx") ||
		strings.Contains(src.modelURLs[0], "master") {
		t.Fatalf("model URL is not pinned to the verified revision: %v", src.modelURLs)
	}
	if senseVoiceRevision != "86e8419945232992ca39d11fe98ede736531b977" {
		t.Fatalf("model revision changed: %s", senseVoiceRevision)
	}

	const wantSHA = "6887cdd6fc94c3e4cb5aea8b62dead45229643708d20b8ec8a4a736dfb45f6af"
	const wantTokensSHA = "f449eb28dc567533d7fa59be34e2abca8784f771850c78a47fb731a31429a1dc"
	const wantRuntimeSHA = "6dffdc715a4465b989446a6105265d2cb345e7101591a17d35534b6758f6e8df"
	if src.modelSHA != wantSHA || src.tokensSHA != wantTokensSHA || src.runtimeSHA != wantRuntimeSHA {
		t.Fatalf("resource digest changed: model=%s tokens=%s runtime=%s", src.modelSHA, src.tokensSHA, src.runtimeSHA)
	}
	for name, digest := range map[string]string{"model": src.modelSHA, "tokens": src.tokensSHA, "runtime": src.runtimeSHA} {
		if len(digest) != 64 {
			t.Errorf("%s SHA-256 length = %d, want 64", name, len(digest))
		}
	}
	if src.modelSize != 239234116 || src.tokensSize != 315894 {
		t.Fatalf("model/tokens sizes = %d/%d, want 239234116/315894", src.modelSize, src.tokensSize)
	}
	if src.runtimeMin != 10<<20 || src.dllMin != 100_000 {
		t.Fatalf("minimum sizes = runtime %d / dll %d", src.runtimeMin, src.dllMin)
	}

	const release = "https://github.com/k2-fsa/sherpa-onnx/releases/download/v1.13.8/" +
		"sherpa-onnx-v1.13.8-win-x64-shared-MT-Release.tar.bz2"
	wantRuntimeURLs := []string{
		release,
		"https://gh-proxy.com/" + release,
		"https://ghproxy.net/" + release,
		"https://ghfast.top/" + release,
	}
	if !reflect.DeepEqual(src.runtimeURLs, wantRuntimeURLs) {
		t.Fatalf("runtime URLs = %v, want %v", src.runtimeURLs, wantRuntimeURLs)
	}
	if !reflect.DeepEqual(src.dllNames, []string{"onnxruntime.dll", "sherpa-onnx-c-api.dll", "sherpa-onnx-cxx-api.dll"}) {
		t.Fatalf("DLL names = %v", src.dllNames)
	}

	other := defaultAssetSources()
	other.modelURLs[0] = "mutated"
	other.runtimeURLs[0] = "mutated"
	other.dllNames[0] = "mutated"
	if src.modelURLs[0] == "mutated" || src.runtimeURLs[0] == "mutated" || src.dllNames[0] == "mutated" {
		t.Fatal("defaultAssetSources shares slices between calls")
	}
}

func TestAssetStorePrepareDownloadsVerifiesAndReportsProgress(t *testing.T) {
	fake := newFakeAssetSet(t)
	store := newAssetStore(t.TempDir())
	store.sources = fake.sources
	ctx := context.Background()

	initial := store.status()
	if initial.ModelReady || initial.RuntimeReady || initial.Bytes != 0 || initial.DataDir != store.dataDir {
		t.Fatalf("initial status = %+v, want empty and not ready", initial)
	}

	var events []Progress
	if err := store.prepare(ctx, func(p Progress) { events = append(events, p) }); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	status := store.status()
	if !status.ModelReady || !status.RuntimeReady {
		t.Fatalf("status after prepare = %+v, want both ready", status)
	}
	if status.ModelBytes != fake.expectedModelBytes() {
		t.Fatalf("ModelBytes = %d, want %d", status.ModelBytes, fake.expectedModelBytes())
	}
	if status.RuntimeBytes != fake.expectedRuntimeBytes() {
		t.Fatalf("RuntimeBytes = %d, want %d", status.RuntimeBytes, fake.expectedRuntimeBytes())
	}
	if status.Bytes != status.ModelBytes+status.RuntimeBytes {
		t.Fatalf("Bytes = %d, want the sum of model and runtime bytes", status.Bytes)
	}

	// Installed files must be exactly the verified payloads.
	if got, err := os.ReadFile(store.modelPath()); err != nil || !bytes.Equal(got, fake.model) {
		t.Fatalf("installed model does not match payload (err=%v)", err)
	}
	if got, err := os.ReadFile(store.tokensPath()); err != nil || !bytes.Equal(got, fake.tokens) {
		t.Fatalf("installed tokens do not match payload (err=%v)", err)
	}
	for name, want := range fake.dlls {
		got, err := os.ReadFile(filepath.Join(store.dllDir(), name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("installed %s does not match fixture payload (err=%v)", name, err)
		}
	}
	manifest, ok := store.readRuntimeManifest()
	if !ok || manifest.ArchiveSHA256 != fake.sources.runtimeSHA {
		t.Fatalf("runtime manifest = %+v (ok=%t)", manifest, ok)
	}
	for name, data := range fake.dlls {
		entry, ok := manifest.Files[name]
		if !ok || entry.Size != int64(len(data)) || entry.SHA256 != sha256Hex(data) {
			t.Fatalf("manifest entry for %s = %+v (ok=%t)", name, entry, ok)
		}
	}

	// Only media/resource files may remain: no temp download, archive or staging
	// directories.
	modelNames := readDirFileNames(t, store.modelDir())
	sort.Strings(modelNames)
	if !reflect.DeepEqual(modelNames, []string{"model.int8.onnx", "tokens.txt"}) {
		t.Fatalf("model directory contents = %v", modelNames)
	}
	dllNames := readDirFileNames(t, store.dllDir())
	sort.Strings(dllNames)
	if !reflect.DeepEqual(dllNames, []string{"onnxruntime.dll", "runtime.json", "sherpa-onnx-c-api.dll", "sherpa-onnx-cxx-api.dll"}) {
		t.Fatalf("runtime directory contents = %v", dllNames)
	}
	for _, path := range []string{store.modelDir(), store.dllDir()} {
		for _, name := range readDirFileNames(t, path) {
			if strings.HasPrefix(name, ".") {
				t.Fatalf("leftover temporary entry %q in %s", name, path)
			}
		}
	}
	if fake.hitCount("/tokens") != 1 || fake.hitCount("/model") != 1 || fake.hitCount("/runtime.tar.bz2") != 1 {
		t.Fatalf("download hits = %v, want one request per resource", fake.snapshotHits())
	}

	checkPrepareProgress(t, events, fake)

	// A second Prepare must be a no-op and must also accept a nil callback.
	if err := store.prepare(ctx, nil); err != nil {
		t.Fatalf("second prepare: %v", err)
	}
	if fake.hitCount("/tokens") != 1 || fake.hitCount("/model") != 1 || fake.hitCount("/runtime.tar.bz2") != 1 {
		t.Fatalf("second prepare downloaded again: %v", fake.snapshotHits())
	}
}

func checkPrepareProgress(t *testing.T, events []Progress, fake *fakeAssetSet) {
	t.Helper()
	wantTotal := map[string]int64{
		ResourceTokens:  int64(len(fake.tokens)),
		ResourceModel:   int64(len(fake.model)),
		ResourceRuntime: int64(len(fake.archive)),
	}
	first := make(map[string]Progress)
	last := make(map[string]Progress)
	for _, ev := range events {
		total, ok := wantTotal[ev.Kind]
		if !ok {
			t.Errorf("progress has unknown kind %q", ev.Kind)
			continue
		}
		if ev.Label == "" {
			t.Errorf("progress for %s has no label", ev.Kind)
		}
		if ev.Total != total && ev.Total != -1 {
			t.Errorf("progress total for %s = %d, want %d or -1", ev.Kind, ev.Total, total)
		}
		if ev.Current < 0 || ev.Current > total {
			t.Errorf("progress current for %s = %d, want within [0, %d]", ev.Kind, ev.Current, total)
		}
		if _, seen := first[ev.Kind]; !seen {
			first[ev.Kind] = ev
		}
		if prev, seen := last[ev.Kind]; seen && ev.Current < prev.Current {
			t.Errorf("progress for %s went backwards: %d -> %d", ev.Kind, prev.Current, ev.Current)
		}
		last[ev.Kind] = ev
	}
	for kind, total := range wantTotal {
		if _, ok := first[kind]; !ok {
			t.Errorf("no progress reported for %s", kind)
			continue
		}
		if first[kind].Current != 0 {
			t.Errorf("first progress for %s = %d, want 0", kind, first[kind].Current)
		}
		if last[kind].Current != total {
			t.Errorf("final progress for %s = %d, want %d", kind, last[kind].Current, total)
		}
	}
}

func TestAssetStoreStatusDetectsCorruptionAndRepairsOnlyBrokenPart(t *testing.T) {
	fake := newFakeAssetSet(t)
	store := newAssetStore(t.TempDir())
	store.sources = fake.sources
	ctx := context.Background()
	if err := store.prepare(ctx, nil); err != nil {
		t.Fatalf("initial prepare: %v", err)
	}
	flipFirstByte := func(t *testing.T, path string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data[0] ^= 0xff
		overwriteAndBumpMtime(t, path, data, 2*time.Second)
	}

	// Corrupt the model with same-sized content: the hash cache must be
	// invalidated by the mtime change and only the model is re-downloaded.
	flipFirstByte(t, store.modelPath())
	status := store.status()
	if status.ModelReady || !status.RuntimeReady {
		t.Fatalf("after corrupting model: %+v", status)
	}
	if status.ModelBytes != int64(len(fake.tokens)) {
		t.Fatalf("ModelBytes with invalid model = %d, want only tokens (%d)", status.ModelBytes, len(fake.tokens))
	}
	if err := store.prepare(ctx, nil); err != nil {
		t.Fatalf("repair model: %v", err)
	}
	if got := fake.snapshotHits(); got["/tokens"] != 1 || got["/model"] != 2 || got["/runtime.tar.bz2"] != 1 {
		t.Fatalf("repair hits = %v, want tokens=1 model=2 runtime=1", got)
	}
	if status := store.status(); !status.ModelReady || !status.RuntimeReady || status.Bytes != status.ModelBytes+status.RuntimeBytes {
		t.Fatalf("status after model repair = %+v", status)
	}

	// Corrupt one DLL: runtime readiness drops, and repair re-downloads only the
	// runtime archive.
	flipFirstByte(t, filepath.Join(store.dllDir(), "sherpa-onnx-c-api.dll"))
	status = store.status()
	if !status.ModelReady || status.RuntimeReady || status.RuntimeBytes != 0 {
		t.Fatalf("after corrupting DLL: %+v", status)
	}
	if err := store.prepare(ctx, nil); err != nil {
		t.Fatalf("repair runtime: %v", err)
	}
	if got := fake.snapshotHits(); got["/tokens"] != 1 || got["/model"] != 2 || got["/runtime.tar.bz2"] != 2 {
		t.Fatalf("runtime repair hits = %v, want runtime=2", got)
	}
	status = store.status()
	if !status.ModelReady || !status.RuntimeReady || status.RuntimeBytes != fake.expectedRuntimeBytes() {
		t.Fatalf("status after runtime repair = %+v", status)
	}

	// A manifest with the wrong archive digest must invalidate readiness even
	// when all files exist.
	manifestData, err := os.ReadFile(store.manifestPath())
	if err != nil {
		t.Fatal(err)
	}
	badManifest := bytes.Replace(manifestData, []byte(fake.sources.runtimeSHA), []byte(strings.Repeat("0", 64)), 1)
	if bytes.Equal(badManifest, manifestData) {
		t.Fatal("failed to alter archive digest in manifest fixture")
	}
	if err := os.WriteFile(store.manifestPath(), badManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if status := store.status(); status.RuntimeReady {
		t.Fatal("runtime reported ready with a mismatched archive digest")
	}
	if err := store.prepare(ctx, nil); err != nil {
		t.Fatalf("repair manifest: %v", err)
	}
	if fake.hitCount("/runtime.tar.bz2") != 3 {
		t.Fatalf("runtime hits after manifest repair = %d, want 3", fake.hitCount("/runtime.tar.bz2"))
	}
	manifest, ok := store.readRuntimeManifest()
	if !ok || manifest.ArchiveSHA256 != fake.sources.runtimeSHA {
		t.Fatalf("manifest was not restored: %+v (ok=%t)", manifest, ok)
	}

	// Removing the manifest entirely also makes runtime not ready and triggers
	// a repair.
	if err := os.Remove(store.manifestPath()); err != nil {
		t.Fatal(err)
	}
	if status := store.status(); !status.ModelReady || status.RuntimeReady {
		t.Fatalf("after removing manifest: %+v", status)
	}
	if err := store.prepare(ctx, nil); err != nil {
		t.Fatalf("repair missing manifest: %v", err)
	}
	if fake.hitCount("/runtime.tar.bz2") != 4 {
		t.Fatalf("runtime hits after missing-manifest repair = %d, want 4", fake.hitCount("/runtime.tar.bz2"))
	}

	// Corrupt the tokens table; only tokens should be re-downloaded.
	flipFirstByte(t, store.tokensPath())
	status = store.status()
	if status.ModelReady || status.ModelBytes != int64(len(fake.model)) {
		t.Fatalf("after corrupting tokens: %+v", status)
	}
	if err := store.prepare(ctx, nil); err != nil {
		t.Fatalf("repair tokens: %v", err)
	}
	if got := fake.snapshotHits(); got["/tokens"] != 2 || got["/model"] != 2 || got["/runtime.tar.bz2"] != 4 {
		t.Fatalf("tokens repair hits = %v, want tokens=2 model=2 runtime=4", got)
	}
	if status := store.status(); !status.ModelReady || !status.RuntimeReady || status.Bytes != status.ModelBytes+status.RuntimeBytes {
		t.Fatalf("final status = %+v", status)
	}
}

func TestFileMatchesUsesSizeAndDigestWithCacheInvalidation(t *testing.T) {
	store := newAssetStore(t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "asset.bin")
	content := []byte(strings.Repeat("valid-voice-asset-", 16))
	mustWriteFile(t, path, content)
	want := sha256Hex(content)

	if !store.fileMatches(path, want, int64(len(content)), 0) {
		t.Fatal("matching size and digest must be accepted")
	}
	if !store.fileMatches(path, strings.ToUpper(want), int64(len(content)), 0) {
		t.Fatal("digest comparison should be case-insensitive")
	}
	if store.fileMatches(path, want, int64(len(content))+1, 0) {
		t.Fatal("exact-size mismatch must be rejected")
	}
	if store.fileMatches(path, want, 0, int64(len(content))+1) {
		t.Fatal("minimum-size mismatch must be rejected")
	}
	if store.fileMatches(path, strings.Repeat("0", 64), int64(len(content)), 0) {
		t.Fatal("digest mismatch must be rejected")
	}
	if store.fileMatches(filepath.Join(dir, "missing.bin"), want, int64(len(content)), 0) {
		t.Fatal("a missing file must be rejected")
	}
	if store.fileMatches(path, "", int64(len(content)), 0) {
		t.Fatal("an empty expected digest must never be accepted")
	}

	corrupt := append([]byte(nil), content...)
	corrupt[len(corrupt)/2] ^= 0xff
	overwriteAndBumpMtime(t, path, corrupt, 2*time.Second)
	if store.fileMatches(path, want, int64(len(content)), 0) {
		t.Fatal("same-size corruption after an mtime change must invalidate the cached digest")
	}

	overwriteAndBumpMtime(t, path, content, 4*time.Second)
	if !store.fileMatches(path, want, int64(len(content)), 0) {
		t.Fatal("restored content should be accepted again")
	}
}

func TestDownloadAndInstallFailureKeepsOldFile(t *testing.T) {
	good := []byte(strings.Repeat("good-voice-asset-payload-", 8))
	goodSHA := sha256Hex(good)
	short := good[:len(good)-3]
	cases := []struct {
		name       string
		body       []byte
		wantSHA    string
		exactSize  int64
		minSize    int64
		wantErrSub string
	}{
		{
			name: "SHA-256 mismatch", body: bytes.Repeat([]byte("z"), len(good)),
			wantSHA: goodSHA, exactSize: int64(len(good)), wantErrSub: "SHA-256",
		},
		{
			name: "size mismatch", body: short,
			wantSHA: sha256Hex(short), exactSize: int64(len(good)), wantErrSub: "大小",
		},
		{
			name: "below minimum size", body: good,
			wantSHA: goodSHA, minSize: int64(len(good)) + 1, wantErrSub: "不完整",
		},
	}
	ctx := context.Background()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "model.bin")
			mustWriteFile(t, path, []byte("previous-good-copy"))
			srv, hits := newTestServer(t, http.StatusOK, tc.body)
			store := newAssetStore(t.TempDir())
			err := store.downloadAndInstall(ctx, path, []string{srv.URL}, "测试资源", ResourceModel,
				tc.exactSize, tc.minSize, tc.wantSHA, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSub) {
				t.Fatalf("error = %v, want one containing %q", err, tc.wantErrSub)
			}
			if got, readErr := os.ReadFile(path); readErr != nil || string(got) != "previous-good-copy" {
				t.Fatalf("existing file was overwritten: %q (err=%v)", got, readErr)
			}
			if names := readDirFileNames(t, dir); !reflect.DeepEqual(names, []string{"model.bin"}) {
				t.Fatalf("temporary download files were left behind: %v", names)
			}
			if got := hits.Load(); got != 1 {
				t.Fatalf("server hits = %d, want 1", got)
			}
		})
	}

	t.Run("success replaces old file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "model.bin")
		mustWriteFile(t, path, []byte("previous-old-copy"))
		srv, _ := newTestServer(t, http.StatusOK, good)
		store := newAssetStore(t.TempDir())
		if err := store.downloadAndInstall(ctx, path, []string{srv.URL}, "测试资源", ResourceModel,
			int64(len(good)), 0, goodSHA, nil); err != nil {
			t.Fatalf("downloadAndInstall: %v", err)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, good) {
			t.Fatalf("file was not replaced with the verified payload (err=%v)", err)
		}
		if names := readDirFileNames(t, dir); !reflect.DeepEqual(names, []string{"model.bin"}) {
			t.Fatalf("directory contents after success = %v", names)
		}
		if !store.fileMatches(path, goodSHA, int64(len(good)), 0) {
			t.Fatal("installed file does not verify")
		}
	})
}

func TestFetchVerifiedFallsBackAcrossURLs(t *testing.T) {
	good := []byte("mirror-good-payload")
	bad := bytes.Repeat([]byte("x"), len(good))
	notFound, nfHits := newTestServer(t, http.StatusNotFound, nil)
	badSrv, badHits := newTestServer(t, http.StatusOK, bad)
	goodSrv, goodHits := newTestServer(t, http.StatusOK, good)
	ctx := context.Background()
	store := newAssetStore(t.TempDir())

	dir := t.TempDir()
	tmp, err := store.fetchVerified(ctx, dir, "模型", ResourceModel,
		[]string{notFound.URL, badSrv.URL, goodSrv.URL}, int64(len(good)), 0, sha256Hex(good), nil)
	if err != nil {
		t.Fatalf("fetchVerified with mirrors: %v", err)
	}
	defer os.Remove(tmp)
	if got, err := os.ReadFile(tmp); err != nil || !bytes.Equal(got, good) {
		t.Fatalf("verified temp file mismatch (err=%v)", err)
	}
	if nfHits.Load() != 1 || badHits.Load() != 1 || goodHits.Load() != 1 {
		t.Fatalf("mirror hits = %d/%d/%d, want 1/1/1", nfHits.Load(), badHits.Load(), goodHits.Load())
	}

	emptyDir := t.TempDir()
	_, err = store.fetchVerified(ctx, emptyDir, "模型", ResourceModel,
		[]string{notFound.URL, badSrv.URL}, int64(len(good)), 0, sha256Hex(good), nil)
	if err == nil || !strings.Contains(err.Error(), "已尝试 2 个地址") ||
		!strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("all-mirrors-failed error = %v", err)
	}
	if names := readDirFileNames(t, emptyDir); len(names) != 0 {
		t.Fatalf("failed fetch left files behind: %v", names)
	}
}

func TestRuntimeArchiveFailureKeepsInstalledRuntime(t *testing.T) {
	ctx := context.Background()
	goodDLLs := map[string][]byte{
		"bin/onnxruntime.dll":         []byte("good-onnxruntime-dll"),
		"lib/sherpa-onnx-c-api.dll":   []byte("good-c-api-dll"),
		"lib/sherpa-onnx-cxx-api.dll": []byte("good-cxx-api-dll"),
	}
	goodTar := buildTar(t, goodDLLs)
	goodSrv, _ := newTestServer(t, http.StatusOK, goodTar)
	store := newAssetStore(t.TempDir())
	store.archiveReader = identityArchiveReader
	store.sources = assetSources{
		runtimeURLs: []string{goodSrv.URL},
		runtimeSHA:  sha256Hex(goodTar),
		runtimeMin:  1,
		dllMin:      1,
		dllNames:    append([]string(nil), runtimeDLLNames...),
	}
	if err := store.prepareRuntime(ctx, nil); err != nil {
		t.Fatalf("initial prepareRuntime: %v", err)
	}
	if ready, _ := store.runtimeStatus(); !ready {
		t.Fatal("initial runtime is not ready")
	}
	old := snapshotDir(t, store.dllDir())
	if len(old) != 4 {
		t.Fatalf("runtime dir contains %d files, want 3 DLLs + manifest", len(old))
	}
	wantNames := []string{"onnxruntime.dll", "runtime.json", "sherpa-onnx-c-api.dll", "sherpa-onnx-cxx-api.dll"}
	checkNoTempEntries := func(t *testing.T) {
		t.Helper()
		names := readDirFileNames(t, store.dllDir())
		sort.Strings(names)
		if !reflect.DeepEqual(names, wantNames) {
			t.Fatalf("runtime directory contents = %v, want %v", names, wantNames)
		}
	}

	t.Run("archive SHA-256 mismatch", func(t *testing.T) {
		badSrv, _ := newTestServer(t, http.StatusOK, []byte("not the verified runtime archive"))
		store.sources.runtimeURLs = []string{badSrv.URL}
		// runtimeSHA remains the digest of goodTar, so verification must fail.
		err := store.prepareRuntime(ctx, nil)
		if err == nil || !strings.Contains(err.Error(), "SHA-256") {
			t.Fatalf("error = %v, want SHA-256 verification failure", err)
		}
		if now := snapshotDir(t, store.dllDir()); !reflect.DeepEqual(now, old) {
			t.Fatal("a rejected archive modified installed runtime files")
		}
		checkNoTempEntries(t)
		if ready, _ := store.runtimeStatus(); !ready {
			t.Fatal("old runtime should remain ready after a rejected download")
		}
	})

	t.Run("valid digest but missing DLL", func(t *testing.T) {
		partialDLLs := map[string][]byte{
			"bin/onnxruntime.dll":       goodDLLs["bin/onnxruntime.dll"],
			"lib/sherpa-onnx-c-api.dll": goodDLLs["lib/sherpa-onnx-c-api.dll"],
		}
		partialTar := buildTar(t, partialDLLs)
		partialSrv, _ := newTestServer(t, http.StatusOK, partialTar)
		store.sources.runtimeURLs = []string{partialSrv.URL}
		store.sources.runtimeSHA = sha256Hex(partialTar)
		err := store.prepareRuntime(ctx, nil)
		if err == nil || !strings.Contains(err.Error(), "缺少") ||
			!strings.Contains(err.Error(), "sherpa-onnx-cxx-api.dll") {
			t.Fatalf("error = %v, want missing-member error", err)
		}
		if now := snapshotDir(t, store.dllDir()); !reflect.DeepEqual(now, old) {
			t.Fatal("an incomplete archive modified installed runtime files")
		}
		checkNoTempEntries(t)
		// Restore the original expected digest: the old installed runtime must
		// still verify against its manifest.
		store.sources.runtimeURLs = []string{goodSrv.URL}
		store.sources.runtimeSHA = sha256Hex(goodTar)
		if ready, _ := store.runtimeStatus(); !ready {
			t.Fatal("old runtime should still verify after a rejected update")
		}
	})

	t.Run("unreadable compression stream", func(t *testing.T) {
		garbage := []byte("definitely not bzip2 data")
		garbageSrv, _ := newTestServer(t, http.StatusOK, garbage)
		store.archiveReader = nil // use the production bzip2 reader
		store.sources.runtimeURLs = []string{garbageSrv.URL}
		store.sources.runtimeSHA = sha256Hex(garbage)
		err := store.prepareRuntime(ctx, nil)
		if err == nil || !strings.Contains(err.Error(), "运行库归档") {
			t.Fatalf("error = %v, want archive read failure", err)
		}
		if now := snapshotDir(t, store.dllDir()); !reflect.DeepEqual(now, old) {
			t.Fatal("an unreadable archive modified installed runtime files")
		}
		checkNoTempEntries(t)
		store.archiveReader = identityArchiveReader
		store.sources.runtimeURLs = []string{goodSrv.URL}
		store.sources.runtimeSHA = sha256Hex(goodTar)
		if ready, _ := store.runtimeStatus(); !ready {
			t.Fatal("old runtime should still verify after an unreadable archive")
		}
	})
}

func TestPrepareConcurrentCallsDownloadOnceAndStatusDoesNotBlock(t *testing.T) {
	fake := newFakeAssetSet(t)
	fake.setDelay(200 * time.Millisecond)
	store := newAssetStore(t.TempDir())
	store.sources = fake.sources
	ctx := context.Background()

	first := make(chan error, 1)
	go func() { first <- store.prepare(ctx, nil) }()
	time.Sleep(30 * time.Millisecond)

	start := time.Now()
	status := store.status()
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Fatalf("status took %s while a download was in flight; it must not wait for prepareMu", elapsed)
	}
	if status.ModelReady || status.RuntimeReady {
		t.Fatalf("status reported ready during the first download: %+v", status)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- store.prepare(ctx, nil)
		}()
	}
	if err := <-first; err != nil {
		t.Fatalf("first prepare: %v", err)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent prepare: %v", err)
		}
	}
	if got := fake.snapshotHits(); got["/tokens"] != 1 || got["/model"] != 1 || got["/runtime.tar.bz2"] != 1 {
		t.Fatalf("concurrent Prepare downloaded more than once: %v", got)
	}
	if status := store.status(); !status.ModelReady || !status.RuntimeReady {
		t.Fatalf("status after concurrent prepares = %+v", status)
	}
}

func TestPrepareHonorsContextCancellation(t *testing.T) {
	fake := newFakeAssetSet(t)
	fake.setDelay(300 * time.Millisecond)
	store := newAssetStore(t.TempDir())
	store.sources = fake.sources
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- store.prepare(ctx, nil) }()
	time.Sleep(40 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Prepare error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Prepare did not return after cancellation")
	}
	status := store.status()
	if status.ModelReady || status.RuntimeReady {
		t.Fatalf("cancelled Prepare left ready state: %+v", status)
	}
	for _, dir := range []string{store.modelDir(), store.dllDir()} {
		if names := readDirFileNames(t, dir); len(names) != 0 {
			t.Fatalf("cancelled Prepare left files in %s: %v", dir, names)
		}
	}
}

func TestPrepareWithPreCancelledContextDoesNothing(t *testing.T) {
	fake := newFakeAssetSet(t)
	store := newAssetStore(t.TempDir())
	store.sources = fake.sources
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := store.prepare(ctx, func(Progress) { t.Error("progress callback ran for a cancelled Prepare") })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Prepare error = %v, want context.Canceled", err)
	}
	if hits := fake.snapshotHits(); len(hits) != 0 {
		t.Fatalf("cancelled Prepare contacted the network: %v", hits)
	}
}
