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
const maxInboxRecords = 30

type inboxRecord struct {
	Kind string
	Name string
	Path string
	At   time.Time
}

func (h *Handler) rememberInboxFile(conversationKey, kind, name, path string) {
	if h == nil || conversationKey == "" || path == "" {
		return
	}
	h.inboxMu.Lock()
	defer h.inboxMu.Unlock()
	if h.inbox == nil {
		h.inbox = make(map[string][]inboxRecord)
	}
	list := append(h.inbox[conversationKey], inboxRecord{
		Kind: kind,
		Name: name,
		Path: path,
		At:   time.Now(),
	})
	if len(list) > maxInboxRecords {
		list = list[len(list)-maxInboxRecords:]
	}
	h.inbox[conversationKey] = list
}

func (h *Handler) clearInbox(conversationKey string) {
	if h == nil || conversationKey == "" {
		return
	}
	h.inboxMu.Lock()
	delete(h.inbox, conversationKey)
	h.inboxMu.Unlock()
}

func (h *Handler) formatInboxInventory(conversationKey string) string {
	if h == nil || conversationKey == "" {
		return ""
	}
	h.inboxMu.Lock()
	list := append([]inboxRecord(nil), h.inbox[conversationKey]...)
	h.inboxMu.Unlock()
	if len(list) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("[本会话已收文件。用户若要求发回某张图或某个文件，请单独一行输出对应绝对路径，不要只用文字描述]")
	for _, item := range list {
		b.WriteString("\n- ")
		b.WriteString(item.At.Format("15:04"))
		b.WriteString(" ")
		b.WriteString(item.Kind)
		if item.Name != "" {
			b.WriteString(" ")
			b.WriteString(item.Name)
		}
		b.WriteString(" ")
		b.WriteString(item.Path)
	}
	return b.String()
}

func (h *Handler) withInboxContext(conversationKey, text string) string {
	inv := h.formatInboxInventory(conversationKey)
	if inv == "" {
		return text
	}
	if text == "" {
		return inv
	}
	return inv + "\n\n" + text
}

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
