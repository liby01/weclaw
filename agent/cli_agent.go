package agent

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// CLIAgent invokes a local CLI agent (claude, codex, etc.) via streaming JSON.
type CLIAgent struct {
	name         string
	command      string
	args         []string          // extra args from config
	cwd          string            // working directory (global default)
	env          map[string]string // extra environment variables
	model        string
	systemPrompt string
	mu           sync.Mutex
	sessions     map[string]string // conversationID -> session ID for multi-turn
	cwdOverrides map[string]string // conversationID -> per-user cwd override
}

// CLIAgentConfig holds configuration for a CLI agent.
type CLIAgentConfig struct {
	Name         string            // agent name for logging, e.g. "claude", "codex"
	Command      string            // path to binary
	Args         []string          // extra args (e.g. ["--dangerously-skip-permissions"])
	Cwd          string            // working directory (workspace)
	Env          map[string]string // extra environment variables
	Model        string
	SystemPrompt string
}

// NewCLIAgent creates a new CLI agent.
func NewCLIAgent(cfg CLIAgentConfig) *CLIAgent {
	cwd := cfg.Cwd
	if cwd == "" {
		cwd = defaultWorkspace()
	}
	return &CLIAgent{
		name:         cfg.Name,
		command:      cfg.Command,
		args:         cfg.Args,
		cwd:          cwd,
		env:          cfg.Env,
		model:        cfg.Model,
		systemPrompt: cfg.SystemPrompt,
		sessions:     make(map[string]string),
		cwdOverrides: make(map[string]string),
	}
}

// streamEvent represents a single event from claude's stream-json output.
type streamEvent struct {
	Type      string         `json:"type"`
	SessionID string         `json:"session_id"`
	Result    string         `json:"result"`
	IsError   bool           `json:"is_error"`
	Message   *streamMessage `json:"message,omitempty"`
}

// streamMessage represents the message field in an assistant event.
type streamMessage struct {
	Content []streamContent `json:"content"`
}

// streamContent represents a content block in an assistant message.
type streamContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Info returns metadata about this agent.
func (a *CLIAgent) Info() AgentInfo {
	return AgentInfo{
		Name:    a.name,
		Type:    "cli",
		Model:   a.model,
		Command: a.command,
	}
}

// ResetSession clears the existing session for the given conversationID.
// Returns an empty string because the new session ID is only known after the
// next Chat call (claude assigns it during the conversation).
func (a *CLIAgent) ResetSession(_ context.Context, conversationID string) (string, error) {
	a.mu.Lock()
	delete(a.sessions, conversationID)
	a.mu.Unlock()
	log.Printf("[cli] session reset (command=%s, conversation=%s)", a.command, conversationID)
	return "", nil
}

// SetCwd changes the global default working directory for subsequent CLI invocations.
func (a *CLIAgent) SetCwd(cwd string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cwd = cwd
}

// SetConversationCwd sets a per-conversation cwd override for user isolation.
func (a *CLIAgent) SetConversationCwd(conversationID, cwd string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cwdOverrides[conversationID] = cwd
}

// resolveCwd returns the cwd for a conversation: per-conversation override if set, else global default.
// Callers must hold a.mu.
func (a *CLIAgent) resolveCwd(conversationID string) string {
	if override, ok := a.cwdOverrides[conversationID]; ok {
		return override
	}
	return a.cwd
}

// ForgetConversation drops all state held for a conversation.
func (a *CLIAgent) ForgetConversation(conversationID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, conversationID)
	delete(a.cwdOverrides, conversationID)
}

// Chat sends a message to the CLI agent and returns the response.
func (a *CLIAgent) Chat(ctx context.Context, conversationID string, message string) (string, error) {
	switch a.name {
	case "codex":
		return a.chatCodex(ctx, conversationID, message)
	case "antigravity":
		return a.chatAntigravity(ctx, conversationID, message)
	default:
		return a.chatClaude(ctx, conversationID, message)
	}
}

// ChatWithContent implements MultiModalAgent for CLI agents.
// Images are saved to temp files and referenced in the prompt for the CLI agent to read.
func (a *CLIAgent) ChatWithContent(ctx context.Context, conversationID string, content []ContentBlock) (string, error) {
	var textParts []string
	var tempFiles []string

	for _, block := range content {
		switch block.Type {
		case "text":
			if block.Text != "" {
				textParts = append(textParts, block.Text)
			}
		case "image":
			data, err := base64.StdEncoding.DecodeString(block.Data)
			if err != nil {
				log.Printf("[cli] failed to decode image: %v", err)
				continue
			}
			ext := imageExtFromMediaType(block.MediaType)
			f, err := os.CreateTemp("", "weclaw-img-*"+ext)
			if err != nil {
				log.Printf("[cli] failed to create temp image file: %v", err)
				continue
			}
			if _, err := f.Write(data); err != nil {
				f.Close()
				os.Remove(f.Name())
				continue
			}
			f.Close()
			tempFiles = append(tempFiles, f.Name())
		}
	}

	for _, path := range tempFiles {
		textParts = append(textParts, fmt.Sprintf("[用户发送了一张图片: %s]", path))
	}

	message := strings.Join(textParts, "\n")
	if message == "" {
		message = "[用户发送了图片]"
	}

	reply, err := a.Chat(ctx, conversationID, message)

	for _, f := range tempFiles {
		os.Remove(f)
	}

	return reply, err
}

func imageExtFromMediaType(mediaType string) string {
	switch mediaType {
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".jpg"
	}
}

// chatClaude uses claude -p with stream-json to get structured output and session persistence.
func (a *CLIAgent) chatClaude(ctx context.Context, conversationID string, message string) (string, error) {
	args := []string{"-p", message, "--output-format", "stream-json", "--verbose"}

	if a.model != "" {
		args = append(args, "--model", a.model)
	}
	if a.systemPrompt != "" {
		args = append(args, "--append-system-prompt", a.systemPrompt)
	}
	// Append extra args from config (e.g. --dangerously-skip-permissions)
	args = append(args, a.args...)

	// Resume existing session for multi-turn conversation
	a.mu.Lock()
	sessionID, hasSession := a.sessions[conversationID]
	a.mu.Unlock()

	if hasSession {
		args = append(args, "--resume", sessionID)
		log.Printf("[cli] resuming session (command=%s, session=%s, conversation=%s)", a.command, sessionID, conversationID)
	} else {
		log.Printf("[cli] starting new conversation (command=%s, conversation=%s)", a.command, conversationID)
	}

	cmd := exec.CommandContext(ctx, a.command, args...)
	a.mu.Lock()
	cwd := a.resolveCwd(conversationID)
	a.mu.Unlock()
	if cwd != "" {
		cmd.Dir = cwd
	}
	if len(a.env) > 0 {
		cmdEnv, err := mergeEnv(os.Environ(), a.env)
		if err != nil {
			return "", fmt.Errorf("build %s env: %w", a.name, err)
		}
		cmd.Env = cmdEnv
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("create stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", a.name, err)
	}

	log.Printf("[cli] spawned process (command=%s, pid=%d, conversation=%s)", a.command, cmd.Process.Pid, conversationID)

	// Parse streaming JSON events
	var result string
	var newSessionID string
	var assistantTexts []string

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1024*1024), 1024*1024) // 1MB buffer for large responses

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}

		var event streamEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}

		// Capture session ID from any event
		if event.SessionID != "" {
			newSessionID = event.SessionID
		}

		switch event.Type {
		case "result":
			if event.IsError {
				return "", fmt.Errorf("%s returned error: %s", a.name, event.Result)
			}
			result = event.Result
		case "assistant":
			// Newer claude CLI versions send text in assistant events
			// instead of the result event's result field.
			if event.Message != nil {
				for _, c := range event.Message.Content {
					if c.Type == "text" && c.Text != "" {
						assistantTexts = append(assistantTexts, c.Text)
					}
				}
			}
		}
	}

	// If the result event had an empty result, fall back to accumulated assistant texts.
	if result == "" && len(assistantTexts) > 0 {
		result = strings.Join(assistantTexts, "")
	}

	if err := cmd.Wait(); err != nil {
		if result == "" {
			errMsg := strings.TrimSpace(stderr.String())
			if errMsg != "" {
				return "", fmt.Errorf("%s exited with error: %w, stderr: %s", a.name, err, errMsg)
			}
			return "", fmt.Errorf("%s exited with error: %w", a.name, err)
		}
		// If we got a result but exit code is non-zero (e.g. hook failures), still return the result
	}

	log.Printf("[cli] process exited (command=%s, pid=%d)", a.command, cmd.Process.Pid)

	// Save session ID for multi-turn conversation
	if newSessionID != "" {
		a.mu.Lock()
		a.sessions[conversationID] = newSessionID
		a.mu.Unlock()
		log.Printf("[cli] saved session (session=%s, conversation=%s)", newSessionID, conversationID)
	}

	result = strings.TrimSpace(result)
	if result == "" {
		return "", fmt.Errorf("%s returned empty response", a.name)
	}

	return result, nil
}

// chatCodex handles codex CLI invocation using "codex exec".
func (a *CLIAgent) chatCodex(ctx context.Context, conversationID string, message string) (string, error) {
	args := []string{"exec", message}
	if a.model != "" {
		args = append(args, "--model", a.model)
	}
	// Append extra args from config (e.g. --skip-git-repo-check)
	args = append(args, a.args...)

	log.Printf("[cli] running codex exec (command=%s)", a.command)
	cmd := exec.CommandContext(ctx, a.command, args...)
	a.mu.Lock()
	cwd := a.resolveCwd(conversationID)
	a.mu.Unlock()
	if cwd != "" {
		cmd.Dir = cwd
	}
	if len(a.env) > 0 {
		cmdEnv, err := mergeEnv(os.Environ(), a.env)
		if err != nil {
			return "", fmt.Errorf("build %s env: %w", a.name, err)
		}
		cmd.Env = cmdEnv
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return "", fmt.Errorf("codex error: %w, stderr: %s", err, errMsg)
		}
		return "", fmt.Errorf("codex error: %w", err)
	}

	result := strings.TrimSpace(string(out))
	if result == "" {
		return "", fmt.Errorf("codex returned empty response")
	}
	return result, nil
}

// chatAntigravity handles Antigravity CLI (agy) invocation using "agy -p".
// Multi-turn is supported via --continue (resumes most recent conversation).
// Note: agy -p does not emit conversation IDs (upstream issue #7), so
// --continue uses the global most-recent session — fine for single-user
// bridges but not safe for concurrent multi-user scenarios.
func (a *CLIAgent) chatAntigravity(ctx context.Context, conversationID string, message string) (string, error) {
	args := []string{"-p", message, "--dangerously-skip-permissions"}

	if a.model != "" {
		args = append(args, "--model", a.model)
	}

	a.mu.Lock()
	_, hasSession := a.sessions[conversationID]
	a.mu.Unlock()

	if hasSession {
		args = append(args, "--continue")
		log.Printf("[cli] continuing antigravity conversation (command=%s, conversation=%s)", a.command, conversationID)
	} else {
		log.Printf("[cli] starting new antigravity conversation (command=%s, conversation=%s)", a.command, conversationID)
	}

	args = append(args, a.args...)

	cmd := exec.CommandContext(ctx, a.command, args...)
	a.mu.Lock()
	cwd := a.resolveCwd(conversationID)
	a.mu.Unlock()
	if cwd != "" {
		cmd.Dir = cwd
	}
	if len(a.env) > 0 {
		cmdEnv, err := mergeEnv(os.Environ(), a.env)
		if err != nil {
			return "", fmt.Errorf("build %s env: %w", a.name, err)
		}
		cmd.Env = cmdEnv
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr

	log.Printf("[cli] running agy -p (command=%s, conversation=%s)", a.command, conversationID)
	out, err := cmd.Output()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return "", fmt.Errorf("antigravity error: %w, stderr: %s", err, errMsg)
		}
		return "", fmt.Errorf("antigravity error: %w", err)
	}

	result := strings.TrimSpace(string(out))
	if result == "" {
		return "", fmt.Errorf("antigravity returned empty response")
	}

	// Mark this conversation as having an active session so subsequent
	// calls use --continue. The value is a placeholder since agy doesn't
	// expose conversation IDs in print mode.
	if !hasSession {
		a.mu.Lock()
		a.sessions[conversationID] = "agy-active"
		a.mu.Unlock()
	}

	return result, nil
}
