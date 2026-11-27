package scan

import "regexp"

// Finding is a secret category. The matched value is never returned.
type Finding struct {
	Category string
}

var rules = []struct {
	category string
	re       *regexp.Regexp
}{
	{"aws_access_key", regexp.MustCompile(`AKIA[0-9A-Z]{16}`)},
	{"github_token", regexp.MustCompile(`ghp_[A-Za-z0-9]{36}`)},
	{"slack_token", regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`)},
	// A header on its own is common in code and docs. A key has a base64 body right after it,
	// possibly with JSON-escaped newlines in between.
	{"private_key", regexp.MustCompile(`-----BEGIN (?:RSA |OPENSSH |EC |DSA |ENCRYPTED )?PRIVATE KEY-----(?:\s|\\n|\\r){0,4}[A-Za-z0-9+/]{40,}`)},
	// The leading boundary keeps ordinary words such as "task-..." or "disk-..." from matching.
	{"openai_key", regexp.MustCompile(`(?:^|[^A-Za-z0-9])sk-(?:(?:proj|svcacct|admin)-[A-Za-z0-9_-]{32,}|[A-Za-z0-9]{32,})`)},
}

// Scan checks text for high-signal secret patterns.
func Scan(text string) []Finding {
	return ScanBytes([]byte(text))
}

// ScanBytes is Scan without copying a large buffer into a string.
func ScanBytes(text []byte) []Finding {
	if len(text) == 0 {
		return nil
	}
	var out []Finding
	for _, rule := range rules {
		if rule.re.Match(text) {
			out = append(out, Finding{Category: rule.category})
		}
	}
	return out
}
