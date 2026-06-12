package messaging

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// reBacktickPath matches single-backtick wrapped content (no newlines inside).
var reBacktickPath = regexp.MustCompile("`([^`\n]+)`")

var supportedAttachmentExts = []string{
	".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx",
	".zip", ".tar", ".gz", ".7z", ".rar",
	".txt", ".csv", ".md", ".json", ".html", ".xml", ".yaml", ".yml",
	".toml", ".ini", ".conf", ".cfg", ".env", ".log",
	".go", ".py", ".js", ".ts", ".jsx", ".tsx", ".java", ".c", ".cpp",
	".h", ".rs", ".rb", ".php", ".swift", ".kt", ".cs", ".sh", ".bat",
	".ps1", ".sql", ".r", ".lua", ".pl", ".scala", ".dart", ".vue",
	".css", ".scss", ".less", ".svg",
	".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico",
	".mp4", ".mov", ".webm", ".mkv",
	".mp3", ".wav", ".flac", ".aac", ".ogg",
}

func defaultAttachmentWorkspace() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Clean(os.TempDir())
	}
	return filepath.Join(home, ".weclaw", "workspace")
}

func extractLocalAttachmentPaths(text string) []string {
	var paths []string
	seen := make(map[string]struct{})

	for _, line := range strings.Split(text, "\n") {
		candidate := strings.TrimSpace(line)
		if candidate == "" || !filepath.IsAbs(candidate) {
			continue
		}
		if !isSupportedAttachmentPath(candidate) {
			continue
		}
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if _, ok := seen[candidate]; ok {
			continue
		}
		seen[candidate] = struct{}{}
		paths = append(paths, candidate)
	}

	return paths
}

func isAllowedAttachmentPath(path string, allowedRoots []string) bool {
	cleanPath, err := canonicalizePath(path, true)
	if err != nil {
		return false
	}

	for _, root := range allowedRoots {
		if root == "" {
			continue
		}
		cleanRoot, err := canonicalizePath(root, false)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(cleanRoot, cleanPath)
		if err != nil {
			continue
		}
		if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
			return true
		}
	}

	return false
}

func rewriteReplyWithAttachmentResults(reply string, sentPaths, failedPaths []string) string {
	sentMap := make(map[string]string, len(sentPaths))
	for _, path := range sentPaths {
		sentMap[path] = "已发送附件：" + filepath.Base(path)
	}

	lines := strings.Split(reply, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if replacement, ok := sentMap[trimmed]; ok {
			lines[i] = replacement
		}
	}

	rewritten := strings.Join(lines, "\n")

	var failureLines []string
	seenFailures := make(map[string]struct{})
	for _, path := range failedPaths {
		if _, ok := seenFailures[path]; ok {
			continue
		}
		seenFailures[path] = struct{}{}
		failureLines = append(failureLines, "附件发送失败："+filepath.Base(path))
	}
	if len(failureLines) == 0 {
		return rewritten
	}
	if strings.TrimSpace(rewritten) == "" {
		return strings.Join(failureLines, "\n")
	}
	return rewritten + "\n" + strings.Join(failureLines, "\n")
}

// extractSendableFilePaths checks if the text consists entirely of supported
// file paths (one per line). Returns valid paths only when every non-empty line
// is a path to an existing file with a supported extension. Returns nil otherwise.
func extractSendableFilePaths(text string) []string {
	var paths []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !filepath.IsAbs(line) {
			return nil
		}
		if !isSupportedAttachmentPath(line) {
			return nil
		}
		info, err := os.Stat(line)
		if err != nil || info.IsDir() {
			return nil
		}
		paths = append(paths, line)
	}
	return paths
}

func isSupportedAttachmentPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return slices.Contains(supportedAttachmentExts, ext)
}

// extractReplyAttachmentPaths extracts file paths from an agent reply.
// Beyond absolute paths on their own line, it also detects backtick-wrapped
// paths and bare relative filenames, resolving them against the provided cwds.
func extractReplyAttachmentPaths(text string, cwds []string) []string {
	var paths []string
	seen := make(map[string]struct{})

	tryAdd := func(p string) {
		if _, ok := seen[p]; ok {
			return
		}
		if !isSupportedAttachmentPath(p) {
			return
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}

	resolvePath := func(candidate string) {
		if filepath.IsAbs(candidate) {
			tryAdd(candidate)
			return
		}
		for _, cwd := range cwds {
			if cwd != "" {
				tryAdd(filepath.Join(cwd, candidate))
			}
		}
	}

	// Absolute paths on their own line (original behavior)
	for _, line := range strings.Split(text, "\n") {
		candidate := strings.TrimSpace(line)
		if candidate != "" && filepath.IsAbs(candidate) {
			tryAdd(candidate)
		}
	}

	// Backtick-wrapped paths (inline or standalone)
	for _, m := range reBacktickPath.FindAllStringSubmatch(text, -1) {
		candidate := strings.TrimSpace(m[1])
		if candidate != "" {
			resolvePath(candidate)
		}
	}

	// Bare relative filenames on their own line (no spaces — avoids matching sentences)
	for _, line := range strings.Split(text, "\n") {
		candidate := strings.TrimSpace(line)
		if candidate != "" && !filepath.IsAbs(candidate) && !strings.ContainsAny(candidate, " \t") {
			resolvePath(candidate)
		}
	}

	return paths
}

func canonicalizePath(path string, mustExist bool) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if realPath, err := filepath.EvalSymlinks(absPath); err == nil {
		return filepath.Clean(realPath), nil
	} else if mustExist {
		return "", err
	}
	return filepath.Clean(absPath), nil
}
