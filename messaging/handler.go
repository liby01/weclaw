package messaging

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fastclaw-ai/weclaw/agent"
	"github.com/fastclaw-ai/weclaw/ilink"
)

// userWorkspaceDir returns a per-user workspace directory under ~/.weclaw/workspaces/<id>.
// The directory is created lazily on first call for each user. If the userID
// cannot produce a safe directory name, the shared default workspace is used.
func userWorkspaceDir(userID string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}

	name := sanitizeWorkspaceName(userID)
	if name == "" {
		// Unusable userID — fall back to the shared workspace rather than
		// writing into the workspaces parent directory.
		dir := filepath.Join(home, ".weclaw", "workspace")
		os.MkdirAll(dir, 0o755)
		return dir
	}

	dir := filepath.Join(home, ".weclaw", "workspaces", name)
	os.MkdirAll(dir, 0o755)
	return dir
}

// sanitizeWorkspaceName derives a filesystem-safe directory name from a userID.
// It takes the part before "@" and strips characters that could escape the
// workspaces root. Returns an empty string if nothing usable remains.
func sanitizeWorkspaceName(userID string) string {
	// Keep only the local part. An ID starting with "@" has no local part, so
	// falling through to the domain would make unrelated users share a directory.
	name := userID
	if idx := strings.Index(name, "@"); idx >= 0 {
		name = name[:idx]
	}

	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '-', r == '_':
			return r
		default:
			return -1
		}
	}, name)

	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// userIDFromConversationKey extracts the raw userID from a "botID:userID" key.
func userIDFromConversationKey(key string) string {
	if idx := strings.Index(key, ":"); idx >= 0 {
		return key[idx+1:]
	}
	return key
}

// AgentFactory creates an agent by config name. Returns nil if the name is unknown.
type AgentFactory func(ctx context.Context, name string) agent.Agent

// SaveDefaultFunc persists the default agent name to config file.
type SaveDefaultFunc func(name string) error

// AgentMeta holds static config info about an agent (for /status display).
type AgentMeta struct {
	Name    string
	Type    string // "acp", "cli", "http"
	Command string // binary path or endpoint
	Model   string
}

// coalesceWindow is the default time to wait for additional message parts.
// Only needs to cover the gap between WeChat protocol messages (~100-200ms);
// media downloads are deferred to dispatch time.
const coalesceWindow = 500 * time.Millisecond

// coalesceWindowMediaOnly is the window used when the buffer contains only
// media (images/files) without any text. Users commonly send a photo first
// and then type a follow-up question, so a longer window avoids dispatching
// the image alone before the text arrives.
const coalesceWindowMediaOnly = 3 * time.Second

// pendingMessage holds buffered message parts waiting for the coalesce window.
// Raw messages are stored so that expensive media downloads happen only once
// at dispatch time, keeping the coalesce window short.
type pendingMessage struct {
	text            string
	rawMsgs         []ilink.WeixinMessage // raw messages with media references (downloaded at dispatch)
	client          *ilink.Client
	msg             ilink.WeixinMessage // last message (for contextToken etc.)
	conversationKey string
	timer           *time.Timer

	// gen distinguishes this buffer from later buffers for the same
	// conversation. Resetting an AfterFunc timer that has already fired causes
	// the callback to run a second time, which would otherwise flush whatever
	// buffer happens to occupy the map at that moment.
	gen uint64
}

// Handler processes incoming WeChat messages and dispatches replies.
type Handler struct {
	mu            sync.RWMutex
	defaultName   string
	agents        map[string]agent.Agent // name -> running agent
	agentMetas    []AgentMeta            // all configured agents (for /status)
	agentWorkDirs    map[string]string   // agent name -> configured/runtime cwd
	agentAllowedRoots map[string][]string // agent name -> extra allowed roots for attachments
	customAliases    map[string]string   // custom alias -> agent name (from config)
	factory       AgentFactory
	saveDefault   SaveDefaultFunc
	contextTokens sync.Map   // map[userID]contextToken
	saveDir       string     // directory to save images/files to
	seenMsgs      sync.Map   // map[int64]time.Time — dedup by message_id

	// userCwd holds working directories explicitly chosen via /cwd, keyed by
	// conversationKey. These take precedence over the per-user default
	// workspace and must not be overwritten by routine dispatch.
	userCwd map[string]string

	// lastActive records when each conversation was last seen, so stale
	// per-conversation state can be reclaimed.
	lastActive map[string]time.Time

	pendingMu sync.Mutex
	pending   map[string]*pendingMessage // conversationKey -> buffered parts
	pendingGen uint64                    // monotonically increasing buffer generation
}

// NewHandler creates a new message handler.
func NewHandler(factory AgentFactory, saveDefault SaveDefaultFunc) *Handler {
	return &Handler{
		agents:        make(map[string]agent.Agent),
		agentWorkDirs: make(map[string]string),
		userCwd:       make(map[string]string),
		lastActive:    make(map[string]time.Time),
		factory:       factory,
		saveDefault:   saveDefault,
		pending:       make(map[string]*pendingMessage),
	}
}

// SetSaveDir sets the directory for saving images and files.
func (h *Handler) SetSaveDir(dir string) {
	h.saveDir = dir
}

// resolveConversationCwd returns the working directory for a conversation.
// A directory explicitly chosen via /cwd wins; otherwise the per-user default
// workspace is used.
func (h *Handler) resolveConversationCwd(conversationKey string) string {
	h.mu.RLock()
	custom, ok := h.userCwd[conversationKey]
	h.mu.RUnlock()
	if ok && custom != "" {
		return custom
	}
	return userWorkspaceDir(userIDFromConversationKey(conversationKey))
}

// touchConversation records activity so stale state can be reclaimed later.
func (h *Handler) touchConversation(conversationKey string) {
	h.mu.Lock()
	if h.lastActive == nil {
		h.lastActive = make(map[string]time.Time)
	}
	h.lastActive[conversationKey] = time.Now()
	h.mu.Unlock()
}

// conversationStateTTL bounds how long per-conversation state is retained
// after the last message from that conversation.
const conversationStateTTL = 24 * time.Hour

// cleanConversationState drops per-conversation state for conversations that
// have been idle beyond conversationStateTTL.
func (h *Handler) cleanConversationState() {
	cutoff := time.Now().Add(-conversationStateTTL)

	h.mu.Lock()
	var stale []string
	for key, seen := range h.lastActive {
		if seen.Before(cutoff) {
			stale = append(stale, key)
		}
	}
	for _, key := range stale {
		delete(h.lastActive, key)
		delete(h.userCwd, key)
	}
	agents := make([]agent.Agent, 0, len(h.agents))
	for _, ag := range h.agents {
		agents = append(agents, ag)
	}
	h.mu.Unlock()

	if len(stale) == 0 {
		return
	}

	for _, key := range stale {
		h.contextTokens.Delete(key)
		for _, ag := range agents {
			ag.ForgetConversation(key)
		}
	}
	log.Printf("[handler] reclaimed state for %d idle conversation(s)", len(stale))
}

// cleanSeenMsgs removes entries older than 5 minutes from the dedup cache.
func (h *Handler) cleanSeenMsgs() {
	cutoff := time.Now().Add(-5 * time.Minute)
	h.seenMsgs.Range(func(key, value any) bool {
		if t, ok := value.(time.Time); ok && t.Before(cutoff) {
			h.seenMsgs.Delete(key)
		}
		return true
	})
}

// SetCustomAliases sets custom alias mappings from config.
func (h *Handler) SetCustomAliases(aliases map[string]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.customAliases = aliases
}

// SetAgentMetas sets the list of all configured agents (for /status).
func (h *Handler) SetAgentMetas(metas []AgentMeta) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.agentMetas = metas
}

// SetAgentWorkDirs sets the configured working directory for each agent.
func (h *Handler) SetAgentWorkDirs(workDirs map[string]string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.agentWorkDirs = make(map[string]string, len(workDirs))
	for name, dir := range workDirs {
		h.agentWorkDirs[name] = dir
	}
}

// SetAgentAllowedRoots sets extra allowed root directories for file sending per agent.
func (h *Handler) SetAgentAllowedRoots(roots map[string][]string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.agentAllowedRoots = make(map[string][]string, len(roots))
	for name, dirs := range roots {
		h.agentAllowedRoots[name] = dirs
	}
}

// SetDefaultAgent sets the default agent (already started).
func (h *Handler) SetDefaultAgent(name string, ag agent.Agent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.defaultName = name
	h.agents[name] = ag
	log.Printf("[handler] default agent ready: %s (%s)", name, ag.Info())
}

// getAgent returns a running agent by name, or starts it on demand via factory.
func (h *Handler) getAgent(ctx context.Context, name string) (agent.Agent, error) {
	// Fast path: already running
	h.mu.RLock()
	ag, ok := h.agents[name]
	h.mu.RUnlock()
	if ok {
		return ag, nil
	}

	// Slow path: create on demand
	if h.factory == nil {
		return nil, fmt.Errorf("agent %q not found and no factory configured", name)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	// Double-check after acquiring write lock
	if ag, ok := h.agents[name]; ok {
		return ag, nil
	}

	log.Printf("[handler] starting agent %q on demand...", name)
	ag = h.factory(ctx, name)
	if ag == nil {
		return nil, fmt.Errorf("agent %q not available", name)
	}

	h.agents[name] = ag
	log.Printf("[handler] agent started on demand: %s (%s)", name, ag.Info())
	return ag, nil
}

// getDefaultAgent returns the default agent (may be nil if not ready yet).
func (h *Handler) getDefaultAgent() agent.Agent {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.defaultName == "" {
		return nil
	}
	return h.agents[h.defaultName]
}

// isKnownAgent checks if a name corresponds to a configured agent.
func (h *Handler) isKnownAgent(name string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	// Check running agents
	if _, ok := h.agents[name]; ok {
		return true
	}
	// Check configured agents (metas)
	for _, meta := range h.agentMetas {
		if meta.Name == name {
			return true
		}
	}
	return false
}

// agentAliases maps short aliases to agent config names.
var agentAliases = map[string]string{
	"cc":  "claude",
	"cx":  "codex",
	"oc":  "openclaw",
	"cs":  "cursor",
	"km":  "kimi",
	"gm":  "gemini",
	"ag":  "antigravity",
	"agy": "antigravity",
	"ocd": "opencode",
	"pi":  "pi",
	"cp":  "copilot",
	"dr":  "droid",
	"if":  "iflow",
	"kr":  "kiro",
	"qw":  "qwen",
}

// resolveAlias returns the full agent name for an alias, or the original name if no alias matches.
// Checks custom aliases (from config) first, then built-in aliases.
func (h *Handler) resolveAlias(name string) string {
	h.mu.RLock()
	custom := h.customAliases
	h.mu.RUnlock()
	if custom != nil {
		if full, ok := custom[name]; ok {
			return full
		}
	}
	if full, ok := agentAliases[name]; ok {
		return full
	}
	return name
}

// parseCommand checks if text starts with "/" or "@" followed by agent name(s).
// Supports multiple agents: "@cc @cx hello" returns (["claude","codex"], "hello").
// Returns (agentNames, actualMessage). Aliases are resolved automatically.
// If no command prefix, returns (nil, originalText).
func (h *Handler) parseCommand(text string) ([]string, string) {
	if !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "@") {
		return nil, text
	}

	// Parse consecutive @name or /name tokens from the start
	var names []string
	rest := text
	for {
		rest = strings.TrimSpace(rest)
		if !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, "@") {
			break
		}

		// Strip prefix
		after := rest[1:]
		idx := strings.IndexAny(after, " /@")
		var token string
		if idx < 0 {
			// Rest is just the name, no message
			token = after
			rest = ""
		} else if after[idx] == '/' || after[idx] == '@' {
			// Next token is another @name or /name
			token = after[:idx]
			rest = after[idx:]
		} else {
			// Space — name ends here
			token = after[:idx]
			rest = strings.TrimSpace(after[idx+1:])
		}

		if token != "" {
			names = append(names, h.resolveAlias(token))
		}

		if rest == "" {
			break
		}
	}

	// Deduplicate names preserving order
	seen := make(map[string]bool)
	unique := names[:0]
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			unique = append(unique, n)
		}
	}

	return unique, rest
}

// HandleMessage processes a single incoming message.
func (h *Handler) HandleMessage(ctx context.Context, client *ilink.Client, msg ilink.WeixinMessage) {
	// Only process user messages that are finished. Log the discards: without
	// this there is no way to tell a message the API never delivered from one
	// that arrived in an unexpected state.
	if msg.MessageType != ilink.MessageTypeUser {
		log.Printf("[handler] ignoring message from %s (message_id=%d, type=%d, state=%d, items=%s): not a user message",
			msg.FromUserID, msg.MessageID, msg.MessageType, msg.MessageState, describeItemTypes(msg))
		return
	}
	if msg.MessageState != ilink.MessageStateFinish {
		log.Printf("[handler] ignoring message from %s (message_id=%d, type=%d, state=%d, items=%s): not finished",
			msg.FromUserID, msg.MessageID, msg.MessageType, msg.MessageState, describeItemTypes(msg))
		return
	}

	// Build a conversation key that is unique per bot+user pair to prevent
	// session cross-contamination when multiple bot accounts are active.
	botID := client.BotID()
	conversationKey := botID + ":" + msg.FromUserID

	// Deduplicate by bot+message_id to avoid processing the same message twice
	// (voice messages may trigger multiple finish-state updates)
	if msg.MessageID != 0 {
		dedupeKey := fmt.Sprintf("%s:%d", botID, msg.MessageID)
		if _, loaded := h.seenMsgs.LoadOrStore(dedupeKey, time.Now()); loaded {
			log.Printf("[handler] ignoring duplicate message from %s (message_id=%d, items=%s)",
				msg.FromUserID, msg.MessageID, describeItemTypes(msg))
			return
		}
		// Clean up old entries periodically (fire-and-forget)
		go func() {
			h.cleanSeenMsgs()
			h.cleanConversationState()
		}()
	}

	h.touchConversation(conversationKey)

	// Extract text from item list (text message or voice transcription)
	text := extractText(msg)
	if text == "" {
		if voiceText := extractVoiceText(msg); voiceText != "" {
			text = voiceText
			log.Printf("[handler] voice transcription from %s: %q", msg.FromUserID, truncate(text, 80))
		}
	}

	// Check if message has media items (don't download yet — defer to dispatch)
	hasMedia := msgHasMedia(msg)

	if text == "" && !hasMedia {
		log.Printf("[handler] skipping message from %s with no usable content (message_id=%d, items=%s)",
			msg.FromUserID, msg.MessageID, describeItemTypes(msg))
		return
	}

	log.Printf("[handler] received from %s (bot=%s, message_id=%d, items=%s): %q (media=%t)",
		msg.FromUserID, botID, msg.MessageID, describeItemTypes(msg), truncate(text, 80), hasMedia)

	// Store context token for this user
	h.contextTokens.Store(conversationKey, msg.ContextToken)

	// Generate a clientID for this reply (used to correlate typing → finish)
	clientID := NewClientID()

	// Intercept URLs: save to Linkhoard directly without AI agent
	trimmed := strings.TrimSpace(text)
	if h.saveDir != "" && IsURL(trimmed) {
		rawURL := ExtractURL(trimmed)
		if rawURL != "" {
			log.Printf("[handler] saving URL to linkhoard: %s", rawURL)
			title, err := SaveLinkToLinkhoard(ctx, h.saveDir, rawURL)
			var reply string
			if err != nil {
				log.Printf("[handler] link save failed: %v", err)
				reply = fmt.Sprintf("保存失败: %v", err)
			} else {
				reply = fmt.Sprintf("已保存: %s", title)
			}
			if err := SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID); err != nil {
				log.Printf("[handler] failed to send reply to %s: %v", msg.FromUserID, err)
			}
			return
		}
	}

	// Built-in commands (no typing needed)
	if trimmed == "/info" {
		reply := h.buildStatus()
		if err := SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID); err != nil {
			log.Printf("[handler] failed to send reply to %s: %v", msg.FromUserID, err)
		}
		return
	} else if trimmed == "/help" {
		reply := buildHelpText()
		if err := SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID); err != nil {
			log.Printf("[handler] failed to send reply to %s: %v", msg.FromUserID, err)
		}
		return
	} else if trimmed == "/new" || trimmed == "/clear" {
		// Drop anything still buffered so it cannot leak into the fresh session.
		if dropped := h.takePending(conversationKey); dropped != nil {
			log.Printf("[handler] discarded buffered parts for %s on /new", conversationKey)
		}
		reply := h.resetDefaultSession(ctx, conversationKey)
		if err := SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID); err != nil {
			log.Printf("[handler] failed to send reply to %s: %v", msg.FromUserID, err)
		}
		return
	} else if strings.HasPrefix(trimmed, "/cwd") {
		reply := h.handleCwd(ctx, trimmed, conversationKey)
		if err := SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID); err != nil {
			log.Printf("[handler] failed to send reply to %s: %v", msg.FromUserID, err)
		}
		return
	}

	// Intercept bare file paths: send files directly without AI agent
	if paths := extractSendableFilePaths(trimmed); len(paths) > 0 {
		for _, p := range paths {
			if err := SendMediaFromPath(ctx, client, msg.FromUserID, p, msg.ContextToken); err != nil {
				log.Printf("[handler] failed to send file %s to %s: %v", p, msg.FromUserID, err)
				reply := fmt.Sprintf("发送失败: %s (%v)", filepath.Base(p), err)
				SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID)
			} else {
				log.Printf("[handler] sent file %s to %s", filepath.Base(p), msg.FromUserID)
			}
		}
		return
	}

	// Route: "/agentname message" or "@agent1 @agent2 message" -> specific agent(s)
	agentNames, message := h.parseCommand(text)

	// No command prefix -> buffer for coalescing (text + image may arrive separately)
	if len(agentNames) == 0 {
		h.coalesceAndDispatch(ctx, client, msg, conversationKey, text)
		return
	}

	// No message -> switch default agent (only first name)
	if message == "" {
		if len(agentNames) == 1 && h.isKnownAgent(agentNames[0]) {
			reply := h.switchDefault(ctx, agentNames[0])
			if err := SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID); err != nil {
				log.Printf("[handler] failed to send reply to %s: %v", msg.FromUserID, err)
			}
		} else if len(agentNames) == 1 && !h.isKnownAgent(agentNames[0]) {
			// Unknown agent -> forward to default
			h.coalesceAndDispatch(ctx, client, msg, conversationKey, text)
		} else {
			reply := "Usage: specify one agent to switch, or add a message to broadcast"
			if err := SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID); err != nil {
				log.Printf("[handler] failed to send reply to %s: %v", msg.FromUserID, err)
			}
		}
		return
	}

	// Filter to known agents; if single unknown agent -> forward to default
	var knownNames []string
	for _, name := range agentNames {
		if h.isKnownAgent(name) {
			knownNames = append(knownNames, name)
		}
	}
	if len(knownNames) == 0 {
		// No known agents -> forward entire text to default agent
		h.coalesceAndDispatch(ctx, client, msg, conversationKey, text)
		return
	}

	// Send typing indicator
	go func() {
		if typingErr := SendTypingState(ctx, client, msg.FromUserID, msg.ContextToken); typingErr != nil {
			log.Printf("[handler] failed to send typing state: %v", typingErr)
		}
	}()

	// A buffered image the user sent moments before addressing an agent belongs
	// with this request, so fold it in rather than dispatching it separately.
	rawMsgs := []ilink.WeixinMessage{msg}
	if buffered := h.takePending(conversationKey); buffered != nil {
		log.Printf("[handler] merged %d buffered part(s) into agent command for %s", len(buffered.rawMsgs), conversationKey)
		rawMsgs = append(buffered.rawMsgs, msg)
		if buffered.text != "" {
			message = buffered.text + "\n" + message
		}
	}

	var mediaContent []agent.ContentBlock
	for _, rawMsg := range rawMsgs {
		mediaContent = append(mediaContent, h.extractMediaContent(ctx, rawMsg)...)
	}

	if len(knownNames) == 1 {
		// Single agent
		h.sendToNamedAgent(ctx, client, msg, conversationKey, knownNames[0], message, mediaContent, clientID)
	} else {
		// Multi-agent broadcast: parallel dispatch, send replies as they arrive
		h.broadcastToAgents(ctx, client, msg, conversationKey, knownNames, message, mediaContent)
	}
}

// coalesceAndDispatch buffers message parts from the same user and waits briefly
// for additional parts (e.g., image following text) before dispatching.
// WeChat sends text and image as separate protocol messages. Raw messages are
// buffered and media is downloaded only at dispatch time, keeping the coalesce
// window short (~500ms) regardless of CDN download latency.
//
// Adaptive window: if the buffer contains only media without text, the window
// extends to coalesceWindowMediaOnly (3s) to allow the user time to type a
// follow-up question. Once text arrives, the window shortens to coalesceWindow
// (500ms) since the message is likely complete.
func (h *Handler) coalesceAndDispatch(ctx context.Context, client *ilink.Client, msg ilink.WeixinMessage, conversationKey, text string) {
	h.pendingMu.Lock()
	p, exists := h.pending[conversationKey]
	if exists {
		// Merge into existing pending message
		if text != "" {
			if p.text != "" {
				p.text += "\n" + text
			} else {
				p.text = text
			}
		}
		if msgHasMedia(msg) {
			p.rawMsgs = append(p.rawMsgs, msg)
		}
		p.msg = msg
		p.client = client

		// Pick window based on merged state
		window := coalescePickWindow(p.text, p.rawMsgs)
		log.Printf("[handler] coalesced message part for %s (text=%t, hasMedia=%t, window=%s)", conversationKey, text != "", msgHasMedia(msg), window)
		p.timer.Reset(window)
		h.pendingMu.Unlock()
		return
	}

	// Create new pending message
	h.pendingGen++
	pm := &pendingMessage{
		text:            text,
		client:          client,
		msg:             msg,
		conversationKey: conversationKey,
		gen:             h.pendingGen,
	}
	if msgHasMedia(msg) {
		pm.rawMsgs = append(pm.rawMsgs, msg)
	}
	h.pending[conversationKey] = pm

	window := coalescePickWindow(pm.text, pm.rawMsgs)
	log.Printf("[handler] new coalesce buffer for %s (text=%t, hasMedia=%t, window=%s)", conversationKey, text != "", msgHasMedia(msg), window)

	// Start timer — when it fires, download media and dispatch the merged message
	gen := pm.gen
	pm.timer = time.AfterFunc(window, func() {
		h.pendingMu.Lock()
		p := h.pending[conversationKey]
		// Resetting an already-fired AfterFunc timer schedules the callback
		// again, so this may be a stale invocation aimed at a buffer that has
		// already been dispatched. Only flush the buffer this timer owns.
		if p == nil || p.gen != gen {
			h.pendingMu.Unlock()
			return
		}
		delete(h.pending, conversationKey)
		h.pendingMu.Unlock()

		h.dispatchPending(ctx, p)
	})

	h.pendingMu.Unlock()
}

// dispatchPending downloads any buffered media and sends the merged message to
// the default agent.
func (h *Handler) dispatchPending(ctx context.Context, p *pendingMessage) {
	var allMedia []agent.ContentBlock
	for _, rawMsg := range p.rawMsgs {
		allMedia = append(allMedia, h.extractMediaContent(ctx, rawMsg)...)
	}

	log.Printf("[handler] dispatching coalesced message for %s (text=%q, media=%d)", p.conversationKey, truncate(p.text, 40), len(allMedia))
	h.sendToDefaultAgent(ctx, p.client, p.msg, p.conversationKey, p.text, allMedia, NewClientID())
}

// takePending removes and returns the buffered parts for a conversation,
// stopping its timer. Returns nil when nothing is buffered.
func (h *Handler) takePending(conversationKey string) *pendingMessage {
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()

	p := h.pending[conversationKey]
	if p == nil {
		return nil
	}
	delete(h.pending, conversationKey)
	if p.timer != nil {
		p.timer.Stop()
	}
	// Generations are globally unique, so a timer that already fired and is
	// waiting on the mutex will not match any buffer created after this one.
	return p
}

// coalescePickWindow returns the appropriate coalesce window duration.
// Media-only (no text yet) → longer window to wait for follow-up text.
// Has text (with or without media) → short window, message is likely complete.
func coalescePickWindow(text string, rawMsgs []ilink.WeixinMessage) time.Duration {
	if text == "" && len(rawMsgs) > 0 {
		return coalesceWindowMediaOnly
	}
	return coalesceWindow
}

// msgHasMedia checks if a message contains media items without downloading them.
func msgHasMedia(msg ilink.WeixinMessage) bool {
	for _, item := range msg.ItemList {
		switch item.Type {
		case ilink.ItemTypeImage, ilink.ItemTypeFile, ilink.ItemTypeVideo:
			return true
		}
	}
	return false
}

// describeItemTypes renders a message's item types for diagnostics, so an
// unexpected or unhandled payload is identifiable from the log alone.
func describeItemTypes(msg ilink.WeixinMessage) string {
	if len(msg.ItemList) == 0 {
		return "[]"
	}
	names := make([]string, 0, len(msg.ItemList))
	for _, item := range msg.ItemList {
		names = append(names, itemTypeName(item.Type))
	}
	return "[" + strings.Join(names, " ") + "]"
}

func itemTypeName(t int) string {
	switch t {
	case ilink.ItemTypeNone:
		return "none"
	case ilink.ItemTypeText:
		return "text"
	case ilink.ItemTypeImage:
		return "image"
	case ilink.ItemTypeVoice:
		return "voice"
	case ilink.ItemTypeFile:
		return "file"
	case ilink.ItemTypeVideo:
		return "video"
	default:
		return fmt.Sprintf("unknown(%d)", t)
	}
}

// sendToDefaultAgent sends the message to the default agent and replies.
func (h *Handler) sendToDefaultAgent(ctx context.Context, client *ilink.Client, msg ilink.WeixinMessage, conversationKey, text string, media []agent.ContentBlock, clientID string) {
	go func() {
		if typingErr := SendTypingState(ctx, client, msg.FromUserID, msg.ContextToken); typingErr != nil {
			log.Printf("[handler] failed to send typing state: %v", typingErr)
		}
	}()

	h.mu.RLock()
	defaultName := h.defaultName
	h.mu.RUnlock()

	ag := h.getDefaultAgent()
	var reply string
	if ag != nil {
		var err error
		reply, err = h.chatWithAgentMultiModal(ctx, ag, conversationKey, text, media)
		if err != nil {
			reply = fmt.Sprintf("Error: %v", err)
		}
	} else {
		log.Printf("[handler] agent not ready, using echo mode for %s", msg.FromUserID)
		reply = "[echo] " + text
	}

	h.sendReplyWithMedia(ctx, client, msg, defaultName, conversationKey, reply, clientID)
}

// sendToNamedAgent sends the message to a specific agent and replies.
func (h *Handler) sendToNamedAgent(ctx context.Context, client *ilink.Client, msg ilink.WeixinMessage, conversationKey, name, message string, media []agent.ContentBlock, clientID string) {
	ag, agErr := h.getAgent(ctx, name)
	if agErr != nil {
		log.Printf("[handler] agent %q not available: %v", name, agErr)
		reply := fmt.Sprintf("Agent %q is not available: %v", name, agErr)
		SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID)
		return
	}

	reply, err := h.chatWithAgentMultiModal(ctx, ag, conversationKey, message, media)
	if err != nil {
		reply = fmt.Sprintf("Error: %v", err)
	}
	h.sendReplyWithMedia(ctx, client, msg, name, conversationKey, reply, clientID)
}

// broadcastToAgents sends the message to multiple agents in parallel.
// Each reply is sent as a separate message with the agent name prefix.
func (h *Handler) broadcastToAgents(ctx context.Context, client *ilink.Client, msg ilink.WeixinMessage, conversationKey string, names []string, message string, media []agent.ContentBlock) {
	type result struct {
		name  string
		reply string
	}

	ch := make(chan result, len(names))

	for _, name := range names {
		go func(n string) {
			ag, err := h.getAgent(ctx, n)
			if err != nil {
				ch <- result{name: n, reply: fmt.Sprintf("Error: %v", err)}
				return
			}
			reply, err := h.chatWithAgentMultiModal(ctx, ag, conversationKey, message, media)
			if err != nil {
				ch <- result{name: n, reply: fmt.Sprintf("Error: %v", err)}
				return
			}
			ch <- result{name: n, reply: reply}
		}(name)
	}

	// Send replies as they arrive
	for range names {
		r := <-ch
		reply := fmt.Sprintf("[%s] %s", r.name, r.reply)
		clientID := NewClientID()
		h.sendReplyWithMedia(ctx, client, msg, r.name, conversationKey, reply, clientID)
	}
}

// sendReplyWithMedia sends a text reply and any extracted image URLs.
func (h *Handler) sendReplyWithMedia(ctx context.Context, client *ilink.Client, msg ilink.WeixinMessage, agentName, conversationKey, reply, clientID string) {
	imageURLs := ExtractImageURLs(reply)
	allowedRoots := h.allowedAttachmentRoots(agentName, conversationKey)
	attachmentPaths := extractReplyAttachmentPaths(reply, allowedRoots)

	var sentPaths []string
	var failedPaths []string
	sentFileNames := make(map[string]bool) // track sent basenames to skip duplicates
	for _, attachmentPath := range attachmentPaths {
		baseName := filepath.Base(attachmentPath)
		if !isAllowedAttachmentPath(attachmentPath, allowedRoots) {
			// Skip if the same file was already sent from another (allowed) path
			if sentFileNames[baseName] {
				log.Printf("[handler] skipping duplicate attachment (already sent): %s", attachmentPath)
				sentPaths = append(sentPaths, attachmentPath)
				continue
			}
			log.Printf("[handler] rejected attachment outside allowed roots for agent %q: %s", agentName, attachmentPath)
			failedPaths = append(failedPaths, attachmentPath)
			continue
		}
		if err := SendMediaFromPath(ctx, client, msg.FromUserID, attachmentPath, msg.ContextToken); err != nil {
			log.Printf("[handler] failed to send attachment to %s: %v", msg.FromUserID, err)
			failedPaths = append(failedPaths, attachmentPath)
			continue
		}
		sentPaths = append(sentPaths, attachmentPath)
		sentFileNames[baseName] = true
	}

	reply = rewriteReplyWithAttachmentResults(reply, sentPaths, failedPaths)

	if err := SendTextReply(ctx, client, msg.FromUserID, reply, msg.ContextToken, clientID); err != nil {
		log.Printf("[handler] failed to send reply to %s: %v", msg.FromUserID, err)
	}

	for _, imgURL := range imageURLs {
		if err := SendMediaFromURL(ctx, client, msg.FromUserID, imgURL, msg.ContextToken); err != nil {
			log.Printf("[handler] failed to send image to %s: %v", msg.FromUserID, err)
		}
	}
}

func (h *Handler) allowedAttachmentRoots(agentName, conversationKey string) []string {
	roots := []string{defaultAttachmentWorkspace()}

	// The directory the agent is actually working in for this conversation —
	// either the per-user workspace or one the user selected via /cwd.
	if conversationKey != "" {
		roots = append(roots, h.resolveConversationCwd(conversationKey))
	}

	h.mu.RLock()
	agentDir := h.agentWorkDirs[agentName]
	extraRoots := h.agentAllowedRoots[agentName]
	h.mu.RUnlock()

	if agentDir != "" {
		roots = append(roots, agentDir)
	}
	roots = append(roots, extraRoots...)

	return roots
}

// chatWithAgent sends a message to an agent and returns the reply, with logging.
// It also ensures the per-user workspace directory is set before dispatching.
func (h *Handler) chatWithAgent(ctx context.Context, ag agent.Agent, conversationKey, message string) (string, error) {
	info := ag.Info()
	log.Printf("[handler] dispatching to agent (%s) for %s", info, conversationKey)

	// Point the agent at this conversation's workspace. resolveConversationCwd
	// preserves a directory the user chose via /cwd.
	ag.SetConversationCwd(conversationKey, h.resolveConversationCwd(conversationKey))

	start := time.Now()
	reply, err := ag.Chat(ctx, conversationKey, message)
	elapsed := time.Since(start)

	if err != nil {
		log.Printf("[handler] agent error (%s, elapsed=%s): %v", info, elapsed, err)
		return "", err
	}

	log.Printf("[handler] agent replied (%s, elapsed=%s): %q", info, elapsed, truncate(reply, 100))
	return reply, nil
}

// chatWithAgentMultiModal sends text and optional media to an agent.
// If the agent supports MultiModalAgent and there is media content, uses ChatWithContent.
// Otherwise falls back to text-only Chat.
func (h *Handler) chatWithAgentMultiModal(ctx context.Context, ag agent.Agent, conversationKey, text string, media []agent.ContentBlock) (string, error) {
	if len(media) == 0 {
		return h.chatWithAgent(ctx, ag, conversationKey, text)
	}

	mm, ok := ag.(agent.MultiModalAgent)
	if !ok {
		// Agent doesn't support multi-modal; describe media in text
		desc := describeMediaContent(media)
		if text != "" {
			text = text + "\n\n" + desc
		} else {
			text = desc
		}
		return h.chatWithAgent(ctx, ag, conversationKey, text)
	}

	// Build content blocks: text first, then media
	var content []agent.ContentBlock
	if text != "" {
		content = append(content, agent.ContentBlock{Type: "text", Text: text})
	}
	content = append(content, media...)

	info := ag.Info()
	log.Printf("[handler] dispatching multi-modal (%d blocks) to agent (%s) for %s", len(content), info, conversationKey)

	// Point the agent at this conversation's workspace. resolveConversationCwd
	// preserves a directory the user chose via /cwd.
	ag.SetConversationCwd(conversationKey, h.resolveConversationCwd(conversationKey))

	start := time.Now()
	reply, err := mm.ChatWithContent(ctx, conversationKey, content)
	elapsed := time.Since(start)

	if err != nil {
		log.Printf("[handler] agent error (%s, elapsed=%s): %v", info, elapsed, err)
		return "", err
	}

	log.Printf("[handler] agent replied (%s, elapsed=%s): %q", info, elapsed, truncate(reply, 100))
	return reply, nil
}

// extractMediaContent downloads media from message items and returns content blocks.
func (h *Handler) extractMediaContent(ctx context.Context, msg ilink.WeixinMessage) []agent.ContentBlock {
	var blocks []agent.ContentBlock

	for _, item := range msg.ItemList {
		switch item.Type {
		case ilink.ItemTypeImage:
			if item.ImageItem == nil {
				continue
			}
			data, err := h.downloadMediaItem(ctx, item.ImageItem.URL, item.ImageItem.Media)
			if err != nil {
				log.Printf("[handler] failed to download image from %s: %v", msg.FromUserID, err)
				continue
			}
			mediaType := "image/jpeg"
			if ext := detectImageExt(data); ext == ".png" {
				mediaType = "image/png"
			} else if ext == ".gif" {
				mediaType = "image/gif"
			} else if ext == ".webp" {
				mediaType = "image/webp"
			}
			log.Printf("[handler] downloaded image from %s (%d bytes, %s)", msg.FromUserID, len(data), mediaType)
			blocks = append(blocks, agent.ContentBlock{
				Type:      "image",
				Data:      base64.StdEncoding.EncodeToString(data),
				MediaType: mediaType,
			})

		case ilink.ItemTypeFile:
			if item.FileItem == nil {
				continue
			}
			block := h.handleFileItem(ctx, msg.FromUserID, item.FileItem)
			if block != nil {
				blocks = append(blocks, *block)
			}

		case ilink.ItemTypeVideo:
			if item.VideoItem == nil {
				continue
			}
			blocks = append(blocks, agent.ContentBlock{
				Type: "text",
				Text: "[收到一条视频消息，暂不支持视频内容解析]",
			})
		}
	}

	return blocks
}

// downloadMediaItem downloads content from a URL or CDN media reference.
func (h *Handler) downloadMediaItem(ctx context.Context, url string, media *ilink.MediaInfo) ([]byte, error) {
	if url != "" {
		data, _, err := downloadFile(ctx, url)
		return data, err
	}
	if media != nil && media.EncryptQueryParam != "" {
		return DownloadFileFromCDN(ctx, media.EncryptQueryParam, media.AESKey)
	}
	return nil, fmt.Errorf("no URL or media info available")
}

// handleFileItem downloads a file and returns a text content block describing it.
func (h *Handler) handleFileItem(ctx context.Context, fromUserID string, file *ilink.FileItem) *agent.ContentBlock {
	if file.Media == nil || file.Media.EncryptQueryParam == "" {
		log.Printf("[handler] file has no media info from %s", fromUserID)
		return &agent.ContentBlock{
			Type: "text",
			Text: fmt.Sprintf("[收到文件: %s，但无法下载]", file.FileName),
		}
	}

	data, err := DownloadFileFromCDN(ctx, file.Media.EncryptQueryParam, file.Media.AESKey)
	if err != nil {
		log.Printf("[handler] failed to download file %s from %s: %v", file.FileName, fromUserID, err)
		return &agent.ContentBlock{
			Type: "text",
			Text: fmt.Sprintf("[收到文件: %s，下载失败: %v]", file.FileName, err),
		}
	}

	log.Printf("[handler] downloaded file %s from %s (%d bytes)", file.FileName, fromUserID, len(data))

	if isTextFile(file.FileName, data) {
		return &agent.ContentBlock{
			Type: "text",
			Text: fmt.Sprintf("[文件: %s]\n%s", file.FileName, string(data)),
		}
	}

	return &agent.ContentBlock{
		Type: "text",
		Text: fmt.Sprintf("[收到二进制文件: %s, 大小: %s 字节]", file.FileName, file.Len),
	}
}

// isTextFile checks if a file appears to be text-based by name and content.
func isTextFile(name string, data []byte) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".txt", ".md", ".csv", ".json", ".xml", ".yaml", ".yml",
		".html", ".css", ".js", ".ts", ".py", ".go", ".java",
		".c", ".cpp", ".h", ".rs", ".rb", ".sh", ".bat", ".ps1",
		".sql", ".log", ".ini", ".conf", ".cfg", ".toml", ".env":
		return true
	}
	// Check if content looks like text (no null bytes in first 512 bytes)
	check := data
	if len(check) > 512 {
		check = check[:512]
	}
	for _, b := range check {
		if b == 0 {
			return false
		}
	}
	return true
}

// describeMediaContent generates text descriptions for media blocks (fallback for non-multi-modal agents).
func describeMediaContent(blocks []agent.ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "image":
			parts = append(parts, "[用户发送了一张图片]")
		case "text":
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// switchDefault switches the default agent. Starts it on demand if needed.
// The change is persisted to config file.
func (h *Handler) switchDefault(ctx context.Context, name string) string {
	ag, err := h.getAgent(ctx, name)
	if err != nil {
		log.Printf("[handler] failed to switch default to %q: %v", name, err)
		return fmt.Sprintf("Failed to switch to %q: %v", name, err)
	}

	h.mu.Lock()
	old := h.defaultName
	h.defaultName = name
	h.agents[name] = ag
	h.mu.Unlock()

	// Persist to config file
	if h.saveDefault != nil {
		if err := h.saveDefault(name); err != nil {
			log.Printf("[handler] failed to save default agent to config: %v", err)
		} else {
			log.Printf("[handler] saved default agent %q to config", name)
		}
	}

	info := ag.Info()
	log.Printf("[handler] switched default agent: %s -> %s (%s)", old, name, info)
	return fmt.Sprintf("switch to %s", name)
}

// resetDefaultSession resets the session for the given userID on the default agent.
func (h *Handler) resetDefaultSession(ctx context.Context, userID string) string {
	ag := h.getDefaultAgent()
	if ag == nil {
		return "No agent running."
	}
	name := ag.Info().Name
	sessionID, err := ag.ResetSession(ctx, userID)
	if err != nil {
		log.Printf("[handler] reset session failed for %s: %v", userID, err)
		return fmt.Sprintf("Failed to reset session: %v", err)
	}
	if sessionID != "" {
		return fmt.Sprintf("已创建新的%s会话\n%s", name, sessionID)
	}
	return fmt.Sprintf("已创建新的%s会话", name)
}

// handleCwd handles the /cwd command. It updates the working directory for the
// requesting user only, and recreates their agent sessions so the new directory
// takes effect immediately (ACP fixes a session's cwd at creation time).
func (h *Handler) handleCwd(ctx context.Context, trimmed, conversationKey string) string {
	arg := strings.TrimSpace(strings.TrimPrefix(trimmed, "/cwd"))
	if arg == "" {
		return fmt.Sprintf("cwd: %s", h.resolveConversationCwd(conversationKey))
	}

	// Expand ~ to home directory
	if arg == "~" {
		home, err := os.UserHomeDir()
		if err == nil {
			arg = home
		}
	} else if strings.HasPrefix(arg, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			arg = filepath.Join(home, arg[2:])
		}
	}

	// Resolve to absolute path
	absPath, err := filepath.Abs(arg)
	if err != nil {
		return fmt.Sprintf("Invalid path: %v", err)
	}

	// Verify directory exists
	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("Path not found: %s", absPath)
	}
	if !info.IsDir() {
		return fmt.Sprintf("Not a directory: %s", absPath)
	}

	// Record the choice so routine dispatch stops falling back to the default
	// per-user workspace.
	h.mu.Lock()
	if h.userCwd == nil {
		h.userCwd = make(map[string]string)
	}
	h.userCwd[conversationKey] = absPath
	agents := make(map[string]agent.Agent, len(h.agents))
	for name, ag := range h.agents {
		agents[name] = ag
	}
	h.mu.Unlock()

	for name, ag := range agents {
		ag.SetConversationCwd(conversationKey, absPath)
		log.Printf("[handler] updated per-user cwd for agent %s, conversation %s: %s", name, conversationKey, absPath)
	}

	// An ACP session's cwd is fixed when the session is created, so an existing
	// session would keep using the old directory. Recreate it.
	var resetFailures []string
	for name, ag := range agents {
		if _, err := ag.ResetSession(ctx, conversationKey); err != nil {
			log.Printf("[handler] failed to recreate session for agent %s after /cwd: %v", name, err)
			resetFailures = append(resetFailures, name)
		}
	}

	if len(resetFailures) > 0 {
		return fmt.Sprintf("cwd: %s\n会话重建失败(%s)，请手动发送 /new", absPath, strings.Join(resetFailures, ", "))
	}
	return fmt.Sprintf("cwd: %s\n已重建会话，新目录立即生效", absPath)
}

// buildStatus returns a short status string showing the current default agent.
func (h *Handler) buildStatus() string {
	h.mu.RLock()
	defer h.mu.RUnlock()

	if h.defaultName == "" {
		return "agent: none (echo mode)"
	}

	ag, ok := h.agents[h.defaultName]
	if !ok {
		return fmt.Sprintf("agent: %s (not started)", h.defaultName)
	}

	info := ag.Info()
	return fmt.Sprintf("agent: %s\ntype: %s\nmodel: %s", h.defaultName, info.Type, info.Model)
}

func buildHelpText() string {
	return `Available commands:
@agent or /agent - Switch default agent
@agent msg or /agent msg - Send to a specific agent
@a @b msg - Broadcast to multiple agents
/new or /clear - Start a new session
/cwd /path - Switch workspace directory
/info - Show current agent info
/help - Show this help message

Aliases: /cc(claude) /cx(codex) /cs(cursor) /km(kimi) /gm(gemini) /ag(antigravity) /oc(openclaw) /ocd(opencode) /pi(pi) /cp(copilot) /dr(droid) /if(iflow) /kr(kiro) /qw(qwen)`
}

func extractText(msg ilink.WeixinMessage) string {
	for _, item := range msg.ItemList {
		if item.Type == ilink.ItemTypeText && item.TextItem != nil {
			return item.TextItem.Text
		}
	}
	return ""
}

func extractVoiceText(msg ilink.WeixinMessage) string {
	for _, item := range msg.ItemList {
		if item.Type == ilink.ItemTypeVoice && item.VoiceItem != nil && item.VoiceItem.Text != "" {
			return item.VoiceItem.Text
		}
	}
	return ""
}

func detectImageExt(data []byte) string {
	if len(data) < 4 {
		return ".bin"
	}
	// PNG: 89 50 4E 47
	if data[0] == 0x89 && data[1] == 0x50 && data[2] == 0x4E && data[3] == 0x47 {
		return ".png"
	}
	// JPEG: FF D8 FF
	if data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return ".jpg"
	}
	// GIF: 47 49 46
	if data[0] == 0x47 && data[1] == 0x49 && data[2] == 0x46 {
		return ".gif"
	}
	// WebP: 52 49 46 46 ... 57 45 42 50
	if len(data) >= 12 && data[0] == 0x52 && data[1] == 0x49 && data[8] == 0x57 && data[9] == 0x45 {
		return ".webp"
	}
	// BMP: 42 4D
	if data[0] == 0x42 && data[1] == 0x4D {
		return ".bmp"
	}
	return ".jpg" // default to jpg for WeChat images
}
