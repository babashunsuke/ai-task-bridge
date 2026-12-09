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
	s, err := storage.New(filepath.Join(t.TempDir(), "exchange"), 1<<20, 10<<20)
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
		t.Fatalf("パスが想定と異なります: %s", rel)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("ファイルが作成されていません: %v", err)
	}
	size, sum, err := s.VerifyRegistered(rel)
	if err != nil {
		t.Fatal(err)
	}
	if size != 5 {
		t.Fatalf("サイズが不正です: %d", size)
	}
	// sha256("hello")
	const wantSum = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if sum != wantSum {
		t.Fatalf("SHA-256 が不正です: %s", sum)
	}
	data, err := s.ReadArtifact(rel)
	if err != nil || string(data) != "hello" {
		t.Fatalf("読み出しに失敗しました: %v %q", err, data)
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
			t.Fatalf("パス %q が拒否されていません", c)
		}
		if _, err := s.ReadArtifact(c); err == nil {
			t.Fatalf("読み出しパス %q が拒否されていません", c)
		}
	}
	if _, _, err := s.WriteArtifact("sample-product", "TASK-000001", 1, "logs", "../evil.log", []byte("x")); err == nil {
		t.Fatal("filename にパスが含まれる場合が拒否されていません")
	}
	if _, _, err := s.WriteArtifact("sample-product", "TASK-000001", 1, "../logs", "a.log", []byte("x")); err == nil {
		t.Fatal("category が拒否されていません")
	}
	if _, _, err := s.WriteArtifact("../evil", "TASK-000001", 1, "logs", "a.log", []byte("x")); err == nil {
		t.Fatal("project 名のトラバーサルが拒否されていません")
	}
	if _, _, err := s.WriteArtifact("sample-product", "../../evil", 1, "logs", "a.log", []byte("x")); err == nil {
		t.Fatal("task_id のトラバーサルが拒否されていません")
	}
}

func TestRejectSymlinkEscape(t *testing.T) {
	root := filepath.Join(t.TempDir(), "exchange")
	s, err := storage.New(root, 1<<20, 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 保存領域内に外部を指すシンボリックリンクを作る
	linkPath := filepath.Join(root, "sample-product")
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skip("シンボリックリンクを作成できません: ", err)
	}
	if _, _, err := s.VerifyRegistered("sample-product/secret.txt"); err == nil {
		t.Fatal("シンボリックリンク経由の脱出が拒否されていません")
	}
	// シンボリックリンクそのものの読み出しも拒否する
	if _, err := s.ReadArtifact("sample-product/secret.txt"); err == nil {
		t.Fatal("シンボリックリンク経由の読み出しが許可されています")
	}
}

func TestFileSizeLimit(t *testing.T) {
	s, err := storage.New(t.TempDir(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = s.WriteArtifact("sample-product", "TASK-000001", 1, "logs", "big.log",
		[]byte("0123456789012345678901234567890"))
	if err == nil {
		t.Fatal("サイズ上限超過が拒否されていません")
	}
	be := bridgeerr.As(err)
	if be.Code != bridgeerr.CodeFileTooLarge {
		t.Fatalf("エラーコードが想定外です: %s", be.Code)
	}
}
