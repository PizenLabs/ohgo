package contract

import "strings"

// DelegationCommand reports whether a shell command launches a delegated ohgo
// engineering agent through its run or exec entrypoint. It inspects command
// segments at shell boundaries, skipping quoted text, so diagnostic commands
// that merely echo or grep the words "ohgo run" are not classified as
// delegation. Help and version probes are not delegation.
func DelegationCommand(command string) bool {
	if hasBackgroundOperator(command) {
		return false
	}
	for _, segment := range shellCommandSegments(command) {
		if isDelegationInvocation(segment) {
			return true
		}
	}
	return false
}

// shellCommandSegments splits a shell command on unquoted control operators
// without trying to interpret expansions. Quoted strings stay inside one
// segment, so a task argument that mentions "ohgo run" is not a command.
func shellCommandSegments(command string) []string {
	var segments []string
	var quote byte
	start := 0
	for i := 0; i < len(command); i++ {
		c := command[i]
		if quote != 0 {
			if quote == '"' && c == '\\' && i+1 < len(command) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '\n', ';', '|', '&', '(', ')', '{', '}':
			if segment := strings.TrimSpace(command[start:i]); segment != "" {
				segments = append(segments, segment)
			}
			if (c == '|' || c == '&') && i+1 < len(command) && command[i+1] == c {
				i++
			}
			start = i + 1
		}
	}
	if tail := strings.TrimSpace(command[start:]); tail != "" {
		segments = append(segments, tail)
	}
	return segments
}

// isDelegationInvocation reports whether one shell segment invokes an ohgo
// run/exec command, after optional environment assignments and simple env or
// timeout wrappers.
func isDelegationInvocation(segment string) bool {
	fields := strings.Fields(segment)
	if len(fields) < 2 {
		return false
	}
	index := 0
	for index < len(fields) {
		field := fields[index]
		if isEnvAssignment(field) {
			index++
			continue
		}
		switch field {
		case "env":
			index++
			for index < len(fields) && (isEnvAssignment(fields[index]) || strings.HasPrefix(fields[index], "-")) {
				index++
			}
			continue
		case "timeout":
			index++
			for index < len(fields) && strings.HasPrefix(fields[index], "-") {
				index++
			}
			if index < len(fields) {
				index++
			}
			continue
		}
		break
	}
	if index+1 >= len(fields) {
		return false
	}
	binary := strings.ToLower(fields[index])
	if slash := strings.LastIndexByte(binary, '/'); slash >= 0 {
		binary = binary[slash+1:]
	}
	if binary != "ohgo" && !strings.HasPrefix(binary, "ohgo-") &&
		!strings.HasPrefix(binary, "ohgo_") && !strings.HasPrefix(binary, "ohgo.") {
		return false
	}
	entry := strings.ToLower(fields[index+1])
	if entry != "run" && entry != "exec" {
		return false
	}
	rest := strings.ToLower(strings.TrimSpace(strings.Join(fields[index+2:], " ")))
	if strings.HasPrefix(rest, "--help") || strings.HasPrefix(rest, "-h") ||
		strings.HasPrefix(rest, "help") || strings.HasPrefix(rest, "--version") {
		return false
	}
	return true
}

func isEnvAssignment(field string) bool {
	key, _, found := strings.Cut(field, "=")
	if !found || key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' ||
			(i > 0 && c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return true
}

// hasBackgroundOperator reports a single unquoted shell & that detaches a
// process. `&&` is sequencing, not backgrounding.
func hasBackgroundOperator(command string) bool {
	var quote byte
	for i := 0; i < len(command); i++ {
		c := command[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(command) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '&':
			if i+1 < len(command) && command[i+1] == '&' {
				i++
				continue
			}
			if i > 0 && command[i-1] == '>' {
				continue
			}
			return true
		}
	}
	return false
}
