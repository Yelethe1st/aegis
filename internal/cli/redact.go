package cli

import "regexp"

// redactions replace text that looks like a credential before a log reaches
// the assistant. They are a best effort for common shapes, not a guarantee:
// an application should not log secrets in the first place. Each keeps the
// surrounding text so the line still makes sense.
var redactions = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), "[REDACTED PRIVATE KEY]"},
	// Credentials in a URL's user information.
	{regexp.MustCompile(`(://)[^/\s:@]+:[^/\s@]+@`), "${1}[REDACTED]@"},
	{regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)[A-Za-z0-9._~+/=-]{8,}`), "${1}${2}[REDACTED]"},
	// JSON Web Tokens.
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]+`), "[REDACTED]"},
	// AWS access key IDs, GitHub and Slack tokens.
	{regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`), "[REDACTED]"},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}\b`), "[REDACTED]"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), "[REDACTED]"},
	// key=value and "key": "value" pairs whose key names a secret.
	{regexp.MustCompile(`(?i)("?\b[\w.-]*(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential)[\w.-]*"?\s*[:=]\s*"?)[^\s"',;&}]+`), "${1}[REDACTED]"},
}

// redact returns s with likely secrets replaced, and how many were.
func redact(s string) (string, int) {
	n := 0
	for _, r := range redactions {
		s = r.re.ReplaceAllStringFunc(s, func(m string) string {
			out := r.re.ReplaceAllString(m, r.with)
			if out != m { // not a value an earlier rule already redacted
				n++
			}
			return out
		})
	}
	return s, n
}
