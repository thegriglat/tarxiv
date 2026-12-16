package llm

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Modelfile is a parsed Ollama Modelfile in the shape of the /api/create
// request (Ollama ≥ 0.5 no longer accepts a raw "modelfile" field).
type Modelfile struct {
	From       string
	System     string
	Template   string
	License    []string
	Parameters map[string]any
	Messages   []Message
}

// ParseModelfile parses the subset of the Modelfile syntax tarxiv uses:
// FROM, PARAMETER, SYSTEM, TEMPLATE, LICENSE, MESSAGE and # comments.
// Values are bare (to end of line), "quoted" or """multi-line""".
// ADAPTER is rejected: it needs blob uploads.
func ParseModelfile(src string) (Modelfile, error) {
	mf := Modelfile{Parameters: map[string]any{}}
	src = strings.ReplaceAll(src, "\r\n", "\n")
	lineNo := 0
	for rest := src; rest != ""; {
		var line string
		line, rest, _ = strings.Cut(rest, "\n")
		lineNo++
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cmd, arg, _ := strings.Cut(line, " ")
		arg = strings.TrimLeft(arg, " \t")
		// Multi-line """…""" value: may span following lines.
		if strings.HasPrefix(arg, `"""`) {
			body := arg[3:]
			if end := strings.Index(body, `"""`); end >= 0 {
				arg = body[:end]
			} else {
				end := strings.Index(rest, `"""`)
				if end < 0 {
					return mf, fmt.Errorf("modelfile line %d: unterminated \"\"\"", lineNo)
				}
				lineNo += strings.Count(rest[:end], "\n")
				arg = body + "\n" + rest[:end]
				rest = rest[end+3:]
				if i := strings.IndexByte(rest, '\n'); i >= 0 {
					rest = rest[i+1:]
					lineNo++
				} else {
					rest = ""
				}
			}
		} else if len(arg) >= 2 && arg[0] == '"' && arg[len(arg)-1] == '"' && strings.ToUpper(cmd) != "PARAMETER" {
			if uq, err := strconv.Unquote(arg); err == nil {
				arg = uq
			} else {
				arg = arg[1 : len(arg)-1]
			}
		}
		switch strings.ToUpper(cmd) {
		case "FROM":
			mf.From = arg
		case "SYSTEM":
			mf.System = arg
		case "TEMPLATE":
			mf.Template = arg
		case "LICENSE":
			mf.License = append(mf.License, arg)
		case "PARAMETER":
			name, val, ok := strings.Cut(arg, " ")
			if !ok {
				return mf, fmt.Errorf("modelfile line %d: PARAMETER needs a name and a value", lineNo)
			}
			addParameter(mf.Parameters, strings.ToLower(name), strings.TrimSpace(val))
		case "MESSAGE":
			role, content, ok := strings.Cut(arg, " ")
			if !ok {
				return mf, fmt.Errorf("modelfile line %d: MESSAGE needs a role and content", lineNo)
			}
			mf.Messages = append(mf.Messages, Message{Role: strings.ToLower(role), Content: unquote(strings.TrimSpace(content))})
		default:
			return mf, fmt.Errorf("modelfile line %d: unsupported command %q", lineNo, cmd)
		}
	}
	if mf.From == "" {
		return mf, fmt.Errorf("modelfile: missing FROM")
	}
	return mf, nil
}

func addParameter(params map[string]any, name, val string) {
	val = unquote(val)
	if name == "stop" {
		prev, _ := params[name].([]string)
		params[name] = append(prev, val)
		return
	}
	if i, err := strconv.ParseInt(val, 10, 64); err == nil {
		params[name] = i
	} else if f, err := strconv.ParseFloat(val, 64); err == nil {
		params[name] = f
	} else if b, err := strconv.ParseBool(val); err == nil {
		params[name] = b
	} else {
		params[name] = val
	}
}

func unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if uq, err := strconv.Unquote(s); err == nil {
			return uq
		}
		return s[1 : len(s)-1]
	}
	return s
}

// hashMarker prefixes the Modelfile hash in the created model's LICENSE.
const hashMarker = "tarxiv-hash:"

var hashRe = regexp.MustCompile(`tarxiv-hash:\s*([0-9a-f]{8,64})`)

// ModelfileHash identifies Modelfile content: hex sha256 (first 16 bytes)
// over the text with normalised line endings and trailing whitespace.
func ModelfileHash(modelfile string) string {
	norm := strings.ReplaceAll(modelfile, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.Join(lines, "\n"))))
	return hex.EncodeToString(sum[:16])
}

// findHash extracts the tarxiv hash from /api/show text fields; the first
// field containing a marker wins.
func findHash(fields ...string) string {
	for _, f := range fields {
		if m := hashRe.FindStringSubmatch(f); m != nil {
			return m[1]
		}
	}
	return ""
}
