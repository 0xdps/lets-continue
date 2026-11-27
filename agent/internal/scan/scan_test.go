package scan

import (
	"strings"
	"testing"
)

func categories(text string) string {
	var out []string
	for _, f := range Scan(text) {
		out = append(out, f.Category)
	}
	return strings.Join(out, ",")
}

func TestScanFindsRealLookingSecrets(t *testing.T) {
	cases := map[string]string{
		"aws_access_key": "key AKIAABCDEFGHIJKLMNOP here",
		"github_token":   "ghp_" + strings.Repeat("a", 36),
		"slack_token":    "xoxb-1234567890-abcdef",
		"openai_key":     "OPENAI_API_KEY=sk-" + strings.Repeat("a", 48),
		"private_key":    "-----BEGIN RSA PRIVATE KEY-----\n" + strings.Repeat("MIIEowIBAAKCAQEA", 5),
	}
	for want, text := range cases {
		if got := categories(text); got != want {
			t.Errorf("%s: got %q", want, got)
		}
	}
	escaped := `{"text":"-----BEGIN PRIVATE KEY-----\n` + strings.Repeat("MIIEvQIBADANBgkq", 5) + `"}`
	if got := categories(escaped); got != "private_key" {
		t.Errorf("json-escaped private key: got %q", got)
	}
	proj := "sk-proj-" + strings.Repeat("a1_-", 12)
	if got := categories(proj); got != "openai_key" {
		t.Errorf("project key: got %q", got)
	}
}

func TestScanIgnoresLookalikes(t *testing.T) {
	for name, text := range map[string]string{
		"pem header in code":   `const header = "-----BEGIN PRIVATE KEY-----"`,
		"pem header in prose":  "the file starts with -----BEGIN RSA PRIVATE KEY----- and ends with an END line",
		"word ending in sk":    "see task-" + strings.Repeat("a", 40) + " and disk-" + strings.Repeat("b", 40),
		"short sk token":       "sk-learn is a library",
		"hyphenated sk phrase": "sk-this-is-a-long-hyphenated-identifier-name-with-many-words",
		"empty":                "",
	} {
		if got := categories(text); got != "" {
			t.Errorf("%s: unexpected finding %q", name, got)
		}
	}
}

func TestScanBytesMatchesScan(t *testing.T) {
	text := "ghp_" + strings.Repeat("z", 36)
	if len(ScanBytes([]byte(text))) != len(Scan(text)) {
		t.Error("ScanBytes and Scan disagree")
	}
}
