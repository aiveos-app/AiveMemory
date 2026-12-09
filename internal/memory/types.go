// Package memory defines transport-independent memory and authorization types.
package memory

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var (
	ErrInvalid     = errors.New("invalid request")
	ErrNotFound    = errors.New("not found")
	ErrForbidden   = errors.New("forbidden")
	ErrConflict    = errors.New("conflict")
	ErrUnavailable = errors.New("unavailable")
)

const (
	Candidate  = "candidate"
	Active     = "active"
	Stale      = "stale"
	Superseded = "superseded"
	Archived   = "archived"
	Rejected   = "rejected"
)

type Scope struct {
	Kind       string `json:"kind,omitempty"`
	UserID     string `json:"user_id,omitempty"`
	ProjectID  string `json:"project_id,omitempty"`
	RunnerID   string `json:"runner_id,omitempty"`
	ProviderID string `json:"provider_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
}

func ValidID(id string) bool {
	if len(id) == 0 || len(id) > 160 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_:.@", r)) {
			return false
		}
	}
	return true
}

func (s Scope) Validate() error {
	for _, id := range []string{s.UserID, s.ProjectID, s.RunnerID, s.ProviderID, s.SessionID} {
		if id != "" && !ValidID(id) {
			return fmt.Errorf("%w: invalid scope identifier", ErrInvalid)
		}
	}
	if !ValidID(s.UserID) {
		return fmt.Errorf("%w: scope requires user_id", ErrInvalid)
	}
	valid := false
	switch s.Kind {
	case "user":
		valid = s.ProjectID == "" && s.RunnerID == "" && s.ProviderID == "" && s.SessionID == ""
	case "project":
		valid = s.ProjectID != "" && s.RunnerID == "" && s.ProviderID == "" && s.SessionID == ""
	case "runner":
		valid = s.RunnerID != "" && s.ProviderID == "" && s.SessionID == ""
	case "agent":
		valid = s.ProviderID != "" && s.SessionID == ""
	case "session":
		valid = s.RunnerID != "" && s.ProviderID != "" && s.SessionID != ""
	}
	if !valid {
		return fmt.Errorf("%w: scope fields do not match kind", ErrInvalid)
	}
	return nil
}

type Principal struct {
	ID           string   `json:"id"`
	UserID       string   `json:"user_id"`
	Projects     []string `json:"projects,omitempty"`
	RunnerID     string   `json:"runner_id,omitempty"`
	ProviderID   string   `json:"provider_id,omitempty"`
	SessionID    string   `json:"session_id,omitempty"`
	Admin        bool     `json:"admin,omitempty"`
	ProjectOnly  bool     `json:"project_only,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

func (p Principal) Can(capability string) bool {
	return p.ID != "" && p.UserID != "" && (p.Admin || slices.Contains(p.Capabilities, capability))
}

func (p Principal) Allows(s Scope) bool {
	if p.ID == "" || s.UserID == "" || p.UserID != s.UserID {
		return false
	}
	if p.Admin {
		return true
	}
	if p.ProjectOnly {
		return s.Kind == "project" && s.ProjectID != "" && slices.Contains(p.Projects, s.ProjectID) &&
			s.RunnerID == "" && s.ProviderID == "" && s.SessionID == ""
	}
	return (s.ProjectID == "" || slices.Contains(p.Projects, s.ProjectID)) &&
		(s.RunnerID == "" || s.RunnerID == p.RunnerID) &&
		(s.ProviderID == "" || s.ProviderID == p.ProviderID) &&
		(s.SessionID == "" || s.SessionID == p.SessionID)
}

// Resolve fills identifiers from a trusted principal and checks any caller-specified identifiers.
func (p Principal) Resolve(s Scope) (Scope, error) {
	if s.UserID == "" {
		s.UserID = p.UserID
	}
	if p.ProjectOnly && s.Kind == "" {
		s.Kind = "project"
	}
	if s.ProjectID == "" && s.Kind == "project" && len(p.Projects) == 1 {
		s.ProjectID = p.Projects[0]
	}
	if s.RunnerID == "" && (s.Kind == "runner" || s.Kind == "session") {
		s.RunnerID = p.RunnerID
	}
	if s.ProviderID == "" && (s.Kind == "agent" || s.Kind == "session") {
		s.ProviderID = p.ProviderID
	}
	if s.SessionID == "" && s.Kind == "session" {
		s.SessionID = p.SessionID
	}
	if err := s.Validate(); err != nil {
		return Scope{}, err
	}
	if !p.Allows(s) {
		return Scope{}, ErrForbidden
	}
	return s, nil
}

type Memory struct {
	ID            string            `json:"id"`
	Scope         Scope             `json:"scope"`
	TopicKey      string            `json:"topic_key,omitempty"`
	Type          string            `json:"type"`
	Title         string            `json:"title"`
	Summary       string            `json:"summary"`
	Content       string            `json:"content,omitempty"`
	Tags          []string          `json:"tags,omitempty"`
	Applicability map[string]string `json:"applicability,omitempty"`
	Status        string            `json:"status"`
	Confidence    float64           `json:"confidence"`
	Importance    float64           `json:"importance"`
	Version       int64             `json:"version"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
	ValidFrom     *time.Time        `json:"valid_from,omitempty"`
	ValidUntil    *time.Time        `json:"valid_until,omitempty"`
	LastUsedAt    *time.Time        `json:"last_used_at,omitempty"`
	RecallCount   int64             `json:"recall_count"`
	SuccessCount  int64             `json:"success_count"`
	FailureCount  int64             `json:"failure_count"`
	Evidence      []Evidence        `json:"evidence,omitempty"`
	Relations     []Relation        `json:"relations,omitempty"`
}

type Evidence struct {
	ID         string    `json:"id,omitempty"`
	MemoryID   string    `json:"memory_id,omitempty"`
	RunnerID   string    `json:"runner_id,omitempty"`
	ProviderID string    `json:"provider_id,omitempty"`
	SessionID  string    `json:"session_id,omitempty"`
	TurnID     string    `json:"turn_id,omitempty"`
	ItemID     string    `json:"item_id,omitempty"`
	Kind       string    `json:"kind"`
	Reference  string    `json:"reference,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	Digest     string    `json:"digest,omitempty"`
	ObservedAt time.Time `json:"observed_at,omitempty"`
	Trust      string    `json:"trust,omitempty"`
}

type Relation struct {
	MemoryID      string `json:"memory_id,omitempty"`
	TargetID      string `json:"target_id"`
	TargetVersion int64  `json:"target_version,omitempty"`
	Kind          string `json:"kind"`
}

type Draft struct {
	Scope          Scope             `json:"scope"`
	TopicKey       string            `json:"topic_key,omitempty"`
	Type           string            `json:"type"`
	Title          string            `json:"title"`
	Summary        string            `json:"summary,omitempty"`
	Content        string            `json:"content"`
	Tags           []string          `json:"tags,omitempty"`
	Applicability  map[string]string `json:"applicability,omitempty"`
	Importance     float64           `json:"importance,omitempty"`
	ValidFrom      *time.Time        `json:"valid_from,omitempty"`
	ValidUntil     *time.Time        `json:"valid_until,omitempty"`
	Evidence       []Evidence        `json:"evidence,omitempty"`
	Relations      []Relation        `json:"relations,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Activate       bool              `json:"activate,omitempty"`
}

type Filter struct {
	Scope         Scope             `json:"scope,omitempty"`
	Status        string            `json:"status,omitempty"`
	Type          string            `json:"type,omitempty"`
	Limit         int               `json:"limit,omitempty"`
	Offset        int               `json:"offset,omitempty"`
	Applicability map[string]string `json:"applicability,omitempty"`
}

type Update struct {
	Version       int64              `json:"version"`
	Title         *string            `json:"title,omitempty"`
	Summary       *string            `json:"summary,omitempty"`
	Content       *string            `json:"content,omitempty"`
	Status        *string            `json:"status,omitempty"`
	Tags          *[]string          `json:"tags,omitempty"`
	Applicability *map[string]string `json:"applicability,omitempty"`
	Importance    *float64           `json:"importance,omitempty"`
	ValidFrom     *time.Time         `json:"valid_from,omitempty"`
	ValidUntil    *time.Time         `json:"valid_until,omitempty"`
	Reason        string             `json:"reason"`
	Evidence      []Evidence         `json:"evidence,omitempty"`
	Relations     []Relation         `json:"relations,omitempty"`
}

type Review struct {
	Version       int64  `json:"version"`
	Decision      string `json:"decision"`
	Reason        string `json:"reason"`
	TargetID      string `json:"target_id,omitempty"`
	TargetVersion int64  `json:"target_version,omitempty"`
	TargetScope   *Scope `json:"target_scope,omitempty"`
}

type Feedback struct {
	MemoryID       string            `json:"memory_id"`
	Version        int64             `json:"version,omitempty"`
	Outcome        string            `json:"outcome"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Evidence       Evidence          `json:"evidence"`
	Applicability  map[string]string `json:"applicability,omitempty"`
}

type Revision struct {
	Version   int64     `json:"version"`
	Snapshot  Memory    `json:"snapshot"`
	Reason    string    `json:"reason"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

type Project struct {
	ID        string    `json:"id,omitempty"`
	UserID    string    `json:"user_id,omitempty"`
	Name      string    `json:"name"`
	Status    string    `json:"status,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

type Binding struct {
	ID         string `json:"id,omitempty"`
	ProjectID  string `json:"project_id"`
	UserID     string `json:"user_id,omitempty"`
	RunnerID   string `json:"runner_id"`
	ProviderID string `json:"provider_id,omitempty"`
	CWD        string `json:"cwd"`
	Confirmed  bool   `json:"confirmed"`
}

type Directory struct {
	ID        string              `json:"id"`
	RunnerID  string              `json:"runner_id"`
	CWD       string              `json:"cwd"`
	ProjectID string              `json:"project_id"`
	Enabled   bool                `json:"enabled"`
	Providers []DirectoryProvider `json:"providers"`
}

type DirectoryProvider struct {
	ProviderID string `json:"provider_id"`
	ProjectID  string `json:"project_id"`
}

type DirectoryDiscovery struct {
	RunnerID   string `json:"runner_id"`
	ProviderID string `json:"provider_id"`
	CWD        string `json:"cwd"`
}

type DirectoryPreference struct {
	Enabled *bool `json:"enabled"`
}

type Audit struct {
	ID        int64     `json:"id"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	ObjectID  string    `json:"object_id"`
	Result    string    `json:"result"`
	CreatedAt time.Time `json:"created_at"`
}

func ValidType(kind string) bool {
	return slices.Contains([]string{"episodic", "semantic", "preference", "decision", "lesson", "procedural", "reflection"}, kind)
}

func ValidStatus(status string) bool {
	return slices.Contains([]string{Candidate, Active, Stale, Superseded, Archived, Rejected}, status)
}
