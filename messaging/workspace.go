package messaging

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/fastclaw-ai/weclaw/agent"
)

func workspacesRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "weclaw-workspaces")
	}
	return filepath.Join(home, ".weclaw", "workspaces")
}

func sanitizeWorkspaceName(userID string) string {
	if i := strings.IndexByte(userID, '@'); i >= 0 {
		userID = userID[:i]
	}
	var b strings.Builder
	for _, r := range userID {
		if r == '.' || r == '/' || r == '\\' {
			continue
		}
		if r > 127 {
			continue
		}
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

func userIDFromConversationKey(key string) string {
	if i := strings.LastIndex(key, ":"); i >= 0 {
		return key[i+1:]
	}
	return key
}

func userWorkspaceDir(userID string) string {
	name := sanitizeWorkspaceName(userID)
	if name == "" {
		name = "shared"
	}
	dir := filepath.Join(workspacesRoot(), name)
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func (h *Handler) resolveConversationCwd(conversationKey string) string {
	if h == nil {
		return userWorkspaceDir(userIDFromConversationKey(conversationKey))
	}
	h.mu.RLock()
	custom := h.userCwd[conversationKey]
	h.mu.RUnlock()
	if custom != "" {
		return custom
	}
	return userWorkspaceDir(userIDFromConversationKey(conversationKey))
}

func (h *Handler) applyConversationCwd(ag agent.Agent, conversationKey string) {
	if ag == nil || conversationKey == "" {
		return
	}
	cwd := h.resolveConversationCwd(conversationKey)
	if cwd == "" {
		return
	}
	_ = os.MkdirAll(cwd, 0o755)
	ag.SetConversationCwd(conversationKey, cwd)
}
