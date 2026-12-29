package envfile

import (
	"os"
	"regexp"
	"strings"
)

// refRE matches the ${NAME} references dotenv expands inside a value.
var refRE = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// maxLoadedValue caps an expanded value, so entries that repeat each other's
// references cannot grow until the host runs out of memory.
const maxLoadedValue = 64 << 10

// LoadedValues is the files at paths, later over earlier, as a dotenv library
// loads them: comments cut, the last duplicate winning and a reference holding
// what was loaded above it. ReadValues hands back the text as written instead.
func LoadedValues(paths ...string) map[string]string {
	out := map[string]string{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, b := range dotenvBlocks(string(data)) {
			if b.key == "" {
				continue
			}
			_, raw, _ := strings.Cut(b.text, "=")
			value, literal := loadedValue(strings.TrimSpace(raw))
			if !literal {
				value = expandRefs(value, out)
			}
			out[strings.TrimSpace(b.key)] = value
		}
	}
	return out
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

// expandRefs puts loaded values in place of the references in v. An unknown one
// stays as written, and so does the whole of a value that would pass the cap.
func expandRefs(v string, loaded map[string]string) string {
	var out strings.Builder
	last := 0
	for _, m := range refRE.FindAllStringSubmatchIndex(v, -1) {
		val, ok := loaded[v[m[2]:m[3]]]
		if !ok {
			continue
		}
		if out.Len()+m[0]-last+len(val) > maxLoadedValue {
			return v
		}
		out.WriteString(v[last:m[0]])
		out.WriteString(val)
		last = m[1]
	}
	out.WriteString(v[last:])
	return out.String()
}
