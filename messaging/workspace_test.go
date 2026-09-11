package messaging

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fastclaw-ai/weclaw/agent"
	"github.com/fastclaw-ai/weclaw/ilink"
)

func TestSanitizeWorkspaceName(t *testing.T) {
	tests := []struct {
		name   string
		userID string
		want   string
	}{
		{"wechat id", "o9cq804If2uESpt4xwWanx0eJaLI@im.wechat", "o9cq804If2uESpt4xwWanx0eJaLI"},
		{"no domain", "plainuser", "plainuser"},
		{"path traversal", "../../etc@im.wechat", "etc"},
		{"slashes stripped", "a/b/c@im.wechat", "abc"},
		{"dots stripped", "..@im.wechat", ""},
		{"empty", "", ""},
		{"only at sign", "@im.wechat", ""},
		{"keeps dash and underscore", "user-name_1@im.wechat", "user-name_1"},
		{"unicode stripped", "用户@im.wechat", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sanitizeWorkspaceName(tt.userID); got != tt.want {
				t.Errorf("sanitizeWorkspaceName(%q) = %q, want %q", tt.userID, got, tt.want)
			}
		})
	}
}

func TestSanitizeWorkspaceName_Truncates(t *testing.T) {
	long := strings.Repeat("a", 200) + "@im.wechat"
	got := sanitizeWorkspaceName(long)
	if len(got) != 64 {
		t.Errorf("expected truncation to 64 chars, got %d", len(got))
	}
}

// An unusable userID must not resolve to the workspaces parent directory,
// which would let one user read every other user's files.
func TestUserWorkspaceDir_UnsafeIDFallsBackToSharedWorkspace(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	workspacesRoot := filepath.Join(home, ".weclaw", "workspaces")

	for _, userID := range []string{"", "@im.wechat", "../..@im.wechat"} {
		got := userWorkspaceDir(userID)
		if filepath.Clean(got) == filepath.Clean(workspacesRoot) {
			t.Errorf("userWorkspaceDir(%q) returned the workspaces root %q", userID, got)
		}
	}
}

func TestUserWorkspaceDir_IsolatesUsers(t *testing.T) {
	a := userWorkspaceDir("userAAA@im.wechat")
	b := userWorkspaceDir("userBBB@im.wechat")
	if a == b {
		t.Fatalf("expected distinct directories, both were %q", a)
	}
	if !strings.HasSuffix(filepath.Clean(a), "userAAA") {
		t.Errorf("unexpected directory for userAAA: %q", a)
	}
}

func TestUserIDFromConversationKey(t *testing.T) {
	tests := []struct {
		key  string
		want string
	}{
		{"bot@im.bot:user@im.wechat", "user@im.wechat"},
		{"bot:user", "user"},
		{"nokey", "nokey"},
		{"bot:", ""},
	}
	for _, tt := range tests {
		if got := userIDFromConversationKey(tt.key); got != tt.want {
			t.Errorf("userIDFromConversationKey(%q) = %q, want %q", tt.key, got, tt.want)
		}
	}
}

// A directory chosen with /cwd must survive subsequent dispatches; routine
// message handling previously reset it to the default per-user workspace.
func TestResolveConversationCwd_UserChoiceWins(t *testing.T) {
	h := NewHandler(nil, nil)
	const key = "bot@im.bot:user@im.wechat"

	def := h.resolveConversationCwd(key)
	if def != userWorkspaceDir("user@im.wechat") {
		t.Fatalf("expected default per-user workspace, got %q", def)
	}

	custom := t.TempDir()
	h.mu.Lock()
	h.userCwd[key] = custom
	h.mu.Unlock()

	if got := h.resolveConversationCwd(key); got != custom {
		t.Errorf("expected user-chosen cwd %q, got %q", custom, got)
	}

	// Other conversations must be unaffected.
	other := "bot@im.bot:other@im.wechat"
	if got := h.resolveConversationCwd(other); got == custom {
		t.Errorf("user cwd leaked into another conversation: %q", got)
	}
}

// Files the agent writes into a /cwd directory must be sendable.
func TestAllowedAttachmentRoots_IncludesUserChosenCwd(t *testing.T) {
	h := NewHandler(nil, nil)
	const key = "bot@im.bot:user@im.wechat"
	custom := t.TempDir()

	h.mu.Lock()
	h.userCwd[key] = custom
	h.mu.Unlock()

	roots := h.allowedAttachmentRoots("claude", key)

	found := false
	for _, r := range roots {
		if r == custom {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("allowed roots %v missing user-chosen cwd %q", roots, custom)
	}

	probe := filepath.Join(custom, "report.png")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !isAllowedAttachmentPath(probe, roots) {
		t.Errorf("file in user-chosen cwd was rejected: %s", probe)
	}
}

func TestAllowedAttachmentRoots_IncludesPerUserWorkspace(t *testing.T) {
	h := NewHandler(nil, nil)
	const key = "bot@im.bot:userCCC@im.wechat"

	roots := h.allowedAttachmentRoots("claude", key)
	want := userWorkspaceDir("userCCC@im.wechat")

	for _, r := range roots {
		if r == want {
			return
		}
	}
	t.Errorf("allowed roots %v missing per-user workspace %q", roots, want)
}

func TestAllowedAttachmentRoots_ExcludesSharedWorkspace(t *testing.T) {
	h := NewHandler(nil, nil)
	const key = "bot@im.bot:userCCC@im.wechat"

	h.mu.Lock()
	h.agentWorkDirs = map[string]string{"claude": defaultAttachmentWorkspace()}
	h.agentAllowedRoots = map[string][]string{"claude": {defaultAttachmentWorkspace()}}
	h.mu.Unlock()

	roots := h.allowedAttachmentRoots("claude", key)
	shared := defaultAttachmentWorkspace()
	for _, r := range roots {
		if filepath.Clean(r) == filepath.Clean(shared) {
			t.Fatalf("shared workspace %q should not be an allowed root: %v", shared, roots)
		}
	}

	probe := filepath.Join(shared, "leak.png")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if isAllowedAttachmentPath(probe, roots) {
		t.Fatalf("file in shared workspace should be rejected")
	}
}

func TestCoalescePickWindow(t *testing.T) {
	mediaMsg := []ilink.WeixinMessage{{}}

	if got := coalescePickWindow("", mediaMsg); got != coalesceWindowMediaOnly {
		t.Errorf("media-only should use %s, got %s", coalesceWindowMediaOnly, got)
	}
	if got := coalescePickWindow("hi", mediaMsg); got != coalesceWindow {
		t.Errorf("text+media should use %s, got %s", coalesceWindow, got)
	}
	if got := coalescePickWindow("hi", nil); got != coalesceWindow {
		t.Errorf("text-only should use %s, got %s", coalesceWindow, got)
	}
}

// fakeAgent records the cwd it was told to use for each conversation.
type fakeAgent struct {
	mu        sync.Mutex
	cwds      map[string]string
	forgotten []string
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{cwds: make(map[string]string)}
}

func (f *fakeAgent) Chat(_ context.Context, _ string, _ string) (string, error) {
	return "ok", nil
}
func (f *fakeAgent) ResetSession(_ context.Context, _ string) (string, error) { return "", nil }
func (f *fakeAgent) Info() agent.AgentInfo                                    { return agent.AgentInfo{Name: "fake", Type: "fake"} }
func (f *fakeAgent) SetCwd(_ string)                                          {}

func (f *fakeAgent) SetConversationCwd(conversationID, cwd string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cwds[conversationID] = cwd
}

func (f *fakeAgent) ForgetConversation(conversationID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.cwds, conversationID)
	f.forgotten = append(f.forgotten, conversationID)
}

func (f *fakeAgent) cwdFor(conversationID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cwds[conversationID]
}

// Dispatching must hand the agent the user's chosen directory, not silently
// revert to the default workspace.
func TestChatWithAgent_HonoursUserChosenCwd(t *testing.T) {
	h := NewHandler(nil, nil)
	const key = "bot@im.bot:user@im.wechat"
	custom := t.TempDir()

	h.mu.Lock()
	h.userCwd[key] = custom
	h.mu.Unlock()

	ag := newFakeAgent()
	if _, err := h.chatWithAgent(context.Background(), ag, key, "hello"); err != nil {
		t.Fatal(err)
	}

	if got := ag.cwdFor(key); got != custom {
		t.Errorf("agent received cwd %q, want user-chosen %q", got, custom)
	}
}

func TestChatWithAgent_DefaultsToPerUserWorkspace(t *testing.T) {
	h := NewHandler(nil, nil)
	const key = "bot@im.bot:userDDD@im.wechat"

	ag := newFakeAgent()
	if _, err := h.chatWithAgent(context.Background(), ag, key, "hello"); err != nil {
		t.Fatal(err)
	}

	want := userWorkspaceDir("userDDD@im.wechat")
	if got := ag.cwdFor(key); got != want {
		t.Errorf("agent received cwd %q, want %q", got, want)
	}
}
