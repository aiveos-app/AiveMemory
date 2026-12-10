package client

import "time"

// Page selects an offset-based page. Zero values use the server defaults.
type Page struct {
	Limit  int
	Offset int
}

// Scope identifies the owner and visibility of a memory. Requests may omit
// UserID to use the owner of the authenticated credential.
type Scope struct {
	Kind       string `json:"kind,omitempty"`
	UserID     string `json:"user_id,omitempty"`
	ProjectID  string `json:"project_id,omitempty"`
	RunnerID   string `json:"runner_id,omitempty"`
	ProviderID string `json:"provider_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
}

type Profile struct {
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

type ProjectInput struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

type Project struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type CredentialInput struct {
	ProjectID    string   `json:"project_id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities,omitzero"`
}

type Credential struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"project_id"`
	Name         string    `json:"name"`
	Capabilities []string  `json:"capabilities"`
	CreatedAt    time.Time `json:"created_at"`
}

// IssuedCredential includes the bearer token returned at issuance. Save it
// securely for the integration that owns this credential.
type IssuedCredential struct {
	Credential
	Token string `json:"token"`
}

// Evidence describes where a memory or verification came from. The server
// assigns the evidence ID, digest and trust classification.
type Evidence struct {
	ID         string     `json:"id,omitempty"`
	MemoryID   string     `json:"memory_id,omitempty"`
	RunnerID   string     `json:"runner_id,omitempty"`
	ProviderID string     `json:"provider_id,omitempty"`
	SessionID  string     `json:"session_id,omitempty"`
	TurnID     string     `json:"turn_id,omitempty"`
	ItemID     string     `json:"item_id,omitempty"`
	Kind       string     `json:"kind"`
	Reference  string     `json:"reference,omitempty"`
	Summary    string     `json:"summary,omitempty"`
	Digest     string     `json:"digest,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
	Trust      string     `json:"trust,omitempty"`
}

type Relation struct {
	MemoryID      string `json:"memory_id,omitempty"`
	TargetID      string `json:"target_id"`
	TargetVersion int64  `json:"target_version,omitempty"`
	Kind          string `json:"kind"`
}

// Draft is a candidate for review. Reuse IdempotencyKey on retries of the same
// logical write.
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

type MemoryFilter struct {
	Page
	Scope  Scope
	Type   string
	Status string
}

type ReviewInput struct {
	Version       int64  `json:"version"`
	Decision      string `json:"decision"`
	Reason        string `json:"reason"`
	TargetID      string `json:"target_id,omitempty"`
	TargetVersion int64  `json:"target_version,omitempty"`
	TargetScope   *Scope `json:"target_scope,omitempty"`
}

// FeedbackInput uses a fresh source reference for independent verification.
// The server requires verified evidence for success and failure outcomes.
type FeedbackInput struct {
	MemoryID       string            `json:"memory_id"`
	Version        int64             `json:"version,omitempty"`
	Outcome        string            `json:"outcome"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	Evidence       Evidence          `json:"evidence"`
	Applicability  map[string]string `json:"applicability,omitempty"`
}

type SearchQuery struct {
	Query         string            `json:"query"`
	Scope         Scope             `json:"scope,omitempty"`
	Type          string            `json:"type,omitempty"`
	Limit         int               `json:"limit,omitempty"`
	Offset        int               `json:"offset,omitempty"`
	Applicability map[string]string `json:"applicability,omitempty"`
}

type ContextQuery struct {
	Query         string            `json:"query"`
	Scope         Scope             `json:"scope,omitempty"`
	Type          string            `json:"type,omitempty"`
	Limit         int               `json:"limit,omitempty"`
	Applicability map[string]string `json:"applicability,omitempty"`
	TokenBudget   int               `json:"token_budget,omitempty"`
}

type Citation struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Reference string `json:"reference,omitempty"`
}

type Hit struct {
	ID            string            `json:"id"`
	Revision      int64             `json:"revision"`
	Type          string            `json:"type"`
	Title         string            `json:"title"`
	Summary       string            `json:"summary"`
	Scope         Scope             `json:"scope"`
	Confidence    float64           `json:"confidence"`
	Applicability map[string]string `json:"applicability,omitempty"`
	Matches       []string          `json:"matches"`
	Evidence      []Citation        `json:"evidence,omitempty"`
	Conflicts     []string          `json:"conflicts,omitempty"`
}

type SearchResult struct {
	Hits     []Hit    `json:"hits"`
	HasMore  bool     `json:"has_more"`
	Total    int      `json:"total"`
	Degraded []string `json:"degraded"`
}

type ContextResult struct {
	ReferenceOnly   bool     `json:"reference_only"`
	Preferences     []Hit    `json:"preferences"`
	Knowledge       []Hit    `json:"knowledge"`
	Lessons         []Hit    `json:"lessons"`
	Procedures      []Hit    `json:"procedures"`
	EstimatedTokens int      `json:"estimated_tokens"`
	TokenBudget     int      `json:"token_budget"`
	Degraded        []string `json:"degraded"`
}

type LessonQuery struct {
	ProjectID   string `json:"project_id"`
	Query       string `json:"query,omitempty"`
	DirectoryID string `json:"directory_id,omitempty"`
	RunnerID    string `json:"runner_id,omitempty"`
	ProviderID  string `json:"provider_id,omitempty"`
}

type LessonReference struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
}

type LessonResult struct {
	Items []LessonReference `json:"items"`
}

// EventInput is a normalized, bounded event with a source reference. Use a
// scoped event credential and send only the summary needed by the project.
type EventInput struct {
	Scope       Scope             `json:"scope"`
	Key         string            `json:"key,omitempty"`
	ProviderID  string            `json:"provider_id,omitempty"`
	SessionID   string            `json:"session_id,omitempty"`
	TurnID      string            `json:"turn_id"`
	ItemID      string            `json:"item_id"`
	Kind        string            `json:"kind"`
	Title       string            `json:"title"`
	Summary     string            `json:"summary"`
	Reference   string            `json:"reference"`
	ExitCode    *int              `json:"exit_code,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
}

type EventResult struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	JobID     string    `json:"job_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
