package messaging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsTextFile_RejectsPDF(t *testing.T) {
	pdf := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	if isTextFile("Akulaku公司介绍.pdf", pdf) {
		t.Fatal("PDF must not be treated as text")
	}
	if shouldInlineFileContent("Akulaku公司介绍.pdf", pdf) {
		t.Fatal("PDF must not be inlined into the prompt")
	}
}

func TestShouldInlineFileContent_SizeCap(t *testing.T) {
	small := []byte("hello notes")
	if !shouldInlineFileContent("notes.txt", small) {
		t.Fatal("expected small text file to be inlined")
	}
	large := []byte(strings.Repeat("a", maxInlineFileBytes+1))
	if shouldInlineFileContent("notes.txt", large) {
		t.Fatal("expected oversized text file not to be inlined")
	}
}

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

func TestInboxInventory_RemembersAndClears(t *testing.T) {
	h := NewHandler(nil, nil)
	const key = "bot:user"
	h.rememberInboxFile(key, "图片", "20260911-144305_image.jpg", "/home/claude/.weclaw/workspace/inbox/u/20260911-144305_image.jpg")
	h.rememberInboxFile(key, "图片", "20260911-144410_image.jpg", "/home/claude/.weclaw/workspace/inbox/u/20260911-144410_image.jpg")

	got := h.formatInboxInventory(key)
	if !strings.Contains(got, "20260911-144305_image.jpg") || !strings.Contains(got, "20260911-144410_image.jpg") {
		t.Fatalf("inventory missing paths:\n%s", got)
	}
	if !strings.Contains(got, "单独一行输出对应绝对路径") {
		t.Fatalf("inventory missing send instruction:\n%s", got)
	}

	merged := h.withInboxContext(key, "把西瓜的图片发我")
	if !strings.HasSuffix(merged, "把西瓜的图片发我") {
		t.Fatalf("user text should be kept, got %q", merged)
	}

	h.clearInbox(key)
	if got := h.formatInboxInventory(key); got != "" {
		t.Fatalf("expected empty inventory after clear, got %q", got)
	}
}

func TestWithInboxContext_Empty(t *testing.T) {
	h := NewHandler(nil, nil)
	if got := h.withInboxContext("bot:user", "hello"); got != "hello" {
		t.Fatalf("got %q", got)
	}
}
