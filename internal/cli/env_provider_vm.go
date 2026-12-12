package cli

import (
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// The VM-side scripts for macOS, kept free of build tags so they are tested on
// every platform. Site names reach them only after validProvidedEnvSite.

func providedEnvSSHArgs(machine, script string) []string {
	return []string{"machine", "ssh", machine, script}
}

func providedEnvMkdirScript() string {
	return "sudo sh -c 'umask 077; mkdir -p " + podman.ProvidedEnvVMDir + "'"
}

// providedEnvWriteScript writes stdin to a temp file and renames it into place,
// so PHP never reads a half-written file.
func providedEnvWriteScript(siteName string) string {
	dir := podman.ProvidedEnvVMDir
	tmp := dir + "/.provided-" + siteName
	return "sudo sh -c 'umask 077; mkdir -p " + dir + " && cat > " + tmp + " && mv " + tmp + " " + dir + "/" + siteName + ".env'"
}

func providedEnvRemoveScript(siteName string) string {
	return "sudo rm -f " + podman.ProvidedEnvVMDir + "/" + siteName + ".env"
}

// providedEnvListScript prints the dir's files, nothing when it is missing.
func providedEnvListScript() string {
	return "sudo ls " + podman.ProvidedEnvVMDir + " 2>/dev/null || true"
}

// providedEnvDropInstancesScript removes the site's instance files in the VM
// other than keep. The names are validated keys, safe as shell words.
func providedEnvDropInstancesScript(siteName string, keep []string) string {
	kept := ""
	for _, k := range keep {
		kept += k + ".env|"
	}
	return "sudo sh -c 'cd " + podman.ProvidedEnvVMDir + " 2>/dev/null || exit 0; for f in " +
		config.ProvidedEnvKey(siteName, "*", "") + ".env; do case \"$f\" in " + kept + "\"\") ;; *) rm -f -- \"$f\" ;; esac; done'"
}

// hasStaleInstanceEnv reports whether files holds an instance file of the site
// that keep does not name.
func hasStaleInstanceEnv(files []string, siteName string, keep []string) bool {
	prefix := config.ProvidedEnvKey(siteName, "", "")
	for _, f := range files {
		key, ok := strings.CutSuffix(f, ".env")
		if ok && strings.HasPrefix(key, prefix) && !slices.Contains(keep, key) {
			return true
		}
	}
	return false
}
