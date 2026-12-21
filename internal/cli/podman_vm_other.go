//go:build !darwin

package cli

import "errors"

// PodmanVMDiskBytes is 0 off macOS, where podman runs without a VM.
func PodmanVMDiskBytes() int64 { return 0 }

// RemovePodmanVM is macOS-only: there is no Podman Machine elsewhere.
func RemovePodmanVM() error { return errors.New("there is no Podman Machine on this platform") }
