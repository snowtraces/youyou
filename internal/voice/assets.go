package voice

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Fixed resource identity. These values are the ones verified by Copywhere
// v0.7.0 and must be re-checked against upstream when sherpa-onnx is upgraded.
const (
	// ModelScope revision pinned for both the model and the token table.
	senseVoiceRevision    = "86e8419945232992ca39d11fe98ede736531b977"
	senseVoiceModelFile   = "model_q8.onnx"
	senseVoiceModelPath   = "model.int8.onnx"
	senseVoiceModelSHA    = "6887cdd6fc94c3e4cb5aea8b62dead45229643708d20b8ec8a4a736dfb45f6af"
	senseVoiceModelBytes  = 239234116
	senseVoiceTokensPath  = "tokens.txt"
	senseVoiceTokensSHA   = "f449eb28dc567533d7fa59be34e2abca8784f771850c78a47fb731a31429a1dc"
	senseVoiceTokensBytes = 315894

	sherpaVersion       = "1.13.8"
	sherpaRuntimeName   = "sherpa-onnx-v1.13.8-win-x64-shared-MT-Release.tar.bz2"
	sherpaRuntimeSHA    = "6dffdc715a4465b989446a6105265d2cb345e7101591a17d35534b6758f6e8df"
	sherpaRuntimeMinLen = 10 << 20
	runtimeDLLMinLen    = 100_000

	runtimeManifestName = "runtime.json"
)

var runtimeDLLNames = []string{
	"onnxruntime.dll",
	"sherpa-onnx-c-api.dll",
	"sherpa-onnx-cxx-api.dll",
}

const (
	downloadTimeout       = 30 * time.Minute
	progressInterval      = 250 * time.Millisecond
	maxRuntimeMemberBytes = 512 << 20
)

// assetSources is the testable form of the fixed resource manifest. Tests
// replace it with small files served by httptest; production uses
// defaultAssetSources.
type assetSources struct {
	tokensURLs  []string
	tokensSHA   string
	tokensSize  int64
	modelURLs   []string
	modelSHA    string
	modelSize   int64
	runtimeURLs []string
	runtimeSHA  string
	runtimeMin  int64
	dllMin      int64
	dllNames    []string
}

func defaultAssetSources() assetSources {
	modelURL := "https://www.modelscope.cn/api/v1/models/xiaowangge/sherpa-onnx-sense-voice-small/repo?Revision=" +
		senseVoiceRevision + "&FilePath=" + senseVoiceModelFile
	tokensURL := "https://www.modelscope.cn/api/v1/models/xiaowangge/sherpa-onnx-sense-voice-small/repo?Revision=" +
		senseVoiceRevision + "&FilePath=" + senseVoiceTokensPath
	releaseURL := "https://github.com/k2-fsa/sherpa-onnx/releases/download/v" + sherpaVersion + "/" + sherpaRuntimeName
	return assetSources{
		tokensURLs: []string{tokensURL},
		tokensSHA:  senseVoiceTokensSHA,
		tokensSize: senseVoiceTokensBytes,
		modelURLs:  []string{modelURL},
		modelSHA:   senseVoiceModelSHA,
		modelSize:  senseVoiceModelBytes,
		// Official release first, then mirrors used by the verified integration.
		runtimeURLs: []string{
			releaseURL,
			"https://gh-proxy.com/" + releaseURL,
			"https://ghproxy.net/" + releaseURL,
			"https://ghfast.top/" + releaseURL,
		},
		runtimeSHA: sherpaRuntimeSHA,
		runtimeMin: sherpaRuntimeMinLen,
		dllMin:     runtimeDLLMinLen,
		dllNames:   append([]string(nil), runtimeDLLNames...),
	}
}

type fileStamp struct {
	size        int64
	modTimeNano int64
	sha256      string
}

type runtimeFileStamp struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type runtimeManifest struct {
	ArchiveSHA256 string                      `json:"archive_sha256"`
	Files         map[string]runtimeFileStamp `json:"files"`
}

// assetStore owns one dataDir's resource state. prepareMu serializes
// downloads/preparation and is never held by status, so progress callbacks can
// safely call Manager.Status. hashMu only guards the small hash cache.
type assetStore struct {
	dataDir string
	sources assetSources
	client  *http.Client
	// archiveReader defaults to bzip2. Tests may substitute an identity reader
	// to feed a plain tar without needing a bzip2 encoder.
	archiveReader func(io.Reader) io.Reader

	prepareMu sync.Mutex
	hashMu    sync.Mutex
	hashCache map[string]fileStamp
}

func newAssetStore(dataDir string) *assetStore {
	return &assetStore{
		dataDir: dataDir,
		sources: defaultAssetSources(),
		client:  &http.Client{},
		archiveReader: func(r io.Reader) io.Reader {
			return bzip2.NewReader(r)
		},
		hashCache: make(map[string]fileStamp),
	}
}

func (s *assetStore) modelDir() string {
	return filepath.Join(s.dataDir, "models", "SenseVoice-Small")
}

func (s *assetStore) modelPath() string {
	return filepath.Join(s.modelDir(), senseVoiceModelPath)
}

func (s *assetStore) tokensPath() string {
	return filepath.Join(s.modelDir(), senseVoiceTokensPath)
}

func (s *assetStore) dllDir() string {
	return filepath.Join(s.dataDir, "dll")
}

func (s *assetStore) manifestPath() string {
	return filepath.Join(s.dllDir(), runtimeManifestName)
}

// status verifies the SenseVoice resources currently in dataDir. Hashing is
// cached per path + size + mtime, so repeated status calls and transcription
// pre-checks do not re-read the 239 MB model.
func (s *assetStore) status() Status {
	status := Status{DataDir: s.dataDir}
	tokensOK := s.fileMatches(s.tokensPath(), s.sources.tokensSHA, s.sources.tokensSize, 0)
	modelOK := s.fileMatches(s.modelPath(), s.sources.modelSHA, s.sources.modelSize, 0)
	status.ModelReady = tokensOK && modelOK
	if tokensOK {
		status.ModelBytes += regularFileSize(s.tokensPath())
	}
	if modelOK {
		status.ModelBytes += regularFileSize(s.modelPath())
	}
	status.RuntimeReady, status.RuntimeBytes = s.runtimeStatus()
	status.Bytes = status.ModelBytes + status.RuntimeBytes
	return status
}

// runtimeStatus checks the recorded manifest against the DLLs on disk. The
// per-DLL digests recorded at extraction time make subsequent status checks
// detect missing, truncated or replaced runtime files.
func (s *assetStore) runtimeStatus() (bool, int64) {
	manifest, ok := s.readRuntimeManifest()
	if !ok || !strings.EqualFold(manifest.ArchiveSHA256, s.sources.runtimeSHA) {
		return false, 0
	}
	var total int64
	for _, name := range s.sources.dllNames {
		entry, ok := manifest.Files[name]
		if !ok || entry.SHA256 == "" {
			return false, 0
		}
		if !s.fileMatches(filepath.Join(s.dllDir(), name), entry.SHA256, entry.Size, s.sources.dllMin) {
			return false, 0
		}
		total += entry.Size
	}
	return true, total
}

func (s *assetStore) readRuntimeManifest() (runtimeManifest, bool) {
	data, err := os.ReadFile(s.manifestPath())
	if err != nil {
		return runtimeManifest{}, false
	}
	var manifest runtimeManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return runtimeManifest{}, false
	}
	return manifest, true
}

func (s *assetStore) writeRuntimeManifest(manifest runtimeManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(s.dllDir(), ".voice-runtime-*.json")
	if err != nil {
		return fmt.Errorf("创建运行库清单临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("写入运行库清单失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭运行库清单失败: %w", err)
	}
	if err := os.Rename(tmpName, s.manifestPath()); err != nil {
		return fmt.Errorf("安装运行库清单失败: %w", err)
	}
	keep = true
	return nil
}

// fileMatches is the single readiness criterion for a downloaded file: it must
// be a regular file of the expected size (exact when exactSize > 0, otherwise
// at least minSize) whose SHA-256 equals wantSHA.
func (s *assetStore) fileMatches(path, wantSHA string, exactSize, minSize int64) bool {
	if wantSHA == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if exactSize > 0 && info.Size() != exactSize {
		return false
	}
	if info.Size() < minSize {
		return false
	}
	stamp := s.stampFor(path, info)
	return stamp.sha256 != "" && strings.EqualFold(stamp.sha256, wantSHA)
}

func (s *assetStore) stampFor(path string, info os.FileInfo) fileStamp {
	size := info.Size()
	mtime := info.ModTime().UnixNano()
	s.hashMu.Lock()
	cached, ok := s.hashCache[path]
	s.hashMu.Unlock()
	if ok && cached.size == size && cached.modTimeNano == mtime {
		return cached
	}
	digest, err := sha256File(path)
	if err != nil {
		return fileStamp{}
	}
	stamp := fileStamp{size: size, modTimeNano: mtime, sha256: digest}
	s.hashMu.Lock()
	s.hashCache[path] = stamp
	s.hashMu.Unlock()
	return stamp
}

func (s *assetStore) remember(path, sha string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	s.hashMu.Lock()
	s.hashCache[path] = fileStamp{
		size:        info.Size(),
		modTimeNano: info.ModTime().UnixNano(),
		sha256:      strings.ToLower(sha),
	}
	s.hashMu.Unlock()
}

func regularFileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// prepare checks and, where necessary, downloads the token table, model and
// runtime. All network I/O is limited to these fixed resource URLs; no audio
// is ever involved.
func (s *assetStore) prepare(ctx context.Context, progress func(Progress)) error {
	s.prepareMu.Lock()
	defer s.prepareMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.modelDir(), 0o700); err != nil {
		return fmt.Errorf("创建模型目录失败: %w", err)
	}
	if err := os.MkdirAll(s.dllDir(), 0o700); err != nil {
		return fmt.Errorf("创建运行库目录失败: %w", err)
	}

	if !s.fileMatches(s.tokensPath(), s.sources.tokensSHA, s.sources.tokensSize, 0) {
		if err := s.downloadAndInstall(ctx, s.tokensPath(), s.sources.tokensURLs,
			"词表", ResourceTokens, s.sources.tokensSize, 0, s.sources.tokensSHA, progress); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.fileMatches(s.modelPath(), s.sources.modelSHA, s.sources.modelSize, 0) {
		if err := s.downloadAndInstall(ctx, s.modelPath(), s.sources.modelURLs,
			"模型", ResourceModel, s.sources.modelSize, 0, s.sources.modelSHA, progress); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if ready, _ := s.runtimeStatus(); !ready {
		if err := s.prepareRuntime(ctx, progress); err != nil {
			return err
		}
	}
	status := s.status()
	if !status.ModelReady || !status.RuntimeReady {
		return fmt.Errorf("语音资源校验未通过（模型就绪=%t，运行库就绪=%t）", status.ModelReady, status.RuntimeReady)
	}
	return nil
}

func (s *assetStore) downloadAndInstall(ctx context.Context, path string, urls []string,
	label, kind string, exactSize, minSize int64, wantSHA string, progress func(Progress)) error {
	tmp, err := s.fetchVerified(ctx, filepath.Dir(path), label, kind, urls, exactSize, minSize, wantSHA, progress)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	// Nothing touches path until the temporary file has passed size and SHA-256
	// verification, so a failed download can never overwrite a good old copy.
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("替换%s文件失败: %w", label, err)
	}
	s.remember(path, wantSHA)
	return nil
}

// fetchVerified tries urls in order and returns the path of a verified
// temporary file inside dir. The caller owns (and must remove or rename) it.
func (s *assetStore) fetchVerified(ctx context.Context, dir, label, kind string, urls []string,
	exactSize, minSize int64, wantSHA string, progress func(Progress)) (string, error) {
	if len(urls) == 0 {
		return "", fmt.Errorf("%s下载失败: 未配置下载地址", label)
	}
	var failures []error
	for _, rawURL := range urls {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		tmp, err := s.downloadAttempt(ctx, dir, label, kind, rawURL, exactSize, minSize, wantSHA, progress)
		if err == nil {
			return tmp, nil
		}
		failures = append(failures, fmt.Errorf("%s: %w", rawURL, err))
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%s下载失败（已尝试 %d 个地址）: %w", label, len(urls), errors.Join(failures...))
}

func (s *assetStore) downloadAttempt(ctx context.Context, dir, label, kind, rawURL string,
	exactSize, minSize int64, wantSHA string, progress func(Progress)) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建下载目录失败: %w", err)
	}
	attemptCtx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	client := s.client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %s", resp.Status)
	}

	tmpFile, err := os.CreateTemp(dir, ".voice-download-*")
	if err != nil {
		return "", fmt.Errorf("创建临时下载文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	keep := false
	defer func() {
		_ = tmpFile.Close()
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()

	total := resp.ContentLength
	if exactSize > 0 {
		total = exactSize
	} else if total <= 0 {
		total = -1
	}
	reporter := newProgressReporter(progress, kind, label, total)
	reporter.update(0, true)

	hasher := sha256.New()
	writer := io.MultiWriter(tmpFile, hasher)
	buf := make([]byte, 128<<10)
	var current int64
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			written, writeErr := writer.Write(buf[:n])
			current += int64(written)
			if writeErr != nil {
				return "", fmt.Errorf("写入临时下载文件失败: %w", writeErr)
			}
			reporter.update(current, false)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if attemptCtx.Err() != nil && ctx.Err() == nil {
				return "", fmt.Errorf("下载超时（%s）: %w", downloadTimeout, attemptCtx.Err())
			}
			return "", fmt.Errorf("读取下载内容失败: %w", readErr)
		}
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("关闭临时下载文件失败: %w", err)
	}
	if attemptCtx.Err() != nil && ctx.Err() == nil {
		return "", fmt.Errorf("下载超时（%s）: %w", downloadTimeout, attemptCtx.Err())
	}
	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if exactSize > 0 && current != exactSize {
		return "", fmt.Errorf("文件大小不符（期望 %d 字节，实际 %d 字节）", exactSize, current)
	}
	if minSize > 0 && current < minSize {
		return "", fmt.Errorf("下载文件不完整（%d 字节，至少需要 %d 字节）", current, minSize)
	}
	if !strings.EqualFold(gotSHA, wantSHA) {
		return "", fmt.Errorf("SHA-256 校验失败（期望 %s，实际 %s）", wantSHA, gotSHA)
	}
	reporter.update(current, true)
	keep = true
	return tmpPath, nil
}

type progressReporter struct {
	fn     func(Progress)
	kind   string
	label  string
	total  int64
	lastAt time.Time
}

func newProgressReporter(fn func(Progress), kind, label string, total int64) *progressReporter {
	return &progressReporter{fn: fn, kind: kind, label: label, total: total}
}

// update throttles callbacks to one per progressInterval unless force is true.
// The first and final updates are always delivered.
func (r *progressReporter) update(current int64, force bool) {
	if r == nil || r.fn == nil {
		return
	}
	now := time.Now()
	if !force && !r.lastAt.IsZero() && now.Sub(r.lastAt) < progressInterval {
		return
	}
	r.lastAt = now
	r.fn(Progress{Kind: r.kind, Label: r.label, Current: current, Total: r.total})
}

// prepareRuntime downloads (or reuses, via fetchVerified) the verified runtime
// archive and unpacks the three DLLs plus a manifest of their digests. The
// archive itself is temporary; only the DLLs and runtime.json are kept.
func (s *assetStore) prepareRuntime(ctx context.Context, progress func(Progress)) error {
	if err := os.MkdirAll(s.dllDir(), 0o700); err != nil {
		return fmt.Errorf("创建运行库目录失败: %w", err)
	}
	archivePath, err := s.fetchVerified(ctx, s.dllDir(), "运行库", ResourceRuntime,
		s.sources.runtimeURLs, 0, s.sources.runtimeMin, s.sources.runtimeSHA, progress)
	if err != nil {
		return err
	}
	defer os.Remove(archivePath)
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.installRuntimeArchive(archivePath)
}

// installRuntimeArchive validates the whole archive into a staging directory
// before replacing any installed DLL. A corrupt or incomplete archive leaves
// existing runtime files and their manifest untouched.
func (s *assetStore) installRuntimeArchive(archivePath string) error {
	dllDir := s.dllDir()
	wanted := make(map[string]bool, len(s.sources.dllNames))
	for _, name := range s.sources.dllNames {
		wanted[name] = true
	}
	staging, err := os.MkdirTemp(dllDir, ".voice-extract-")
	if err != nil {
		return fmt.Errorf("创建运行库解压目录失败: %w", err)
	}
	defer os.RemoveAll(staging)

	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("打开运行库归档失败: %w", err)
	}
	defer f.Close()
	decompress := s.archiveReader
	if decompress == nil {
		decompress = func(r io.Reader) io.Reader { return bzip2.NewReader(r) }
	}
	tr := tar.NewReader(decompress(f))
	digests := make(map[string]string, len(wanted))
	sizes := make(map[string]int64, len(wanted))
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取运行库归档失败: %w", err)
		}
		// Only allow-listed base names are extracted, so tar paths can never
		// escape the staging directory.
		name := filepath.Base(header.Name)
		if !wanted[name] || digests[name] != "" {
			continue
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			continue
		}
		if header.Size < 0 || header.Size > maxRuntimeMemberBytes {
			return fmt.Errorf("运行库文件 %s 大小无效（%d 字节）", name, header.Size)
		}
		stagedPath := filepath.Join(staging, name)
		out, err := os.OpenFile(stagedPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("创建运行库临时文件失败: %w", err)
		}
		written, copyErr := io.Copy(out, io.LimitReader(tr, maxRuntimeMemberBytes+1))
		closeErr := out.Close()
		if copyErr != nil {
			return fmt.Errorf("解压运行库文件 %s 失败: %w", name, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("写入运行库文件 %s 失败: %w", name, closeErr)
		}
		if written > maxRuntimeMemberBytes {
			return fmt.Errorf("运行库文件 %s 超过大小上限", name)
		}
		if written < s.sources.dllMin {
			return fmt.Errorf("运行库文件 %s 不完整（%d 字节）", name, written)
		}
		digest, err := sha256File(stagedPath)
		if err != nil {
			return fmt.Errorf("计算运行库文件 %s 摘要失败: %w", name, err)
		}
		digests[name] = digest
		sizes[name] = written
	}
	for _, name := range s.sources.dllNames {
		if digests[name] == "" {
			return fmt.Errorf("运行库归档缺少 %s", name)
		}
	}

	// Every member is present and validated; only now replace installed DLLs.
	for _, name := range s.sources.dllNames {
		if err := installRuntimeFile(filepath.Join(staging, name), filepath.Join(dllDir, name)); err != nil {
			return fmt.Errorf("安装运行库文件 %s 失败: %w", name, err)
		}
	}
	manifest := runtimeManifest{
		ArchiveSHA256: strings.ToLower(s.sources.runtimeSHA),
		Files:         make(map[string]runtimeFileStamp, len(s.sources.dllNames)),
	}
	for _, name := range s.sources.dllNames {
		manifest.Files[name] = runtimeFileStamp{Size: sizes[name], SHA256: digests[name]}
	}
	// The manifest is written last: until it matches the new files, status
	// reports the runtime as not ready instead of trusting mixed versions.
	if err := s.writeRuntimeManifest(manifest); err != nil {
		return err
	}
	for _, name := range s.sources.dllNames {
		s.remember(filepath.Join(dllDir, name), digests[name])
	}
	return nil
}

// installRuntimeFile replaces a runtime DLL after the whole archive has been
// verified. On Windows a scanner or a just-released module handle can briefly
// deny rename-over-existing. Retry and, after the first failed replacement,
// clear the old target explicitly so a valid archive is not rejected spuriously.
func installRuntimeFile(stagedPath, targetPath string) error {
	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		if err := os.Rename(stagedPath, targetPath); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if attempt >= 1 {
			_ = os.Chmod(targetPath, 0o600)
			_ = os.Remove(targetPath)
		}
		time.Sleep(time.Duration(attempt+1) * 25 * time.Millisecond)
	}
	return lastErr
}
