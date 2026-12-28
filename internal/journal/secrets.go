package journal

import (
	"regexp"
)

const (
	hidden = "[hidden]"

	// The end of a private key may be missing, which must not hide the rest of the log.
	longestKey = 200

	// A name like DB_PASSWORD, client_secret or SMTP_PASS, however it is written, and what separates it from its value.
	namePattern = `(?:[\w.-]*(?:passw(?:or)?d|passphrase|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credentials?)[\w.-]*` +
		`|\b(?:[\w.-]*[_.-])?pass(?:[_.-][\w.-]*)?)`
	separatorPattern = `\\?["']?\s*(?:=>|:=|==|[=:])\s*`

	// A quoted value ends with its quote. Everything else ends at the next space, and a quote without an end at the end of the line.
	valuePattern = `(?:\\"[^"\\]*\\"|"(?:[^"\\]|\\.)*"|'[^']*'|\\?["'][^\n]*|\S+)`
)

type secretFormat struct {
	pattern     *regexp.Regexp
	replacement string
}

// The order matters: whole formats come before the general "name = value".
var secretFormats = []secretFormat{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), hidden},
	{regexp.MustCompile(`(?i)(\b(?:proxy-)?authorization` + separatorPattern + `)[^\n]+`), "${1}" + hidden},
	{regexp.MustCompile(`(?i)([\w-]*cookie` + separatorPattern + `)[^\n]+`), "${1}" + hidden},
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[\w+/=.~-]{8,}`), "${1} " + hidden},
	{regexp.MustCompile(`(\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/:@]*:)\S+@`), "${1}" + hidden + "@"},
	{regexp.MustCompile(`\beyJ[\w-]+\.[\w-]+(?:\.[\w-]*)?`), hidden},
	{regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|xox[a-z]-|sk-|sk_live_|rk_live_|AIza)[\w-]{16,}`), hidden},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), hidden},
	{regexp.MustCompile(`(?i)(--?` + namePattern + `\s+)[^\s-]\S*`), "${1}" + hidden},
	{regexp.MustCompile(`(?i)(` + namePattern + separatorPattern + `)` + valuePattern), "${1}" + hidden},
}

var (
	keyBegin    = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	keyEnd      = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY-----`)
	keyLine     = regexp.MustCompile(`^\s*[A-Za-z0-9+/]{60,}={0,2}\s*$`)
	lastKeyLine = regexp.MustCompile(`^\s*[A-Za-z0-9+/]+={0,2}\s*$`)
	checksum    = regexp.MustCompile(`^\s*[0-9a-fA-F]+\s*$`)
)

// hider remembers private keys, because the log has every line a service prints as an entry of its own.
type hider struct {
	keyLinesLeft map[string]int
	followsKey   map[string]bool
}

func newHider() *hider {
	return &hider{keyLinesLeft: map[string]int{}, followsKey: map[string]bool{}}
}

func (h *hider) hide(service string, text string) string {
	if h.keyLinesLeft[service] > 0 {
		h.keyLinesLeft[service]--
		if end := keyEnd.FindStringIndex(text); end != nil {
			h.keyLinesLeft[service] = 0

			return hidden + h.hide(service, text[end[1]:])
		}

		return hidden
	}
	// The period may begin in the middle of a key.
	if isKeyLine := keyLine.MatchString(text) && !checksum.MatchString(text); isKeyLine {
		h.followsKey[service] = true

		return hidden
	}
	if h.followsKey[service] {
		h.followsKey[service] = false
		if lastKeyLine.MatchString(text) {
			return hidden
		}
	}
	if begins := keyBegin.FindAllStringIndex(text, -1); begins != nil && !keyEnd.MatchString(text[begins[len(begins)-1][1]:]) {
		h.keyLinesLeft[service] = longestKey
	}

	return hideFormats(text)
}

func hideFormats(text string) string {
	for _, format := range secretFormats {
		text = format.pattern.ReplaceAllString(text, format.replacement)
	}

	return text
}
