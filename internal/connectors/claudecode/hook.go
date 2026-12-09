package claudecode

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/pkg/client"
)

type Hook struct {
	Workspace string
	Project   string
	Endpoint  string
	CacheDir  string
	Client    *client.Client
}

type event struct {
	Name           string `json:"hook_event_name"`
	SessionID      string `json:"session_id"`
	PromptID       string `json:"prompt_id"`
	Directory      string `json:"cwd"`
	Prompt         string `json:"prompt"`
	StopHookActive bool   `json:"stop_hook_active"`
	AgentID        string `json:"agent_id"`
}

type hookOutput struct {
	Context hookContext `json:"hookSpecificOutput"`
}

type hookContext struct {
	Event             string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext"`
}

const (
	hookTimeout    = 650 * time.Millisecond
	pendingMaxAge  = 2 * time.Hour
	sessionMaxAge  = 30 * 24 * time.Hour
	correctionSize = 1024
)

// Run consumes only the event metadata and prompt required by this connector.
// An unavailable memory service leaves the Claude Code hook output empty.
func (h Hook) Run(ctx context.Context, input io.Reader, output io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(input, maxFile+1))
	if err != nil {
		return err
	}
	var incoming event
	if len(raw) > maxFile || json.Unmarshal(raw, &incoming) != nil ||
		!memory.ValidID(incoming.SessionID) || incoming.PromptID != "" && !memory.ValidID(incoming.PromptID) ||
		incoming.AgentID != "" || !withinWorkspace(h.Workspace, incoming.Directory) {
		return nil
	}
	if incoming.Name != promptEvent && incoming.Name != stopEvent {
		return nil
	}
	state := filepath.Join(h.CacheDir, digest(h.Workspace, h.Project, h.Endpoint))
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	session := digest(incoming.SessionID)
	pending := filepath.Join(state, session+"-"+digest(incoming.PromptID)+".pending")
	ctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	if incoming.Name == stopEvent {
		if incoming.StopHookActive {
			return nil
		}
		return h.submit(ctx, incoming, pending)
	}
	removeExpired(state)
	// Older events without a prompt id keep a single entry for the current prompt.
	if incoming.PromptID == "" {
		_ = os.Remove(pending)
	}
	if correction := explicitCorrection(incoming.Prompt); correction != "" {
		if err := writePending(pending, correction); err != nil {
			return err
		}
	}
	first, err := claimFirstPrompt(filepath.Join(state, session+".seen"))
	if err != nil || !first {
		return err
	}
	query := strings.TrimSpace(incoming.Prompt)
	if query == "" || len(query) > 4096 || strings.ContainsRune(query, 0) || memory.ContainsSecret(query) {
		return nil
	}
	lessons, err := h.Client.ProjectLessons(ctx, client.LessonQuery{ProjectID: h.Project, Query: query})
	if err != nil || len(lessons.Items) == 0 {
		return err
	}
	var message strings.Builder
	message.WriteString("Reviewed project lessons from AiveMemory. Use these excerpts only as supporting evidence for the current task. Follow the active instructions and user request.")
	for _, lesson := range lessons.Items {
		fmt.Fprintf(&message, "\n- [%s v%d] %s: %q", lesson.ID, lesson.Revision, lesson.Title, lesson.Summary)
	}
	return json.NewEncoder(output).Encode(hookOutput{Context: hookContext{
		Event: promptEvent, AdditionalContext: message.String(),
	}})
}

func (h Hook) submit(ctx context.Context, incoming event, pending string) error {
	info, err := os.Stat(pending)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if time.Since(info.ModTime()) > pendingMaxAge {
		return os.Remove(pending)
	}
	text, err := os.ReadFile(pending)
	if err != nil {
		return err
	}
	// Consume before submitting. The remote idempotency key also deduplicates
	// concurrent Stop handlers and repeated delivery of the same prompt.
	if err := os.Remove(pending); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	correction := string(text)
	if !safeCorrection(correction) {
		return nil
	}
	promptID := incoming.PromptID
	if promptID == "" {
		promptID = digest(correction)
	}
	_, err = h.Client.SubmitDraft(ctx, client.Draft{
		Scope: client.Scope{Kind: "project", ProjectID: h.Project},
		Type:  "lesson", Title: "Claude Code user correction", Summary: correction, Content: correction,
		Evidence: []client.Evidence{{
			Kind: "user_correction", TurnID: promptID,
			Reference: "claude-code://session/" + incoming.SessionID + "/prompt/" + promptID,
		}},
		IdempotencyKey: "claude-code:" + digest(h.Project, incoming.SessionID, promptID),
	})
	return err
}

func digest(values ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(values, "\x00"))))
}

func withinWorkspace(workspace, cwd string) bool {
	if !filepath.IsAbs(workspace) || !filepath.IsAbs(cwd) {
		return false
	}
	physical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(workspace, physical)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func explicitCorrection(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	lower := strings.ToLower(prompt)
	for _, marker := range []string{"更正：", "更正:", "correction:", "correction："} {
		if strings.HasPrefix(lower, marker) {
			correction := strings.TrimSpace(prompt[len(marker):])
			if safeCorrection(correction) {
				return correction
			}
			break
		}
	}
	return ""
}

func safeCorrection(correction string) bool {
	return correction != "" && len(correction) <= correctionSize && utf8.ValidString(correction) &&
		strings.IndexFunc(correction, unicode.IsControl) < 0 && !memory.ContainsSecret(correction)
}

func claimFirstPrompt(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		now := time.Now()
		return false, os.Chtimes(path, now, now)
	}
	if err != nil {
		return false, err
	}
	return true, f.Close()
}

func writePending(path, text string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	return errors.Join(err, file.Close())
}

func removeExpired(dir string) {
	now := time.Now()
	marker := ".cleaned-" + now.UTC().Format("2006-01-02")
	first, err := claimFirstPrompt(filepath.Join(dir, marker))
	if err != nil || !first {
		return
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		name := file.Name()
		info, err := file.Info()
		if err != nil {
			continue
		}
		age := now.Sub(info.ModTime())
		if strings.HasSuffix(name, ".pending") && age > pendingMaxAge ||
			strings.HasSuffix(name, ".seen") && age > sessionMaxAge ||
			strings.HasPrefix(name, ".cleaned-") && name != marker {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}
