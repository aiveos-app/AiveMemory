package memory

import "regexp"

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----`),
	regexp.MustCompile(`(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|AKIA[A-Z0-9]{16}|sk-(?:proj-)?[A-Za-z0-9_-]{20,})`),
	regexp.MustCompile(`avm_[ap]_[A-Za-z0-9_-]{43}`),
	regexp.MustCompile(`(?i)\b(?:authorization\s*:\s*bearer\s+|(?:api[_-]?key|client[_-]?secret|access[_-]?token|password)\s*[:=]\s*["']?)[A-Za-z0-9._/+=-]{12,}`),
}

func ContainsSecret(value string) bool {
	for _, pattern := range secretPatterns {
		if pattern.MatchString(value) {
			return true
		}
	}
	return false
}
