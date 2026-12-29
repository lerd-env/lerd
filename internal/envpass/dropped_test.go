package envpass

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDropped(t *testing.T) {
	const env = `# DB_HOST=commented
APP_NAME=Shop
DB_CONNECTION=mysql
QUOTED="two words"
MAIL_FROM_NAME="${APP_NAME}"
APP_ENV=local # default
export EXPORTED=file
PATH=/file/bin
LERD_SITE=file
`
	tests := []struct {
		name     string
		environ  []string
		execArgs []string
		want     []string
	}{
		{"override is reported", []string{"DB_CONNECTION=sqlite"}, nil, []string{"DB_CONNECTION"}},
		{"emptied is reported", []string{"DB_CONNECTION="}, nil, []string{"DB_CONNECTION"}},
		{"sorted", []string{"DB_CONNECTION=sqlite", "APP_NAME=x"}, nil, []string{"APP_NAME", "DB_CONNECTION"}},
		{"export line", []string{"EXPORTED=shell"}, nil, []string{"EXPORTED"}},
		{"same value", []string{"DB_CONNECTION=mysql", "QUOTED=two words"}, nil, nil},
		{"same once expanded", []string{"MAIL_FROM_NAME=Shop"}, nil, nil},
		{"differs once expanded", []string{"MAIL_FROM_NAME=Other"}, nil, []string{"MAIL_FROM_NAME"}},
		{"inline comment", []string{"APP_ENV=local"}, nil, nil},
		{"differs before a comment", []string{"APP_ENV=testing"}, nil, []string{"APP_ENV"}},
		{"not in the file", []string{"DB_HOST=db", "EDITOR=vim"}, nil, nil},
		{"forwarded by name", []string{"DB_CONNECTION=sqlite"}, []string{"exec", "--env", "DB_CONNECTION"}, nil},
		{"set by lerd", []string{"DB_CONNECTION=sqlite"}, []string{"--env", "DB_CONNECTION=pgsql"}, nil},
		{"container's own", []string{"PATH=/bin", "LERD_SITE=x"}, nil, nil},
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Dropped(dir, tt.environ, tt.execArgs); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Dropped() = %v, want %v", got, tt.want)
			}
		})
	}
	if got := Dropped(t.TempDir(), []string{"DB_CONNECTION=sqlite"}, nil); got != nil {
		t.Errorf("without an env file: Dropped() = %v, want none", got)
	}
}

func TestDroppedCircularReferenceEnds(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("A=${B}\nB=${A}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Dropped(dir, []string{"A=1"}, nil); !reflect.DeepEqual(got, []string{"A"}) {
		t.Errorf("Dropped() = %v, want [A]", got)
	}
}
