package cli

import (
	"reflect"
	"testing"
)

// The Podman VM is only offered for removal while it holds nothing but lerd's.
func TestNotLerdsNamesForeignContainersAndVolumes(t *testing.T) {
	got := notLerds([]string{"lerd-mysql", "my-app"}, []string{"lerd-ssh-agent", "pgdata"})
	want := []string{"container my-app", "volume pgdata"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("notLerds = %v, want %v", got, want)
	}
	if got := notLerds([]string{"lerd-redis"}, []string{"lerd-ssh-agent"}); len(got) != 0 {
		t.Errorf("only lerd's: got %v", got)
	}
}
