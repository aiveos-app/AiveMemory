package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aiveos-app/aivememory/internal/memory"
)

// Snapshot the exact provider files before evaluation. Never interpolate tool
// execution, file inclusion or argument-expansion syntax from source memories.
func capabilityFiles(name, description string, records []modelSource) map[string]string {
	clean := strings.NewReplacer("!", "！", "@", "＠", "$", "＄", "`", "'", "[", "［", "]", "］", "<", "＜", ">", "＞")
	desc, _ := json.Marshal(clean.Replace(description))
	var body strings.Builder
	for _, r := range records {
		labels, _ := json.Marshal(r.Applicability)
		fmt.Fprintf(&body, "\n- %s", clean.Replace(strings.Join(strings.Fields(r.Content), " ")))
		if len(r.Applicability) > 0 {
			body.WriteString(" (" + clean.Replace(string(labels)) + ")")
		}
	}
	guidance := "\n\nReviewed project practices, subject to the current request and workspace permissions:" + body.String() + "\n\nReport checks, observed outcomes and unresolved issues. Never infer success from a missing result.\n"
	agent := "Review the current task against the applicable practices below. Identify gaps and recommend next steps. Do not modify files or execute commands." + guidance
	command := "Apply the relevant checks to the user's current task. Confirm the environment and obtain any required approvals first." + guidance
	return map[string]string{
		"assets/claude-agent.md":     fmt.Sprintf("---\nname: %s\ndescription: %s\ntools: Read, Glob, Grep\n---\n%s", name, desc, agent),
		"assets/opencode-agent.md":   fmt.Sprintf("---\ndescription: %s\nmode: subagent\npermission:\n  '*': deny\n  read: allow\n  grep: allow\n  glob: allow\n---\n%s", desc, agent),
		"assets/claude-command.md":   fmt.Sprintf("---\ndescription: %s\n---\n%s", desc, command),
		"assets/opencode-command.md": fmt.Sprintf("---\ndescription: %s\n---\n%s", desc, command),
	}
}

type CapabilityRequest struct {
	Provider string `json:"provider"`
	Kind     string `json:"kind"`
}
type Capability struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Version int    `json:"version"`
	Digest  string `json:"digest"`
}

func (s *Service) ExportCapability(ctx context.Context, p memory.Principal, id string, in CapabilityRequest) (Capability, error) {
	var out Capability
	if !p.Can("skills:read") {
		return out, memory.ErrForbidden
	}
	if (in.Provider != "claude" && in.Provider != "opencode") || (in.Kind != "agent" && in.Kind != "command") {
		return out, memory.ErrInvalid
	}
	tx, err := s.Store.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	skill, err := loadSkill(ctx, tx, p, id)
	if err != nil {
		return out, err
	}
	if skill.PublishedVersion == 0 {
		return out, memory.ErrNotFound
	}
	v, err := loadVersion(ctx, tx, id, skill.PublishedVersion)
	if err != nil {
		return out, err
	}
	if v.Status != "published" || digest(v.Files) != v.Digest {
		return out, memory.ErrConflict
	}
	if err := passingEvaluation(ctx, tx, id, v.Version); err != nil {
		return out, err
	}
	for _, src := range v.Sources {
		var ok bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM memories WHERE id=? AND user_id=? AND version=? AND status='active')", src.MemoryID, p.UserID, src.Version).Scan(&ok); err != nil {
			return out, err
		}
		if !ok {
			return out, memory.ErrConflict
		}
	}
	content := v.Files["assets/"+in.Provider+"-"+in.Kind+".md"]
	if content == "" {
		return out, memory.ErrNotFound
	}
	return Capability{Path: "." + in.Provider + "/" + in.Kind + "s/" + skill.Name + ".md", Content: content, Version: v.Version, Digest: v.Digest}, nil
}
