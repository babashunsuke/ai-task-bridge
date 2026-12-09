// Package storage は共通ストレージ(ファイル保存)を扱います。
// パストラバーサル・シンボリックリンク脱出・サイズ超過を防ぎます。
package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
)

// ValidCategories は保存先サブディレクトリです。
var ValidCategories = map[string]bool{
	"input": true, "output": true, "logs": true, "attachments": true,
	"screenshots": true, "recordings": true,
}

var (
	safeName   = regexp.MustCompile(`^[A-Za-z0-9._-][A-Za-z0-9._ -]{0,199}$`)
	safeTaskID = regexp.MustCompile(`^TASK-[0-9]{6,}$`)
	safeKey    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
)

// Store は共通ストレージ実装です。
type Store struct {
	root         string
	maxFileBytes int64
	// maxUploadBytes は MCP 経由(upload_artifact)で受け付ける上限です。
	// 0 の場合は maxFileBytes と同じ扱いになります。
	maxUploadBytes int64
	maxTotalBytes  int64
}

// Options はストレージの設定です。
type Options struct {
	Root           string
	MaxFileBytes   int64
	MaxUploadBytes int64
	MaxTotalBytes  int64
}

// New はストレージを生成します。root はあらかじめ作成します。
func New(opt Options) (*Store, error) {
	root := opt.Root
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("storage root は絶対パスである必要があります: %s", root)
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("storage root を作成できません: %w", err)
	}
	s := &Store{
		root:           filepath.Clean(root),
		maxFileBytes:   opt.MaxFileBytes,
		maxUploadBytes: opt.MaxUploadBytes,
		maxTotalBytes:  opt.MaxTotalBytes,
	}
	// root 自体がシンボリックリンクなら解決した実体を基準にする。
	if resolved, err := filepath.EvalSymlinks(s.root); err == nil {
		s.root = resolved
	}
	return s, nil
}

// Root はストレージルートを返します。
func (s *Store) Root() string { return s.root }

// UploadLimit は MCP 経由のアップロード上限を返します。
func (s *Store) UploadLimit() int64 {
	if s.maxUploadBytes > 0 {
		return s.maxUploadBytes
	}
	return s.maxFileBytes
}

// validateKey はプロジェクトキーやタスクIDを検証します。
func validateKey(kind, v string) error {
	if v == "" || strings.Contains(v, "..") || strings.ContainsAny(v, "/\\") {
		return bridgeerr.New(bridgeerr.CodePathRejected, false,
			"%s に不正な文字が含まれています: %q", kind, v)
	}
	return nil
}

// sanitizeFilename はファイル名からディレクトリ成分を除去します。
func sanitizeFilename(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", bridgeerr.Invalid("filename は必須です")
	}
	// パス区切りや .. を拒否する(allow-list 方式)。
	base := filepath.Base(name)
	if base != name || base == "." || base == ".." || strings.Contains(name, "..") {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"filename にパスを含めることはできません: %q", name)
	}
	if !safeName.MatchString(base) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"filename に使用できない文字が含まれています: %q", name)
	}
	return base, nil
}

// EnsureRunDirs は {project}/{task}/run-NNN/{input,output,logs,attachments,screenshots,recordings}
// を作成し、run ディレクトリの相対パスを返します。
func (s *Store) EnsureRunDirs(project, taskID string, run int) (string, error) {
	if err := validateKey("project", project); err != nil {
		return "", err
	}
	if !safeKey.MatchString(project) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "project 名が不正です: %q", project)
	}
	if !safeTaskID.MatchString(taskID) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "task_id が不正です: %q", taskID)
	}
	if run < 0 || run > 999999 {
		return "", bridgeerr.Invalid("run が不正です: %d", run)
	}
	rel := filepath.Join(project, taskID, fmt.Sprintf("run-%03d", run))
	abs := filepath.Join(s.root, rel)
	for cat := range ValidCategories {
		if err := os.MkdirAll(filepath.Join(abs, cat), 0o750); err != nil {
			return "", fmt.Errorf("ディレクトリを作成できません: %w", err)
		}
	}
	return rel, nil
}

// resolve は相対パスを root 配下に解決し、脱出を防ぎます。
func (s *Store) resolve(relPath string) (string, error) {
	if relPath == "" {
		return "", bridgeerr.Invalid("path は必須です")
	}
	if filepath.IsAbs(relPath) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"絶対パスは使用できません: %s", relPath)
	}
	clean := filepath.Clean(relPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "パスが不正です: %s", relPath)
	}
	abs := filepath.Join(s.root, clean)
	relToRoot, err := filepath.Rel(s.root, abs)
	if err != nil || strings.HasPrefix(relToRoot, "..") {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "パスが保存領域外です: %s", relPath)
	}
	// シンボリックリンク脱出の検査: 中間ディレクトリまで実体解決して root 配下かを確認する。
	dir := filepath.Dir(abs)
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "パスを解決できません: %s", relPath)
		}
	} else if !within(s.root, resolvedDir) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"シンボリックリンクが保存領域外を指しています: %s", relPath)
	}
	if info, lerr := os.Lstat(abs); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"シンボリックリンクは扱えません: %s", relPath)
	}
	return abs, nil
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// WriteArtifact はバイト列を保存し、(相対パス, 絶対パス) を返します。
func (s *Store) WriteArtifact(project, taskID string, run int, category, filename string, data []byte) (string, string, error) {
	if !ValidCategories[category] {
		return "", "", bridgeerr.Invalid("category が不正です: %s", category)
	}
	// MCP 経由(upload_artifact)の上限。JSON で受け取るため小さく抑える。
	if limit := s.UploadLimit(); limit > 0 && int64(len(data)) > limit {
		return "", "", bridgeerr.New(bridgeerr.CodeFileTooLarge, false,
			"アップロードサイズが上限を超えています(%d > %d bytes)。"+
				"大きいファイルは共通ストレージに置き register_artifact で登録してください",
			len(data), limit)
	}
	if s.maxFileBytes > 0 && int64(len(data)) > s.maxFileBytes {
		return "", "", bridgeerr.New(bridgeerr.CodeFileTooLarge, false,
			"ファイルサイズが上限を超えています(%d > %d)", len(data), s.maxFileBytes)
	}
	name, err := sanitizeFilename(filename)
	if err != nil {
		return "", "", err
	}
	relRun, err := s.EnsureRunDirs(project, taskID, run)
	if err != nil {
		return "", "", err
	}
	rel := filepath.Join(relRun, category, name)
	abs, err := s.resolve(rel)
	if err != nil {
		return "", "", err
	}
	if s.maxTotalBytes > 0 {
		used, err := s.UsedBytes()
		if err != nil {
			return "", "", err
		}
		if used+int64(len(data)) > s.maxTotalBytes {
			return "", "", bridgeerr.New(bridgeerr.CodeStorageQuota, false,
				"ストレージ容量上限を超えます(使用 %d / 上限 %d)", used, s.maxTotalBytes)
		}
	}
	if err := writeFileAtomic(abs, data); err != nil {
		return "", "", err
	}
	return filepath.ToSlash(rel), abs, nil
}

func writeFileAtomic(abs string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(abs), ".upload-*")
	if err != nil {
		return fmt.Errorf("ファイルを作成できません: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o640); err != nil {
		return err
	}
	return os.Rename(tmpName, abs)
}

// VerifyRegistered はファイルを検証し、サイズと SHA-256 を返します。
func (s *Store) VerifyRegistered(relPath string) (int64, string, error) {
	abs, err := s.resolve(relPath)
	if err != nil {
		return 0, "", err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return 0, "", bridgeerr.NotFound("ファイルが見つかりません: %s", relPath)
	}
	if !info.Mode().IsRegular() {
		return 0, "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"通常ファイルではありません: %s", relPath)
	}
	if s.maxFileBytes > 0 && info.Size() > s.maxFileBytes {
		return 0, "", bridgeerr.New(bridgeerr.CodeFileTooLarge, false,
			"ファイルサイズが上限を超えています(%d > %d)", info.Size(), s.maxFileBytes)
	}
	sum, err := hashFile(abs)
	if err != nil {
		return 0, "", err
	}
	return info.Size(), sum, nil
}

func hashFile(abs string) (string, error) {
	f, err := os.Open(abs)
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

// ReadArtifact は相対パスのファイルを読み出します(サイズ上限あり)。
func (s *Store) ReadArtifact(relPath string) ([]byte, error) {
	abs, err := s.resolve(relPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, bridgeerr.NotFound("ファイルが見つかりません: %s", relPath)
	}
	if !info.Mode().IsRegular() {
		return nil, bridgeerr.New(bridgeerr.CodePathRejected, false, "通常ファイルではありません: %s", relPath)
	}
	if s.maxFileBytes > 0 && info.Size() > s.maxFileBytes {
		return nil, bridgeerr.New(bridgeerr.CodeFileTooLarge, false,
			"ファイルサイズが上限を超えています: %d", info.Size())
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// UsedBytes は保存領域の使用バイト数を返します(ブロックサイズ基準)。
func (s *Store) UsedBytes() (int64, error) {
	var total int64
	err := filepath.WalkDir(s.root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// FreeBytes は保存領域の空き容量を返します。
func (s *Store) FreeBytes() (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.root, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
