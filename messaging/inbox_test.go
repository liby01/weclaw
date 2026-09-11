package messaging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSanitizeInboxUser(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"o9cq804If2uESpt4xwWanx0eJaLI@im.wechat", "o9cq804If2uESpt4xwWanx0eJaLI"},
		{"user-name_1@im.wechat", "user-name_1"},
		{"../..@im.wechat", "unknown"},
		{"", "unknown"},
		{"@im.wechat", "unknown"},
	}
	for _, tt := range tests {
		if got := sanitizeInboxUser(tt.in); got != tt.want {
			t.Errorf("sanitizeInboxUser(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSanitizeInboxFileName(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"Tiktok 账号注册操作流程.pdf", "Tiktok 账号注册操作流程.pdf"},
		{"../../etc/passwd", "passwd"},
		{"", "file"},
		{".", "file"},
		{"a/b\\c.txt", "c.txt"},
	}
	for _, tt := range tests {
		if got := sanitizeInboxFileName(tt.in); got != tt.want {
			t.Errorf("sanitizeInboxFileName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSaveIncomingFile(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 9, 11, 12, 5, 31, 0, time.Local)
	path, err := saveIncomingFile(root, "o9cq804If2uESpt4xwWanx0eJaLI@im.wechat", "Tiktok 账号注册操作流程.pdf", []byte("%PDF-1.4"), now)
	if err != nil {
		t.Fatal(err)
	}
	wantSuffix := filepath.Join("inbox", "o9cq804If2uESpt4xwWanx0eJaLI", "20260911-120531_Tiktok 账号注册操作流程.pdf")
	if !strings.HasSuffix(path, wantSuffix) {
		t.Fatalf("path %q does not end with %q", path, wantSuffix)
	}
	if !filepath.IsAbs(path) {
		t.Fatalf("expected absolute path, got %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "%PDF-1.4" {
		t.Fatalf("file content = %q", data)
	}
}

func TestSaveIncomingFile_ImageName(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 9, 11, 14, 22, 0, 0, time.Local)
	path, err := saveIncomingFile(root, "u@im.wechat", "image.jpg", []byte("\xff\xd8\xff"), now)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "20260911-142200_image.jpg" {
		t.Fatalf("got basename %q", filepath.Base(path))
	}
}

func TestSaveIncomingFile_UniqueName(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 9, 11, 12, 5, 31, 0, time.Local)
	first, err := saveIncomingFile(root, "u@im.wechat", "a.pdf", []byte("1"), now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := saveIncomingFile(root, "u@im.wechat", "a.pdf", []byte("2"), now)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("expected unique paths, both %q", first)
	}
	if !strings.Contains(filepath.Base(second), "-2") {
		t.Fatalf("expected collision suffix in %q", second)
	}
}
