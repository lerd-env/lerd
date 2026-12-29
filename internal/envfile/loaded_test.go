package envfile

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
B=${A}x
SELF=${SELF}${SELF}
`
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"APP_NAME": "Shop #1", "BARE": "local", "HASH": "a#b", "ONLY_COMMENT": "",
		"TITLE": "Shop #1 admin", "LITERAL": "${APP_NAME}", "UNKNOWN": "${NOWHERE}",
		"ESCAPED": `a "b"`, "EXPORTED": "yes", "TWICE": "last", "KEY": "line1\nline2", "A": "${B}",
		"B": "${B}x", "SELF": "${SELF}${SELF}",
	}
	if got := LoadedValues(path); !reflect.DeepEqual(got, want) {
		t.Errorf("LoadedValues() =\n%q\nwant\n%q", got, want)
	}
	if got := LoadedValues(path + ".missing"); len(got) != 0 {
		t.Errorf("missing file: got %q, want none", got)
	}
}

func TestLoadedValuesLaterFileSeesTheEarlier(t *testing.T) {
	dir := t.TempDir()
	base, local := filepath.Join(dir, ".env"), filepath.Join(dir, ".env.local")
	for path, body := range map[string]string{base: "NAME=shop\nMODE=a\n", local: "MODE=b\nTITLE=${NAME}-${MODE}\n"} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{"NAME": "shop", "MODE": "b", "TITLE": "shop-b"}
	if got := LoadedValues(base, local); !reflect.DeepEqual(got, want) {
		t.Errorf("LoadedValues() = %q, want %q", got, want)
	}
}

// Each line repeats the one above twenty times, 20^10 bytes if nothing stops it.
func TestLoadedValuesCapsGrowth(t *testing.T) {
	src := "V0=x\n"
	for i := 1; i <= 10; i++ {
		prev, name := string(rune('0'+i-1)), string(rune('0'+i))
		if i == 10 {
			name = "10"
		}
		src += "V" + name + "=" + strings.Repeat("${V"+prev+"}", 20) + "\n"
	}
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	for k, v := range LoadedValues(path) {
		if len(v) > maxLoadedValue {
			t.Errorf("%s grew to %d bytes, cap is %d", k, len(v), maxLoadedValue)
		}
	}
}
