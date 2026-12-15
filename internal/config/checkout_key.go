package config

import "strings"

// CheckoutKey names what a share serves, where a branch alone names a worktree:
// "feat", ":eu" for instance eu of the main checkout, or "feat:eu" for eu in
// worktree feat. Git refuses a colon in a branch name, so no branch reads as one.
func CheckoutKey(branch, instance string) string {
	if instance == "" {
		return branch
	}
	return branch + ":" + instance
}

// SplitCheckoutKey is the branch and the instance a CheckoutKey names.
func SplitCheckoutKey(key string) (branch, instance string) {
	branch, instance, _ = strings.Cut(key, ":")
	return branch, instance
}
