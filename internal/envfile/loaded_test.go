package envfile

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadedValues(t *testing.T) {
	const src = `# COMMENTED=1
APP_NAME="Shop #1"
BARE=local # default
HASH=a#b
ONLY_COMMENT= # nothing
TITLE="${APP_NAME} admin" # shown
LITERAL='${APP_NAME}'
UNKNOWN=${NOWHERE}
ESCAPED="a \"b\""
export EXPORTED=yes
TWICE=first
TWICE=last
KEY="line1
line2"
A=${B}
`
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"APP_NAME": "Shop #1", "BARE": "local", "HASH": "a#b", "ONLY_COMMENT": "",
		"TITLE": "Shop #1 admin", "LITERAL": "${APP_NAME}", "UNKNOWN": "${NOWHERE}",
		"ESCAPED": `a "b"`, "EXPORTED": "yes", "TWICE": "last", "KEY": "line1\nline2", "A": "${B}",
	}
	if got := LoadedValues(path); !reflect.DeepEqual(got, want) {
		t.Errorf("LoadedValues() =\n%q\nwant\n%q", got, want)
	}
	if got := LoadedValues(path + ".missing"); len(got) != 0 {
		t.Errorf("missing file: got %q, want none", got)
	}
}
