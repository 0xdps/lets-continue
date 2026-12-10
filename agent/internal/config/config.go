package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Config is the per-machine LetsContinue settings file.
type Config struct {
	IncludeThoughts bool `json:"includeThoughts"`
	// CaptureClaudeCode opts in to reading and syncing local Claude Code transcripts.
	CaptureClaudeCode bool `json:"captureClaudeCode,omitempty"`
	// IdleAfterMinutes is how long a chat must be quiet before it is shown as idle.
	IdleAfterMinutes int `json:"idleAfterMinutes"`
	// Sync tuning. SyncIntervalSeconds is how often the background agent syncs while linked.
	// ArtifactQuietSeconds is how long a chat must be unchanged before it is uploaded.
	// MaxArtifactMB skips uploading chats whose archive is larger (0 = no limit).
	SyncIntervalSeconds  int      `json:"syncIntervalSeconds"`
	ArtifactQuietSeconds int      `json:"artifactQuietSeconds"`
	MaxArtifactMB        int      `json:"maxArtifactMB"`
	ToolResultMaxBytes   int      `json:"toolResultMaxBytes"`
	ExcludeGlobs         []string `json:"excludeGlobs"`
	LocalOnlyGlobs       []string `json:"localOnlyGlobs"`
	// ExcludeProjects and LocalOnlyProjects are rules over a project's normalized repository, for
	// example "github.com/acme/*". They follow the project to any machine, unlike the path globs.
	ExcludeProjects   []string `json:"excludeProjects"`
	LocalOnlyProjects []string `json:"localOnlyProjects"`
	// UnknownWorkspaces is what happens to a chat whose folder the rules cannot be checked against:
	// a remote folder (SSH, dev container, WSL), a folder not on this computer, or no folder. With
	// rules of your own, such a chat stays local-only ("local-only", the default) unless this is
	// "sync". Without rules of your own it syncs either way. See internal/policy.
	UnknownWorkspaces string `json:"unknownWorkspaces,omitempty"`
}

// UnknownWorkspacesSync lets chats in folders the rules cannot be checked against sync.
const UnknownWorkspacesSync = "sync"

func Default() Config {
	return Config{
		IncludeThoughts:      false,
		IdleAfterMinutes:     10,
		SyncIntervalSeconds:  30,
		ArtifactQuietSeconds: 60,
		MaxArtifactMB:        512,
		ToolResultMaxBytes:   2048,
		ExcludeGlobs: []string{
			"**/.env",
			"**/.env.*",
			"**/*.pem",
			"**/secrets/**",
			"**/*credentials*",
		},
		LocalOnlyGlobs:    []string{},
		ExcludeProjects:   []string{},
		LocalOnlyProjects: []string{},
	}
}

// Home is the root for the spool, database, and config.
func Home() (string, error) {
	if v := os.Getenv("LC_HOME"); v != "" {
		return v, nil
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".lc"), nil
}

func Paths(home string) (db, incoming, archive, failed, bin string) {
	return filepath.Join(home, "lc.db"),
		filepath.Join(home, "spool", "incoming"),
		filepath.Join(home, "spool", "archive"),
		filepath.Join(home, "spool", "failed"),
		filepath.Join(home, "bin")
}

// ArtifactsDir holds captured native chat payloads, one file per content checksum.
func ArtifactsDir(home string) string { return filepath.Join(home, "artifacts") }

// RestoresDir holds one undo manifest per restore.
func RestoresDir(home string) string { return filepath.Join(home, "restores") }

func Load(home string) (Config, error) {
	cfg := Default()
	path := filepath.Join(home, "config.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, err
	}
	if cfg.SyncIntervalSeconds <= 0 {
		cfg.SyncIntervalSeconds = 30
	}
	if cfg.ArtifactQuietSeconds < 0 {
		cfg.ArtifactQuietSeconds = 60
	}
	if cfg.MaxArtifactMB < 0 {
		cfg.MaxArtifactMB = 512
	}
	if cfg.IdleAfterMinutes <= 0 {
		cfg.IdleAfterMinutes = 10
	}
	if cfg.ToolResultMaxBytes <= 0 {
		cfg.ToolResultMaxBytes = 2048
	}
	return cfg, nil
}

func Save(home string, cfg Config) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(filepath.Join(home, "config.json"), raw, 0o600)
}

func EnsureDirs(home string) error {
	_, incoming, archive, failed, bin := Paths(home)
	for _, dir := range []string{home, incoming, archive, failed, bin, ArtifactsDir(home)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}
