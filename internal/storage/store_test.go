package storage_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/babashunsuke/ai-task-bridge/internal/bridgeerr"
	"github.com/babashunsuke/ai-task-bridge/internal/storage"
)

func newStore(t *testing.T) *storage.Store {
	t.Helper()
	s, err := storage.New(storage.Options{Root: filepath.Join(t.TempDir(), "exchange"), MaxFileBytes: 1 << 20, MaxUploadBytes: 1 << 20, MaxTotalBytes: 10 << 20})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWriteAndVerifyArtifact(t *testing.T) {
	s := newStore(t)
	rel, abs, err := s.WriteArtifact("sample-product", "TASK-000001", 1, "logs", "test.log", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	want := "sample-product/TASK-000001/run-001/logs/test.log"
	if filepath.ToSlash(rel) != want {
		t.Fatalf("unexpected path: %s", rel)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("the file was not created: %v", err)
	}
	size, sum, err := s.VerifyRegistered(rel)
	if err != nil {
		t.Fatal(err)
	}
	if size != 5 {
		t.Fatalf("unexpected size: %d", size)
	}
	// sha256("hello")
	const wantSum = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if sum != wantSum {
		t.Fatalf("invalid SHA-256: %s", sum)
	}
	data, err := s.ReadArtifact(rel)
	if err != nil || string(data) != "hello" {
		t.Fatalf("read failed: %v %q", err, data)
	}
}

func TestRejectPathTraversal(t *testing.T) {
	s := newStore(t)
	cases := []string{
		"../../etc/passwd",
		"/etc/passwd",
		"sample-product/../../etc/passwd",
		"../outside.txt",
	}
	for _, c := range cases {
		if _, _, err := s.VerifyRegistered(c); err == nil {
			t.Fatalf("path %q was not rejected", c)
		}
		if _, err := s.ReadArtifact(c); err == nil {
			t.Fatalf("read path %q was not rejected", c)
		}
	}
	if _, _, err := s.WriteArtifact("sample-product", "TASK-000001", 1, "logs", "../evil.log", []byte("x")); err == nil {
		t.Fatal("a filename containing a path was not rejected")
	}
	if _, _, err := s.WriteArtifact("sample-product", "TASK-000001", 1, "../logs", "a.log", []byte("x")); err == nil {
		t.Fatal("the category was not rejected")
	}
	if _, _, err := s.WriteArtifact("../evil", "TASK-000001", 1, "logs", "a.log", []byte("x")); err == nil {
		t.Fatal("project name traversal was not rejected")
	}
	if _, _, err := s.WriteArtifact("sample-product", "../../evil", 1, "logs", "a.log", []byte("x")); err == nil {
		t.Fatal("task_id traversal was not rejected")
	}
}

func TestRejectSymlinkEscape(t *testing.T) {
	root := filepath.Join(t.TempDir(), "exchange")
	s, err := storage.New(storage.Options{Root: root, MaxFileBytes: 1 << 20, MaxUploadBytes: 1 << 20, MaxTotalBytes: 10 << 20})
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// create a symlink inside the storage root pointing outside
	linkPath := filepath.Join(root, "sample-product")
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skip("cannot create a symbolic link: ", err)
	}
	if _, _, err := s.VerifyRegistered("sample-product/secret.txt"); err == nil {
		t.Fatal("an escape through a symlink was not rejected")
	}
	// reading through the symlink itself is also rejected
	if _, err := s.ReadArtifact("sample-product/secret.txt"); err == nil {
		t.Fatal("reading through a symlink was allowed")
	}
}

func TestFileSizeLimit(t *testing.T) {
	s, err := storage.New(storage.Options{Root: t.TempDir(), MaxFileBytes: 10})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = s.WriteArtifact("sample-product", "TASK-000001", 1, "logs", "big.log",
		[]byte("0123456789012345678901234567890"))
	if err == nil {
		t.Fatal("an oversize file was not rejected")
	}
	be := bridgeerr.As(err)
	if be.Code != bridgeerr.CodeFileTooLarge {
		t.Fatalf("unexpected error code: %s", be.Code)
	}
}

// TestUploadLimitIsEnforced verifies that the limit for uploads over MCP
// is enforced more strictly than max_file_bytes.
func TestUploadLimitIsEnforced(t *testing.T) {
	s, err := storage.New(storage.Options{
		Root:           t.TempDir(),
		MaxFileBytes:   1 << 20, // 1MiB (for register_artifact)
		MaxUploadBytes: 16,      // uploads over MCP are limited to 16 bytes
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.UploadLimit(); got != 16 {
		t.Fatalf("unexpected upload limit: %d", got)
	}
	// 16 bytes is accepted
	if _, _, err := s.WriteArtifact("sample-product", "TASK-000001", 1, "logs", "ok.log",
		[]byte("0123456789abcdef")); err != nil {
		t.Fatalf("an upload within the limit failed: %v", err)
	}
	// 17 bytes is rejected
	_, _, err = s.WriteArtifact("sample-product", "TASK-000001", 1, "logs", "big.log",
		[]byte("0123456789abcdefg"))
	if err == nil {
		t.Fatal("an upload over the limit was accepted")
	}
	be := bridgeerr.As(err)
	if be.Code != bridgeerr.CodeFileTooLarge {
		t.Fatalf("unexpected error code: %s", be.Code)
	}
}

// TestUploadLimitFallsBackToMaxFile verifies that when max_upload_bytes is unset
// max_file_bytes is used as the limit.
func TestUploadLimitFallsBackToMaxFile(t *testing.T) {
	s, err := storage.New(storage.Options{Root: t.TempDir(), MaxFileBytes: 32})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.UploadLimit(); got != 32 {
		t.Fatalf("unexpected fallback limit: %d", got)
	}
}
