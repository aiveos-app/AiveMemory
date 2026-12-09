// Package claudecode connects opt-in Claude Code project hooks to AiveMemory.
package claudecode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

const (
	promptEvent = "UserPromptSubmit"
	stopEvent   = "Stop"
	maxFile     = 1 << 20
)

type commandHook struct {
	Type      string   `json:"type"`
	Command   string   `json:"command"`
	Args      []string `json:"args"`
	Timeout   int      `json:"timeout"`
	OnFailure string   `json:"onFailure"`
}

// Configure updates our hooks in Claude Code's project-local settings file.
// The caller supplies credentials separately from the command arguments.
func Configure(workspace, executable string, arguments []string, remove bool) (string, error) {
	dir := filepath.Join(workspace, ".claude")
	path := filepath.Join(dir, "settings.local.json")
	if err := checkSettingsDir(dir); err != nil {
		return path, err
	}
	current, err := loadSettings(path)
	if err != nil {
		return path, err
	}
	if current == nil && remove {
		return path, nil
	}
	settings := map[string]json.RawMessage{}
	if current != nil {
		if err := json.Unmarshal(current, &settings); err != nil || settings == nil {
			return path, fmt.Errorf("Claude Code settings must be a JSON object")
		}
	}
	groups := map[string]json.RawMessage{}
	if raw := settings["hooks"]; raw != nil {
		if err := json.Unmarshal(raw, &groups); err != nil || groups == nil {
			return path, fmt.Errorf("Claude Code hooks must be a JSON object")
		}
	}
	args := append([]string{"hook", "claude-code"}, arguments...)
	changed := !remove
	for _, event := range []string{promptEvent, stopEvent} {
		entries, removed, err := keepOtherHooks(groups[event])
		if err != nil {
			return path, fmt.Errorf("invalid %s hooks: %w", event, err)
		}
		if remove && !removed {
			continue
		}
		changed = true
		if !remove {
			entry, err := json.Marshal(struct {
				Hooks []commandHook `json:"hooks"`
			}{Hooks: []commandHook{{
				Type: "command", Command: executable,
				Args: args, Timeout: 2, OnFailure: "continue",
			}}})
			if err != nil {
				return path, err
			}
			entries = append(entries, entry)
		}
		if len(entries) == 0 {
			delete(groups, event)
		} else if groups[event], err = json.Marshal(entries); err != nil {
			return path, err
		}
	}
	if !changed {
		return path, nil
	}
	if len(groups) == 0 {
		delete(settings, "hooks")
	} else if settings["hooks"], err = json.Marshal(groups); err != nil {
		return path, err
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return path, err
	}
	data = append(data, '\n')
	if bytes.Equal(data, current) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return path, err
	}
	return path, writeAtomic(path, data, current)
}

func checkSettingsDir(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("Claude Code settings directory must be a local directory")
	}
	return nil
}

func loadSettings(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Claude Code settings must be a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFile {
		return nil, fmt.Errorf("Claude Code settings exceed the size limit")
	}
	return data, nil
}

func keepOtherHooks(raw json.RawMessage) ([]json.RawMessage, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	var groups []json.RawMessage
	if err := json.Unmarshal(raw, &groups); err != nil || groups == nil {
		return nil, false, fmt.Errorf("expected a hook array")
	}
	out := make([]json.RawMessage, 0, len(groups))
	removed := false
	for _, rawGroup := range groups {
		var group map[string]json.RawMessage
		if err := json.Unmarshal(rawGroup, &group); err != nil || group == nil {
			return nil, false, fmt.Errorf("expected a hook group")
		}
		var hooks []json.RawMessage
		if err := json.Unmarshal(group["hooks"], &hooks); err != nil || hooks == nil {
			return nil, false, fmt.Errorf("expected a hook list")
		}
		originalLen := len(hooks)
		filtered := slices.DeleteFunc(hooks, func(rawHook json.RawMessage) bool {
			var hook commandHook
			return json.Unmarshal(rawHook, &hook) == nil && hook.Type == "command" &&
				len(hook.Args) >= 2 && hook.Args[0] == "hook" && hook.Args[1] == "claude-code" &&
				slices.Contains(hook.Args, "--aivemem-managed")
		})
		if len(filtered) == originalLen {
			out = append(out, rawGroup)
			continue
		}
		removed = true
		if len(filtered) == 0 {
			continue
		}
		var err error
		if group["hooks"], err = json.Marshal(filtered); err != nil {
			return nil, false, err
		}
		entry, err := json.Marshal(group)
		if err != nil {
			return nil, false, err
		}
		out = append(out, entry)
	}
	return out, removed, nil
}

func writeAtomic(path string, data, previous []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".aivemem-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	current, err := loadSettings(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, previous) || (current == nil) != (previous == nil) {
		return fmt.Errorf("settings changed during update, retry the command")
	}
	return os.Rename(tmp.Name(), path)
}
