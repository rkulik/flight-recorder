package journal

import "regexp"

const hidden = "[hidden]"

type secretFormat struct {
	pattern     *regexp.Regexp
	replacement string
}

// A name like DB_PASSWORD or client_secret, however it is written.
const namePattern = `[\w.-]*(?:passw(?:or)?d|passphrase|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credentials?)[\w.-]*`

// The order matters: whole formats come before the general "name = value".
var secretFormats = []secretFormat{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), hidden},
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[\w+/=.~-]{8,}`), "${1} " + hidden},
	{regexp.MustCompile(`(\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/:@]*:)[^\s/@]+@`), "${1}" + hidden + "@"},
	{regexp.MustCompile(`\beyJ[\w-]+\.[\w-]+(?:\.[\w-]*)?`), hidden},
	{regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|xox[a-z]-|sk-|sk_live_|rk_live_|AIza)[\w-]{16,}`), hidden},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), hidden},
	{regexp.MustCompile(`(?i)(--?` + namePattern + `\s+)[^\s-]\S*`), "${1}" + hidden},
	{regexp.MustCompile(`(?i)(` + namePattern + `\\?["']?\s*[=:]\s*)(?:\\"[^"\\]*\\"|"(?:[^"\\]|\\.)*"|'[^']*'|[^\s,;&"']+)`), "${1}" + hidden},
}

func hideSecrets(text string) string {
	for _, format := range secretFormats {
		text = format.pattern.ReplaceAllString(text, format.replacement)
	}

	return text
}
