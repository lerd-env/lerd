package envfile

import (
	"os"
	"regexp"
	"strings"
)

// refRE matches the ${NAME} references dotenv expands inside a value.
var refRE = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// maxRefDepth ends the expansion of values that name each other.
const maxRefDepth = 5

// LoadedValues is the file at path as a dotenv library loads it: comments cut,
// references expanded and the last duplicate winning, where ReadValues hands
// back the text as written. Empty when the file is missing.
func LoadedValues(path string) map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	literal := map[string]bool{}
	for _, b := range dotenvBlocks(string(data)) {
		if b.key == "" {
			continue
		}
		_, raw, _ := strings.Cut(b.text, "=")
		key := strings.TrimSpace(b.key)
		out[key], literal[key] = loadedValue(strings.TrimSpace(raw))
	}
	expanded := make(map[string]string, len(out))
	for k, v := range out {
		if !literal[k] {
			v = expandRefs(v, out)
		}
		expanded[k] = v
	}
	return expanded
}

// loadedValue unquotes one right-hand side. A '#' starts a comment only outside
// quotes, and a single-quoted value is literal, its references included.
func loadedValue(raw string) (value string, literal bool) {
	if raw != "" && (raw[0] == '"' || raw[0] == '\'') {
		if end := closingQuote(raw); end > 0 {
			body := raw[1:end]
			if raw[0] == '\'' {
				return body, true
			}
			return strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n").Replace(body), false
		}
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && (i == 0 || raw[i-1] == ' ' || raw[i-1] == '\t') {
			return strings.TrimSpace(raw[:i]), false
		}
	}
	return raw, false
}

// closingQuote is the index of the quote ending the one raw starts with, or 0.
func closingQuote(raw string) int {
	for i := 1; i < len(raw); i++ {
		if raw[i] == '\\' && raw[0] == '"' {
			i++
		} else if raw[i] == raw[0] {
			return i
		}
	}
	return 0
}

// expandRefs resolves references against the file, leaving unknown ones as is.
func expandRefs(v string, file map[string]string) string {
	for i := 0; i < maxRefDepth && refRE.MatchString(v); i++ {
		v = refRE.ReplaceAllStringFunc(v, func(ref string) string {
			if val, ok := file[ref[2:len(ref)-1]]; ok {
				return val
			}
			return ref
		})
	}
	return v
}
