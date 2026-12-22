package watcher

import (
	"time"

	"github.com/geodro/lerd/internal/services"
)

// appleHealInterval is how often a died Apple service is looked for: Apple has
// no restart policy, so this stands in for podman's --restart=always.
const appleHealInterval = 30 * time.Second

func runAppleHeal() {
	for now := range time.Tick(appleHealInterval) {
		for _, unit := range services.HealAppleUnits(now) {
			logger.Warn("restarted an Apple service that had stopped", "unit", unit)
		}
	}
}
