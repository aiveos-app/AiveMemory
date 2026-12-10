package main

import (
	"bytes"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/pelletier/go-toml/v2"
)

func configureFields(p configPrompts, current config.Config, section string) (map[string]map[string]any, error) {
	if current.Auth.Profiles == nil {
		current.Auth.Profiles = []config.Profile{}
	}
	body, err := toml.Marshal(current)
	if err != nil {
		return nil, err
	}
	var sections map[string]map[string]any
	if err := toml.Unmarshal(body, &sections); err != nil {
		return nil, err
	}
	if section == "" {
		section, err = chooseConfigName(p, sections, "Section")
		if err != nil || section == "" {
			return nil, err
		}
	}
	fields, ok := sections[section]
	if !ok {
		return nil, fmt.Errorf("unknown configuration section %q", section)
	}
	field, err := chooseConfigName(p, fields, "Field")
	if err != nil || field == "" {
		return nil, err
	}
	if currentValue, ok := fields[field].(string); ok {
		value, err := p.field(section+"."+field+` ("" to clear)`, currentValue)
		if err != nil {
			return nil, err
		}
		if value == `""` {
			value = ""
		}
		if value == currentValue {
			return nil, nil
		}
		return map[string]map[string]any{section: {field: value}}, nil
	}
	var encoded bytes.Buffer
	if err := toml.NewEncoder(&encoded).SetTablesInline(true).Encode(map[string]any{"value": fields[field]}); err != nil {
		return nil, err
	}
	currentValue := strings.TrimSpace(strings.TrimPrefix(encoded.String(), "value = "))
	value, err := p.field("TOML value for "+section+"."+field, currentValue)
	if err != nil {
		return nil, err
	}
	var parsed map[string]any
	if err := toml.Unmarshal([]byte("value = "+value), &parsed); err != nil {
		return nil, fmt.Errorf("enter a valid TOML value for %s.%s", section, field)
	}
	updated, ok := parsed["value"]
	if !ok || len(parsed) != 1 {
		return nil, fmt.Errorf("enter one TOML value for %s.%s", section, field)
	}
	if reflect.DeepEqual(updated, fields[field]) {
		return nil, nil
	}
	return map[string]map[string]any{section: {field: updated}}, nil
}

func chooseConfigName[T any](p configPrompts, options map[string]T, label string) (string, error) {
	if _, err := fmt.Fprintln(p.output, strings.Join(slices.Sorted(maps.Keys(options)), ", ")); err != nil {
		return "", err
	}
	name, err := p.line(label + " name (Enter cancels) > ")
	if err != nil || name == "" {
		return "", err
	}
	if _, ok := options[name]; !ok {
		return "", fmt.Errorf("unknown %s %q", strings.ToLower(label), name)
	}
	return name, nil
}
