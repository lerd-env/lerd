package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/envpass"
)

// warnDroppedEnv says on stderr which shell overrides of .env a podman exec
// leaves behind. Without a word, `DB_CONNECTION=sqlite php artisan migrate:fresh`
// drops the .env database.
func warnDroppedEnv(cwd, container string, execArgs []string) {
	if w := droppedEnvWarning(cwd, container, execArgs, os.Environ()); w != "" {
		fmt.Fprintln(os.Stderr, w)
	}
}

// droppedEnvWarning names the variables, never their values, which can be secret.
func droppedEnvWarning(cwd, container string, execArgs, environ []string) string {
	// What follows the container is the user's own command, whose --env is not podman's.
	if i := slices.Index(execArgs, container); i >= 0 {
		execArgs = execArgs[:i]
	}
	names := envpass.Dropped(cwd, environ, execArgs)
	if len(names) == 0 {
		return ""
	}
	list := strings.Join(names, ",")
	return fmt.Sprintf("[WARN] set in your shell but not passed to the container, so .env applies: %s\n"+
		"       To pass it, put %s=%s in front of the command, or list it under env_passthrough in .lerd.yaml",
		strings.Join(names, ", "), envpass.EnvVar, list)
}
