package contract

import (
	"regexp"
	"strconv"
	"strings"
)

// unstableHostPortPattern matches a port after a loopback or explicit URL
// host, so different attempt ports share one semantic identity.
var unstableHostPortPattern = regexp.MustCompile(`(?i)(https?://[^\s/:]+|localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]):[0-9]{1,5}`)

// volatileEnvPattern matches values of environment variables that name a
// runtime endpoint or ephemeral secret/port.
var volatileEnvPattern = regexp.MustCompile(`(?i)\b([a-z_][a-z0-9_]*(?:port|host|addr|url|token|nonce|temp|tmp)[a-z0-9_]*)=[^\s]+`)

// NormalizeVolatileText folds superficial endpoint variation (loopback or
// explicit host ports, volatile endpoint environment values, whitespace) into
// one deterministic shape. It preserves the URL path and command structure so
// distinct subjects remain distinct.
func NormalizeVolatileText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 2048 {
		text = text[:2048]
	}
	text = unstableHostPortPattern.ReplaceAllString(text, "${1}:<port>")
	text = volatileEnvPattern.ReplaceAllString(text, "${1}=<value>")
	return text
}

// NormalizeCommandStrategy folds superficial command variation (whitespace,
// loopback ports, explicit port flags, standalone server ports, volatile
// endpoint environment values) into one deterministic shape. It is the shared
// equivalence vocabulary for trajectory strategies and verification replay:
// a server restarted on another port is the same approach, not a new one.
func NormalizeCommandStrategy(command string) string {
	text := NormalizeVolatileText(command)
	tokens := strings.Fields(text)
	for i, token := range tokens {
		clean := strings.Trim(token, `"';,`)
		if replacement, ok := explicitPortFlag(token); ok {
			tokens[i] = replacement
			continue
		}
		if isStandalonePort(clean) {
			tokens[i] = strings.Replace(token, clean, "<port>", 1)
			continue
		}
		if i > 0 && isPortFlag(strings.ToLower(tokens[i-1])) && isPortNumber(clean) {
			tokens[i] = strings.Replace(token, clean, "<port>", 1)
		}
	}
	return strings.Join(tokens, " ")
}

func explicitPortFlag(token string) (string, bool) {
	index := strings.IndexByte(token, '=')
	if index <= 0 {
		return "", false
	}
	flag := strings.ToLower(token[:index])
	if !isPortFlag(flag) {
		return "", false
	}
	value := strings.Trim(token[index+1:], `"';,`)
	if !isPortNumber(value) {
		return "", false
	}
	return token[:index] + "=<port>", true
}

func isPortFlag(flag string) bool {
	switch strings.TrimSpace(strings.ToLower(flag)) {
	case "--port", "-p", "--listen", "--listen-port", "-l", "--address", "--host":
		return true
	}
	return false
}

func isPortNumber(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 5 {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	number, err := strconv.Atoi(value)
	return err == nil && number >= 1 && number <= 65535
}

func isStandalonePort(value string) bool {
	if value == "" || len(value) < 4 || len(value) > 5 {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	number, err := strconv.Atoi(value)
	return err == nil && number >= 1024 && number <= 65535
}
