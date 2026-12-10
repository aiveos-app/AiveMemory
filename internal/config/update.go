package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// UpdateFile applies section overrides to an existing TOML configuration.
func UpdateFile(path string, sections map[string]map[string]any) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("configuration must be a regular file: %s", path)
	}
	previous, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	settings := make(map[string]any)
	if err := toml.Unmarshal(previous, &settings); err != nil {
		return err
	}
	for section, changes := range sections {
		if len(changes) == 0 {
			continue
		}
		values, exists := settings[section].(map[string]any)
		if !exists {
			if _, exists := settings[section]; exists {
				return fmt.Errorf("configuration section %s must be a table", section)
			}
			values = make(map[string]any)
			settings[section] = values
		}
		for key, value := range changes {
			values[key] = value
		}
	}
	body, err := toml.Marshal(settings)
	if err != nil {
		return err
	}
	candidate := Defaults()
	if err := toml.NewDecoder(bytes.NewReader(body)).DisallowUnknownFields().Decode(&candidate); err != nil {
		return err
	}
	if err := candidate.Validate(); err != nil {
		return err
	}
	if formatted, ok := patchTables(previous, sections); ok {
		check := Defaults()
		if err := toml.NewDecoder(bytes.NewReader(formatted)).DisallowUnknownFields().Decode(&check); err == nil && reflect.DeepEqual(candidate, check) {
			body = formatted
		}
	}
	if bytes.Equal(body, previous) {
		return nil
	}
	suffix, err := NewToken("")
	if err != nil {
		return err
	}
	temp := filepath.Join(filepath.Dir(target), ".aivemem-config-"+suffix)
	if err := WritePrivateFile(temp, body); err != nil {
		return err
	}
	defer os.Remove(temp)
	if err := preserveConfigMode(temp, info); err != nil {
		return err
	}
	current, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, previous) {
		return fmt.Errorf("configuration changed during update, retry the command")
	}
	return os.Rename(temp, target)
}

type configEdit struct {
	start, end int
	text       []byte
}

// patchTables retains the formatting and comments of ordinary TOML tables.
func patchTables(input []byte, sections map[string]map[string]any) ([]byte, bool) {
	var parser unstable.Parser
	parser.Reset(input)
	insertAt := make(map[string]int)
	changed := make(map[string]map[string]bool)
	var edits []configEdit
	var section string
	for parser.NextExpression() {
		node := parser.Expression()
		switch node.Kind {
		case unstable.Table, unstable.ArrayTable:
			section = ""
			key := simpleKey(node)
			if node.Kind != unstable.Table || key == nil || len(sections[string(key.Data)]) == 0 {
				continue
			}
			section = string(key.Data)
			changed[section] = make(map[string]bool)
			keyEnd := int(key.Raw.Offset + key.Raw.Length)
			lineBreak := bytes.IndexByte(input[keyEnd:], '\n')
			insertAt[section] = len(input)
			if lineBreak != -1 {
				insertAt[section] = keyEnd + lineBreak + 1
			}
		case unstable.KeyValue:
			if section == "" {
				continue
			}
			key := simpleKey(node)
			if key == nil {
				continue
			}
			name := string(key.Data)
			value, ok := sections[section][name]
			if !ok {
				continue
			}
			encoded, err := toml.Marshal(map[string]any{"value": value})
			assignment := strings.TrimSpace(string(encoded))
			if err != nil || !strings.HasPrefix(assignment, "value = ") {
				return nil, false
			}
			raw := node.Value().Raw
			if node.Value().Kind == unstable.Bool {
				raw = parser.Range(node.Value().Data)
			}
			if raw.Length == 0 || node.Value().Kind == unstable.InlineTable {
				return nil, false
			}
			edits = append(edits, configEdit{int(raw.Offset), int(raw.Offset + raw.Length), []byte(strings.TrimPrefix(assignment, "value = "))})
			changed[section][name] = true
		}
	}
	if parser.Error() != nil {
		return nil, false
	}
	missing := make(map[string]map[string]any)
	for section, values := range sections {
		offset, ok := insertAt[section]
		if !ok {
			if len(values) != 0 {
				missing[section] = values
			}
			continue
		}
		additions := make(map[string]any)
		for key, value := range values {
			if !changed[section][key] {
				additions[key] = value
			}
		}
		if len(additions) != 0 {
			encoded, err := toml.Marshal(additions)
			if err != nil {
				return nil, false
			}
			if offset == len(input) && len(input) > 0 && input[offset-1] != '\n' {
				encoded = append([]byte{'\n'}, encoded...)
			}
			edits = append(edits, configEdit{offset, offset, encoded})
		}
	}
	slices.SortFunc(edits, func(a, b configEdit) int { return a.start - b.start })
	var patched bytes.Buffer
	offset := 0
	for _, edit := range edits {
		patched.Write(input[offset:edit.start])
		patched.Write(edit.text)
		offset = edit.end
	}
	patched.Write(input[offset:])
	if len(missing) != 0 {
		encoded, err := toml.Marshal(missing)
		if err != nil {
			return nil, false
		}
		patched.WriteString("\n\n")
		patched.Write(encoded)
	}
	return patched.Bytes(), true
}

func simpleKey(node *unstable.Node) *unstable.Node {
	keys := node.Key()
	if keys.Next() && keys.IsLast() {
		return keys.Node()
	}
	return nil
}
