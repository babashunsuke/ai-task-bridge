// Package storage manages shared storage for files.
// It prevents path traversal, symlink escapes, and oversize files.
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

// ValidCategories are the storage subdirectories.
var ValidCategories = map[string]bool{
	"input": true, "output": true, "logs": true, "attachments": true,
	"screenshots": true, "recordings": true,
}

var (
	safeName   = regexp.MustCompile(`^[A-Za-z0-9._-][A-Za-z0-9._ -]{0,199}$`)
	safeTaskID = regexp.MustCompile(`^TASK-[0-9]{6,}$`)
	safeKey    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
)

// Store implements shared storage.
type Store struct {
	root         string
	maxFileBytes int64
	// maxUploadBytes is the limit for uploads received over MCP (upload_artifact).
	// When 0, it falls back to maxFileBytes.
	maxUploadBytes int64
	maxTotalBytes  int64
}

// Options configures storage.
type Options struct {
	Root           string
	MaxFileBytes   int64
	MaxUploadBytes int64
	MaxTotalBytes  int64
}

// New creates storage, creating the root if necessary.
func New(opt Options) (*Store, error) {
	root := opt.Root
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("storage root must be an absolute path: %s", root)
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("cannot create the storage root: %w", err)
	}
	s := &Store{
		root:           filepath.Clean(root),
		maxFileBytes:   opt.MaxFileBytes,
		maxUploadBytes: opt.MaxUploadBytes,
		maxTotalBytes:  opt.MaxTotalBytes,
	}
	// If the root itself is a symlink, use the resolved target as the base.
	if resolved, err := filepath.EvalSymlinks(s.root); err == nil {
		s.root = resolved
	}
	return s, nil
}

// Root returns the storage root.
func (s *Store) Root() string { return s.root }

// UploadLimit returns the limit for uploads over MCP.
func (s *Store) UploadLimit() int64 {
	if s.maxUploadBytes > 0 {
		return s.maxUploadBytes
	}
	return s.maxFileBytes
}

// validateKey validates a project key or task ID.
func validateKey(kind, v string) error {
	if v == "" || strings.Contains(v, "..") || strings.ContainsAny(v, "/\\") {
		return bridgeerr.New(bridgeerr.CodePathRejected, false,
			"invalid character in %s: %q", kind, v)
	}
	return nil
}

// sanitizeFilename strips directory components from a file name.
func sanitizeFilename(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", bridgeerr.Invalid("filename is required")
	}
	// Reject path separators and ".." using an allow-list.
	base := filepath.Base(name)
	if base != name || base == "." || base == ".." || strings.Contains(name, "..") {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"filename must not contain a path: %q", name)
	}
	if !safeName.MatchString(base) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"filename contains unsupported characters: %q", name)
	}
	return base, nil
}

// EnsureRunDirs creates {project}/{task}/run-NNN/{input,output,logs,attachments,screenshots,recordings}
// and returns the relative path of the run directory.
func (s *Store) EnsureRunDirs(project, taskID string, run int) (string, error) {
	if err := validateKey("project", project); err != nil {
		return "", err
	}
	if !safeKey.MatchString(project) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "invalid project name: %q", project)
	}
	if !safeTaskID.MatchString(taskID) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "invalid task_id: %q", taskID)
	}
	if run < 0 || run > 999999 {
		return "", bridgeerr.Invalid("invalid run: %d", run)
	}
	rel := filepath.Join(project, taskID, fmt.Sprintf("run-%03d", run))
	abs := filepath.Join(s.root, rel)
	for cat := range ValidCategories {
		if err := os.MkdirAll(filepath.Join(abs, cat), 0o750); err != nil {
			return "", fmt.Errorf("cannot create the directory: %w", err)
		}
	}
	return rel, nil
}

// resolve maps a relative path under the root and prevents escapes.
func (s *Store) resolve(relPath string) (string, error) {
	if relPath == "" {
		return "", bridgeerr.Invalid("path is required")
	}
	if filepath.IsAbs(relPath) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"absolute paths are not allowed: %s", relPath)
	}
	clean := filepath.Clean(relPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "invalid path: %s", relPath)
	}
	abs := filepath.Join(s.root, clean)
	relToRoot, err := filepath.Rel(s.root, abs)
	if err != nil || strings.HasPrefix(relToRoot, "..") {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "path is outside the storage root: %s", relPath)
	}
	// Symlink escape check: resolve parent directories and confirm they stay under the root.
	dir := filepath.Dir(abs)
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", bridgeerr.New(bridgeerr.CodePathRejected, false, "cannot resolve the path: %s", relPath)
		}
	} else if !within(s.root, resolvedDir) {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"a symbolic link points outside the storage root: %s", relPath)
	}
	if info, lerr := os.Lstat(abs); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"symbolic links are not supported: %s", relPath)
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

// WriteArtifact stores bytes and returns (relative path, absolute path).
func (s *Store) WriteArtifact(project, taskID string, run int, category, filename string, data []byte) (string, string, error) {
	if !ValidCategories[category] {
		return "", "", bridgeerr.Invalid("invalid category: %s", category)
	}
	// Limit for uploads over MCP; kept small because they arrive as JSON.
	if limit := s.UploadLimit(); limit > 0 && int64(len(data)) > limit {
		return "", "", bridgeerr.New(bridgeerr.CodeFileTooLarge, false,
			"upload exceeds the limit (%d > %d bytes). "+
				"Put large files in shared storage and register them with register_artifact.",
			len(data), limit)
	}
	if s.maxFileBytes > 0 && int64(len(data)) > s.maxFileBytes {
		return "", "", bridgeerr.New(bridgeerr.CodeFileTooLarge, false,
			"file exceeds the size limit (%d > %d)", len(data), s.maxFileBytes)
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
				"storage quota exceeded (used %d / limit %d)", used, s.maxTotalBytes)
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
		return fmt.Errorf("cannot create the file: %w", err)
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

// VerifyRegistered verifies a file and returns its size and SHA-256.
func (s *Store) VerifyRegistered(relPath string) (int64, string, error) {
	abs, err := s.resolve(relPath)
	if err != nil {
		return 0, "", err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return 0, "", bridgeerr.NotFound("file not found: %s", relPath)
	}
	if !info.Mode().IsRegular() {
		return 0, "", bridgeerr.New(bridgeerr.CodePathRejected, false,
			"not a regular file: %s", relPath)
	}
	if s.maxFileBytes > 0 && info.Size() > s.maxFileBytes {
		return 0, "", bridgeerr.New(bridgeerr.CodeFileTooLarge, false,
			"file exceeds the size limit (%d > %d)", info.Size(), s.maxFileBytes)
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

// ReadArtifact reads a file by relative path (subject to the size limit).
func (s *Store) ReadArtifact(relPath string) ([]byte, error) {
	abs, err := s.resolve(relPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, bridgeerr.NotFound("file not found: %s", relPath)
	}
	if !info.Mode().IsRegular() {
		return nil, bridgeerr.New(bridgeerr.CodePathRejected, false, "not a regular file: %s", relPath)
	}
	if s.maxFileBytes > 0 && info.Size() > s.maxFileBytes {
		return nil, bridgeerr.New(bridgeerr.CodeFileTooLarge, false,
			"file exceeds the size limit: %d", info.Size())
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// UsedBytes returns the bytes used in the storage root.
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

// FreeBytes returns the free space in the storage root.
func (s *Store) FreeBytes() (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.root, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
