package messaging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractLocalAttachmentPaths(t *testing.T) {
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "report.pdf")
	txtPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(pdfPath, []byte("pdf"), 0o644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	if err := os.WriteFile(txtPath, []byte("txt"), 0o644); err != nil {
		t.Fatalf("write txt: %v", err)
	}

	reply := strings.Join([]string{
		"这里是内联路径，不应该命中 " + pdfPath,
		pdfPath,
		"1. " + txtPath,
		txtPath,
		"file://" + pdfPath,
		filepath.Join(dir, "missing.pdf"),
		filepath.Join(dir, "folder"),
	}, "\n")

	got := extractLocalAttachmentPaths(reply)
	if len(got) != 2 {
		t.Fatalf("expected 2 paths, got %d (%v)", len(got), got)
	}
	if got[0] != pdfPath {
		t.Fatalf("got[0] = %q, want %q", got[0], pdfPath)
	}
	if got[1] != txtPath {
		t.Fatalf("got[1] = %q, want %q", got[1], txtPath)
	}
}

func TestExtractSendableFilePaths(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "photo.png")
	jpgPath := filepath.Join(dir, "pic.jpg")
	binPath := filepath.Join(dir, "app.bin")
	if err := os.WriteFile(imgPath, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jpgPath, []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte{0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Single bare path -> should extract
	got := extractSendableFilePaths(imgPath)
	if len(got) != 1 || got[0] != imgPath {
		t.Errorf("single path: expected [%s], got %v", imgPath, got)
	}

	// Multiple paths, one per line -> should extract all
	got = extractSendableFilePaths(imgPath + "\n" + jpgPath)
	if len(got) != 2 {
		t.Errorf("multi path: expected 2, got %v", got)
	}

	// Mixed text and path -> should return nil (don't intercept)
	got = extractSendableFilePaths("把 " + imgPath + " 发给我")
	if got != nil {
		t.Errorf("mixed text: expected nil, got %v", got)
	}

	// Unsupported extension -> nil
	got = extractSendableFilePaths(binPath)
	if got != nil {
		t.Errorf("unsupported ext: expected nil, got %v", got)
	}

	// Non-existent file -> nil
	got = extractSendableFilePaths(filepath.Join(dir, "missing.png"))
	if got != nil {
		t.Errorf("missing file: expected nil, got %v", got)
	}

	// Directory -> nil
	got = extractSendableFilePaths(filepath.Join(dir, "subdir"))
	if got != nil {
		t.Errorf("directory: expected nil, got %v", got)
	}

	// Relative path -> nil
	got = extractSendableFilePaths("photo.png")
	if got != nil {
		t.Errorf("relative path: expected nil, got %v", got)
	}

	// Empty text -> nil
	got = extractSendableFilePaths("")
	if got != nil {
		t.Errorf("empty text: expected nil, got %v", got)
	}

	// Path with blank lines -> should still extract
	got = extractSendableFilePaths("\n" + imgPath + "\n\n")
	if len(got) != 1 || got[0] != imgPath {
		t.Errorf("path with blanks: expected [%s], got %v", imgPath, got)
	}
}

func TestExtractReplyAttachmentPaths_BacktickInline(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "huiyuan.png")
	if err := os.WriteFile(imgPath, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Backtick-wrapped relative filename inline in a sentence
	reply := "这就是 `huiyuan.png` 的内容——一个动漫风格的少女插画"
	got := extractReplyAttachmentPaths(reply, []string{dir})
	if len(got) != 1 || got[0] != imgPath {
		t.Errorf("backtick inline: expected [%s], got %v", imgPath, got)
	}
}

func TestExtractReplyAttachmentPaths_BacktickAbsolute(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(imgPath, []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}

	reply := "Here is the file: `" + imgPath + "`"
	got := extractReplyAttachmentPaths(reply, nil)
	if len(got) != 1 || got[0] != imgPath {
		t.Errorf("backtick absolute: expected [%s], got %v", imgPath, got)
	}
}

func TestExtractReplyAttachmentPaths_BareRelative(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(imgPath, []byte("pdf"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Bare filename on its own line
	reply := "report.pdf"
	got := extractReplyAttachmentPaths(reply, []string{dir})
	if len(got) != 1 || got[0] != imgPath {
		t.Errorf("bare relative: expected [%s], got %v", imgPath, got)
	}
}

func TestExtractReplyAttachmentPaths_AbsoluteOnLine(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "photo.png")
	if err := os.WriteFile(imgPath, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	reply := "Here is the image:\n" + imgPath + "\nDone."
	got := extractReplyAttachmentPaths(reply, nil)
	if len(got) != 1 || got[0] != imgPath {
		t.Errorf("absolute on line: expected [%s], got %v", imgPath, got)
	}
}

func TestExtractReplyAttachmentPaths_NoDuplicates(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "img.png")
	if err := os.WriteFile(imgPath, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Same file referenced multiple ways
	reply := imgPath + "\n`img.png`\nimg.png"
	got := extractReplyAttachmentPaths(reply, []string{dir})
	if len(got) != 1 {
		t.Errorf("dedup: expected 1, got %d (%v)", len(got), got)
	}
}

func TestExtractReplyAttachmentPaths_UnsupportedExt(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "app.bin")
	if err := os.WriteFile(binPath, []byte{0x00}, 0o644); err != nil {
		t.Fatal(err)
	}

	reply := "`app.bin`"
	got := extractReplyAttachmentPaths(reply, []string{dir})
	if len(got) != 0 {
		t.Errorf("unsupported ext: expected 0, got %v", got)
	}
}

func TestExtractReplyAttachmentPaths_NonExistent(t *testing.T) {
	dir := t.TempDir()
	reply := "`missing.png`"
	got := extractReplyAttachmentPaths(reply, []string{dir})
	if len(got) != 0 {
		t.Errorf("non-existent: expected 0, got %v", got)
	}
}

func TestIsAllowedAttachmentPath(t *testing.T) {
	workspaceRoot := filepath.Join(t.TempDir(), "workspace")
	otherRoot := filepath.Join(t.TempDir(), "other")
	if err := os.MkdirAll(workspaceRoot, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	if err := os.MkdirAll(otherRoot, 0o755); err != nil {
		t.Fatalf("mkdir other: %v", err)
	}

	allowedPath := filepath.Join(workspaceRoot, "artifacts", "report.pdf")
	deniedPath := filepath.Join(otherRoot, "report.pdf")
	if err := os.MkdirAll(filepath.Dir(allowedPath), 0o755); err != nil {
		t.Fatalf("mkdir allowed dir: %v", err)
	}
	if err := os.WriteFile(allowedPath, []byte("ok"), 0o644); err != nil {
		t.Fatalf("write allowed file: %v", err)
	}
	if err := os.WriteFile(deniedPath, []byte("no"), 0o644); err != nil {
		t.Fatalf("write denied file: %v", err)
	}

	if !isAllowedAttachmentPath(allowedPath, []string{workspaceRoot}) {
		t.Fatalf("expected %q to be allowed", allowedPath)
	}
	if isAllowedAttachmentPath(deniedPath, []string{workspaceRoot}) {
		t.Fatalf("expected %q to be denied", deniedPath)
	}
}

func TestRewriteReplyWithAttachmentResults(t *testing.T) {
	sentPath := "/tmp/report.pdf"
	failedPath := "/tmp/archive.zip"
	reply := strings.Join([]string{
		"已生成文件：",
		sentPath,
		"这里再次内联提到 " + sentPath + "，不应该被替换。",
		failedPath,
	}, "\n")

	got := rewriteReplyWithAttachmentResults(reply, []string{sentPath}, []string{failedPath})

	if strings.Contains(got, "\n"+sentPath+"\n") {
		t.Fatalf("expected sent path line to be replaced, got %q", got)
	}
	if !strings.Contains(got, "已发送附件：report.pdf") {
		t.Fatalf("expected sent replacement, got %q", got)
	}
	if !strings.Contains(got, "这里再次内联提到 "+sentPath+"，不应该被替换。") {
		t.Fatalf("expected inline path to remain, got %q", got)
	}
	if !strings.Contains(got, failedPath) {
		t.Fatalf("expected failed path to remain, got %q", got)
	}
	if !strings.Contains(got, "附件发送失败：archive.zip") {
		t.Fatalf("expected failure note, got %q", got)
	}
}
