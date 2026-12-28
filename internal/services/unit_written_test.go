package services

import (
	"testing"
	"time"
)

func TestUnitWrittenAt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	const unit = "lerd-app-myapp-myapp-feat"
	if got := UnitWrittenAt(unit); !got.IsZero() {
		t.Errorf("a unit never written is dated %v", got)
	}
	content := "[Service]\nExecStart=/bin/sh -c true\nWorkingDirectory=/tmp\nRestart=always\n"
	if _, err := Mgr.WriteServiceUnitIfChanged(unit, content); err != nil {
		t.Fatal(err)
	}
	if got := UnitWrittenAt(unit); time.Since(got) > time.Minute {
		t.Errorf("a unit just written is dated %v", got)
	}
}
