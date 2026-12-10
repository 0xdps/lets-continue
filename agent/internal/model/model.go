package model

import "time"

const (
	SourceCursor = "cursor"
	SourceVSCode = "vscode"
	SourceImport = "import"

	StatusCapturing = "capturing"
	StatusIdle      = "idle"   // no recent activity, not ended
	StatusPaused    = "paused" // the editor or machine stopped unexpectedly
	StatusFinalized = "finalized"

	ActorUser      = "user"
	ActorAssistant = "assistant"
	ActorTool      = "tool"
	ActorSystem    = "system"

	KindPrompt      = "prompt"
	KindResponse    = "response"
	KindToolUse     = "tool_use"
	KindToolResult  = "tool_result"
	KindThought     = "thought"
	KindSessionNote = "session_note"
	KindTranscript  = "transcript"

	SignalNone         = ""
	SignalStart        = "start"
	SignalPause        = "pause"
	SignalFinalize     = "finalize"
	SignalAmbiguousEnd = "ambiguous_end"

	UploadEligible     = "eligible"
	UploadLocalOnly    = "local_only"
	UploadBlocked      = "blocked_secret"
	UploadNotCandidate = "local_capture"
)

// Capability records which parts of a conversation this adapter actually delivered.
type Capability struct {
	User       bool `json:"user"`
	Assistant  bool `json:"assistant"`
	Tools      bool `json:"tools"`
	Transcript bool `json:"transcript"`
	Thoughts   bool `json:"thoughts"`
}

func (c Capability) Merge(other Capability) Capability {
	c.User = c.User || other.User
	c.Assistant = c.Assistant || other.Assistant
	c.Tools = c.Tools || other.Tools
	c.Transcript = c.Transcript || other.Transcript
	c.Thoughts = c.Thoughts || other.Thoughts
	return c
}

// Event is one normalized conversation record ready for the local store.
type Event struct {
	SessionID  string
	SourceIDE  string
	Actor      string
	Kind       string
	Text       string
	OccurredAt time.Time
	Workspace  string
	// Roots are every workspace root the editor reported, for the exclude and local-only rules.
	// Workspace is the first. Local only: never stored or synced.
	Roots        []string `json:"-"`
	Signal       string
	GenerationID string
	Metadata     map[string]any
	Capability   Capability
}

// Session is the local lifecycle row for one IDE conversation.
type Session struct {
	ID               string
	SourceIDE        string
	ProjectID        string
	OriginDeviceID   string
	ProjectName      string
	Title            string
	Workspace        string
	Status           string
	StartedAt        time.Time
	LastEventAt      time.Time
	FinalizedAt      *time.Time
	CompletionReason string
	Capability       Capability
	EventCount       int
}

// Hit is one local search result.
type Hit struct {
	SessionID string
	EventID   string
	SourceIDE string
	Title     string
	Actor     string
	Kind      string
	Excerpt   string
	Occurred  time.Time
}
