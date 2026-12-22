//go:build !darwin

package services

import "time"

// HealAppleUnits has nothing to do off macOS, where Apple's runtime does not exist.
func HealAppleUnits(time.Time) []string { return nil }
