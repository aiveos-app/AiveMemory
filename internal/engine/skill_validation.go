package engine

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aiveos-app/aivememory/internal/memory"
	"gopkg.in/yaml.v3"
)

var (
	skillNamePattern = regexp.MustCompile("^[a-z0-9]+(?:-[a-z0-9]+)*$")
	skillPathPattern = regexp.MustCompile("^[a-zA-Z0-9._-]+$")
	gitRefPattern    = regexp.MustCompile("^[a-zA-Z0-9._/-]{1,160}$")
	linkPattern      = regexp.MustCompile("\\]\\(\\s*<?([^\\s)>]+)>?|(?m)^\\s*\\[[^\\]\\n]+\\]:\\s*<?([^\\s>]+)>?")
	windowsDevice    = regexp.MustCompile("(?i)^(?:con|nul|prn|aux|com[1-9]|lpt[1-9])(?:\\.|$)")
)

func nameValid(name string) bool {
	return len(name) > 0 && len(name) <= 64 && skillNamePattern.MatchString(name)
}

func descriptionValid(description string) bool {
	return strings.TrimSpace(description) != "" && utf8.RuneCountInString(description) <= 1024 &&
		reusableText(description, 4096) && !strings.ContainsAny(description, "\r\n")
}

func validSkillPath(name string) bool {
	if len(name) > 200 || path.Clean(name) != name {
		return false
	}
	if !strings.Contains(name, "/") {
		return name == "SKILL.md" || name == "LICENSE" ||
			(strings.HasPrefix(name, "LICENSE.") && skillPathPattern.MatchString(name) && !strings.HasSuffix(name, "."))
	}
	segments := strings.Split(name, "/")
	if len(segments) > 8 {
		return false
	}
	switch segments[0] {
	case "references", "scripts", "tests", "assets":
	default:
		return false
	}
	for _, item := range segments {
		if !skillPathPattern.MatchString(item) || item == "." || item == ".." || windowsDevice.MatchString(item) ||
			strings.HasSuffix(item, ".") || strings.HasPrefix(item, ".") {
			return false
		}
	}
	return true
}

func validateSkillFiles(name, description string, files map[string]string, permitScripts bool) error {
	if len(files) < 1 || len(files) > 40 {
		return fmt.Errorf("%w: skill file count exceeds limit", memory.ErrInvalid)
	}
	total := 0
	folded := make(map[string]bool)
	for filename, contents := range files {
		if !validSkillPath(filename) || folded[strings.ToLower(filename)] || !reusableText(contents, 64*1024) {
			return fmt.Errorf("%w: invalid or sensitive skill file", memory.ErrInvalid)
		}
		folded[strings.ToLower(filename)] = true
		if strings.HasPrefix(filename, "scripts/") && !permitScripts {
			return memory.ErrForbidden
		}
		total += len(filename) + len(contents)
	}
	if total > 256*1024 {
		return fmt.Errorf("%w: skill package exceeds limit", memory.ErrInvalid)
	}
	for filename := range files {
		for dir := path.Dir(filename); dir != "."; dir = path.Dir(dir) {
			if folded[strings.ToLower(dir)] {
				return fmt.Errorf("%w: skill contains a file and directory at the same path", memory.ErrInvalid)
			}
		}
	}

	header, body, err := parseSkill(files["SKILL.md"])
	if err != nil {
		return err
	}
	if header["name"] != name || header["description"] != description {
		return fmt.Errorf("%w: skill name or description disagrees with SKILL.md", memory.ErrInvalid)
	}
	for filename, contents := range files {
		if strings.EqualFold(path.Ext(filename), ".md") {
			if filename == "SKILL.md" {
				contents = body
			}
			if err := validateReferences(filename, contents, files); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseSkill(source string) (map[string]string, string, error) {
	source = strings.ReplaceAll(source, "\r\n", "\n")
	header, ok := strings.CutPrefix(source, "---\n")
	if !ok {
		return nil, "", fmt.Errorf("%w: missing SKILL.md frontmatter", memory.ErrInvalid)
	}
	header, body, ok := strings.Cut(header, "\n---\n")
	if !ok || len(header) > 8192 || strings.TrimSpace(body) == "" {
		return nil, "", fmt.Errorf("%w: invalid SKILL.md frontmatter", memory.ErrInvalid)
	}
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(header), &node); err != nil || len(node.Content) != 1 || node.Content[0].Kind != yaml.MappingNode {
		return nil, "", fmt.Errorf("%w: frontmatter must be a YAML mapping", memory.ErrInvalid)
	}
	fields := make(map[string]string)
	items := node.Content[0].Content
	for i := 0; i < len(items); i += 2 {
		key, value := items[i], items[i+1]
		if key.Kind != yaml.ScalarNode {
			return nil, "", memory.ErrInvalid
		}
		if _, exists := fields[key.Value]; exists {
			return nil, "", memory.ErrInvalid
		}
		switch key.Value {
		case "name", "description", "license", "compatibility":
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || value.Anchor != "" || strings.TrimSpace(value.Value) == "" {
				return nil, "", memory.ErrInvalid
			}
			if key.Value == "compatibility" && utf8.RuneCountInString(value.Value) > 500 {
				return nil, "", memory.ErrInvalid
			}
			fields[key.Value] = value.Value
		case "metadata":
			if value.Kind != yaml.MappingNode || value.Anchor != "" {
				return nil, "", memory.ErrInvalid
			}
			keys := make(map[string]bool)
			for i := 0; i < len(value.Content); i += 2 {
				name, entry := value.Content[i], value.Content[i+1]
				if name.Kind != yaml.ScalarNode || entry.Kind != yaml.ScalarNode || name.Tag != "!!str" || entry.Tag != "!!str" || keys[name.Value] {
					return nil, "", memory.ErrInvalid
				}
				keys[name.Value] = true
			}
			fields[key.Value] = ""
		case "allowed-tools":
			return nil, "", fmt.Errorf("%w: skill metadata cannot preapprove tools", memory.ErrInvalid)
		default:
			return nil, "", fmt.Errorf("%w: unsupported skill frontmatter field", memory.ErrInvalid)
		}
	}
	return fields, body, nil
}

func validateReferences(filename, contents string, files map[string]string) error {
	for _, match := range linkPattern.FindAllStringSubmatch(contents, -1) {
		target := match[1]
		if target == "" {
			target = match[2]
		}
		parsed, err := url.Parse(target)
		if err != nil {
			return fmt.Errorf("%w: invalid skill resource reference", memory.ErrInvalid)
		}
		if parsed.Scheme == "http" || parsed.Scheme == "https" || (parsed.Path == "" && parsed.Fragment != "") {
			continue
		}
		if parsed.Scheme != "" || parsed.Host != "" || strings.HasPrefix(parsed.Path, "/") || strings.ContainsRune(parsed.Path, '\\') {
			return fmt.Errorf("%w: invalid skill resource path", memory.ErrInvalid)
		}
		resolved := path.Join(path.Dir(filename), parsed.Path)
		if !validSkillPath(resolved) {
			return fmt.Errorf("%w: skill resource escapes package", memory.ErrInvalid)
		}
		if _, ok := files[resolved]; !ok {
			return fmt.Errorf("%w: referenced skill resource is missing", memory.ErrInvalid)
		}
	}
	return nil
}

func topicSlug(topic string) string {
	var slug strings.Builder
	for _, field := range strings.FieldsFunc(strings.ToLower(topic), func(r rune) bool {
		return r > unicode.MaxASCII || !(unicode.IsDigit(r) || unicode.IsLower(r))
	}) {
		if slug.Len()+len(field) >= 60 {
			break
		}
		if slug.Len() > 0 {
			slug.WriteByte('-')
		}
		slug.WriteString(field)
	}
	return slug.String()
}
