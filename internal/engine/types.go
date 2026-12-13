package engine

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

type Model interface {
	Complete(ctx context.Context, system string, input any, output any) error
}

type Handler func(context.Context, memory.Principal, Job) (any, error)

type Service struct {
	Embedder interface {
		Fingerprint() string
		Dimension() int
	}
	Store                *store.Store
	Model                Model
	Callbacks            map[string]Handler
	Workers              int
	QueueLimit           int
	MaxInputTokens       int
	MaxMemories          int
	LearningEnabled      bool
	SkillGeneration      bool
	MaintenanceInterval  time.Duration
	MaintenancePrincipal memory.Principal
	OnError              func(error)
	AuthorizeLearning    func(memory.Principal, EventInput) bool

	modelOnce sync.Once
	modelGate chan struct{}
}

type Operation struct {
	Tool   string `json:"tool"`
	Action string `json:"action"`
	Status string `json:"status"`
}

type EventInput struct {
	Operation        *Operation        `json:"operation,omitempty"`
	Scope            memory.Scope      `json:"scope"`
	DirectoryID      string            `json:"directory_id,omitempty"`
	Key              string            `json:"key,omitempty"`
	ProviderID       string            `json:"provider_id,omitempty"`
	SessionID        string            `json:"session_id,omitempty"`
	TurnID           string            `json:"turn_id"`
	ItemID           string            `json:"item_id"`
	Kind             string            `json:"kind"`
	Title            string            `json:"title"`
	Summary          string            `json:"summary"`
	Reference        string            `json:"reference"`
	ExitCode         *int              `json:"exit_code,omitempty"`
	ExactTestCommand string            `json:"exact_test_command,omitempty"`
	Environment      map[string]string `json:"environment,omitempty"`
	OccurredAt       *time.Time        `json:"occurred_at,omitempty"`
	Historical       bool              `json:"historical,omitempty"`
	LessonReferences []LessonReference `json:"lesson_references,omitempty"`
}

type LessonReference struct {
	MemoryID string `json:"memory_id"`
	Version  int64  `json:"version"`
}

type Event struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	JobID     string    `json:"job_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type JobInput struct {
	Scope  memory.Scope    `json:"scope"`
	Type   string          `json:"type"`
	Key    string          `json:"key,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

type Job struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Status    string          `json:"status"`
	Scope     memory.Scope    `json:"scope"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	Attempt   int             `json:"attempt"`
	NextRunAt time.Time       `json:"next_run_at"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	actor     memory.Principal
	lease     string
	eventID   string
}

type SkillInput struct {
	Scope       memory.Scope      `json:"scope"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	ExistingID  string            `json:"existing_id,omitempty"`
	GitRef      string            `json:"git_ref,omitempty"`
	MemoryIDs   []string          `json:"memory_ids"`
	Files       map[string]string `json:"files,omitempty"`
}

type Skill struct {
	ID               string       `json:"id"`
	Scope            memory.Scope `json:"scope"`
	Name             string       `json:"name"`
	PublishedVersion int          `json:"published_version"`
	LatestVersion    int          `json:"latest_version"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`
}

type SkillSource struct {
	MemoryID string `json:"memory_id"`
	Version  int64  `json:"version"`
}

type SkillVersion struct {
	SkillID      string            `json:"skill_id"`
	Version      int               `json:"version"`
	Status       string            `json:"status"`
	Digest       string            `json:"digest"`
	Files        map[string]string `json:"files"`
	Sources      []SkillSource     `json:"sources"`
	GitRef       string            `json:"git_ref,omitempty"`
	CreatedBy    string            `json:"created_by"`
	CreatedAt    time.Time         `json:"created_at"`
	ReviewedBy   string            `json:"reviewed_by,omitempty"`
	ReviewedAt   *time.Time        `json:"reviewed_at,omitempty"`
	ReviewReason string            `json:"review_reason,omitempty"`
	Evaluations  []Evaluation      `json:"evaluations,omitempty"`
	BaseVersion  int               `json:"base_version,omitempty"`
	Changes      []SkillChange     `json:"changes,omitempty"`
}

type SkillChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type EvaluationInput struct {
	Key         string `json:"key,omitempty"`
	Digest      string `json:"digest"`
	Reference   string `json:"reference"`
	Environment string `json:"environment"`
	Passed      bool   `json:"passed"`
}

type Evaluation struct {
	ID          string    `json:"id"`
	Evaluator   string    `json:"evaluator"`
	Reference   string    `json:"reference"`
	Environment string    `json:"environment"`
	Passed      bool      `json:"passed"`
	CreatedAt   time.Time `json:"created_at"`
}

type SkillReview struct {
	Decision string `json:"decision"`
	Digest   string `json:"digest"`
	Reason   string `json:"reason"`
}

type SkillRelease struct {
	Version int    `json:"version"`
	Digest  string `json:"digest"`
}
