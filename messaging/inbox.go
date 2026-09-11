package messaging

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const incomingInboxName = "inbox"

// saveIncomingFile writes a received WeChat file under
// <workspace>/inbox/<user>/<timestamp>_<filename> and returns the absolute path.
func saveIncomingFile(workspace, fromUserID, fileName string, data []byte, now time.Time) (string, error) {
	if workspace == "" {
		workspace = defaultAttachmentWorkspace()
	}
	if now.IsZero() {
		now = time.Now()
	}

	dir := filepath.Join(workspace, incomingInboxName, sanitizeInboxUser(fromUserID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir inbox: %w", err)
	}

	name := now.Format("20060102-150405") + "_" + sanitizeInboxFileName(fileName)
	path := uniqueInboxPath(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("write inbox file: %w", err)
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return path, nil
	}
	return abs, nil
}

func uniqueInboxPath(dir, name string) string {
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err != nil {
		return path
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; i < 100; i++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		if _, err := os.Stat(candidate); err != nil {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, time.Now().UnixNano(), ext))
}

func sanitizeInboxUser(userID string) string {
	if i := strings.IndexByte(userID, '@'); i >= 0 {
		userID = userID[:i]
	}
	cleaned := sanitizeInboxComponent(userID)
	if cleaned == "" {
		return "unknown"
	}
	return cleaned
}

func sanitizeInboxFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	cleaned := strings.Map(func(r rune) rune {
		if r == os.PathSeparator || r == '/' || r == '\\' || r == 0 {
			return -1
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "file"
	}
	if len([]rune(cleaned)) > 120 {
		runes := []rune(cleaned)
		ext := filepath.Ext(cleaned)
		stem := strings.TrimSuffix(string(runes), ext)
		stemRunes := []rune(stem)
		if len(stemRunes) > 80 {
			stem = string(stemRunes[:80])
		}
		cleaned = stem + ext
	}
	return cleaned
}

func sanitizeInboxComponent(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	cleaned := b.String()
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	return cleaned
}
