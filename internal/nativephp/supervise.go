package nativephp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// A native pool runs under lerd-supervisor. This package can't import the
// services package that reaches it (podman imports this one), so the macOS
// service manager sets these at init; they stay nil where there is none.
var (
	// WriteUnitFn writes a runner unit keeping argv running under name,
	// reporting whether it changed.
	WriteUnitFn   func(name string, argv []string) (bool, error)
	StartUnitFn   func(name string) error
	RestartUnitFn func(name string) error
	StopUnitFn    func(name string) error
	ActiveUnitFn  func(name string) bool
)

// runningFn is Running, a var so tests need no pool listening.
var runningFn = Running

// UnitLabel is the unit supervising a version's native FPM.
func UnitLabel(version string) string {
	return "lerd-native-php" + strings.ReplaceAll(version, ".", "")
}

// ConfPath is the generated php-fpm.conf for a version's native listener.
func ConfPath(version string) string {
	return filepath.Join(config.RunDir(), "native", version, "php-fpm.conf")
}

// LogPath is where a version's native FPM writes, the file the supervisor
// appends the pool's output to as well.
func LogPath(version string) string {
	return filepath.Join(logDir(), UnitLabel(version)+".log")
}

// logDir matches where every other lerd job writes, so `lerd logs` and the TUI
// tail find a native FPM the same way they find a container one.
func logDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "lerd")
}

// fpmArgv runs php-fpm in the foreground with its ini scan dir, through env(1)
// so the supervisor needs no environment of its own.
func fpmArgv(binary, conf, scanDir string) []string {
	return []string{"/usr/bin/env", "PHP_INI_SCAN_DIR=" + scanDir, binary, "-y", conf}
}

// Ensure brings a version's native FPM up: config and overrides on disk, the
// pool handed to the supervisor, and the process running. Safe to call
// repeatedly; a pool already serving what is on disk is left alone.
func Ensure(version string) error {
	_, err := ensure(version)
	return err
}

func ensure(version string) (bool, error) {
	binary := FPMBinaryPath(version)
	if err := EnsureInstalled(version, binary); err != nil {
		return false, err
	}
	overridesChanged, err := WriteOverrides(version)
	if err != nil {
		return false, err
	}
	conf := ConfPath(version)
	config.GuardRealWrite(conf)
	if err := os.MkdirAll(filepath.Dir(conf), 0755); err != nil {
		return false, err
	}
	body, err := FPMConfig(version, LogPath(version))
	if err != nil {
		return false, err
	}
	confChanged, err := writeIfChanged(conf, body)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(logDir(), 0755); err != nil {
		return false, err
	}
	return supervise(UnitLabel(version), fpmArgv(binary, conf, IniScanDir(version)), confChanged || overridesChanged, func() bool { return runningFn(version) })
}

// supervise writes the pool's unit and starts it when it is down or serving
// something no longer on disk, reporting whether it did.
func supervise(label string, argv []string, confChanged bool, running func() bool) (bool, error) {
	if WriteUnitFn == nil {
		return false, errors.New("native PHP runs under lerd-supervisor, which only exists on macOS")
	}
	unitChanged, err := WriteUnitFn(label, argv)
	if err != nil {
		return false, err
	}
	if !unitChanged && !confChanged && running() {
		return false, nil
	}
	return true, StartUnitFn(label)
}

// Stop takes a version's native FPM down and removes its unit.
func Stop(version string) error {
	if StopUnitFn == nil {
		return nil
	}
	return StopUnitFn(UnitLabel(version))
}

// Reload restarts a version's native FPM so a changed php.ini reaches the
// processes handling requests. Ensure leaves a pool that is already up alone,
// which is right on start and wrong after an ini edit.
func Reload(version string) error {
	started, err := ensure(version)
	if err != nil {
		return err
	}
	if !started {
		if err := RestartUnitFn(UnitLabel(version)); err != nil {
			return err
		}
	}
	// The supervisor returns once it has spawned the pool, not once php-fpm
	// holds the socket, and nginx meets the gap as a 502 on the next request.
	waitAccepting(func() bool { return Running(version) }, reloadSettleTimeout, time.Sleep)
	return nil
}

// reloadSettleTimeout bounds the wait for a restarted pool to start accepting.
const reloadSettleTimeout = 10 * time.Second

// reloadSettleInterval is how often the pool is probed while settling.
const reloadSettleInterval = 50 * time.Millisecond

// waitAccepting polls until the pool accepts or the budget runs out, reporting
// whether it came up. tick is injected so a test spends no real time.
func waitAccepting(accepting func() bool, budget time.Duration, tick func(time.Duration)) bool {
	for waited := time.Duration(0); ; waited += reloadSettleInterval {
		if accepting() {
			return true
		}
		if waited >= budget {
			return false
		}
		tick(reloadSettleInterval)
	}
}

// writeIfChanged writes body to path when it differs from what is there,
// reporting whether it did. Callers restart on the back of that, so rewriting
// identical content must not look like a change.
func writeIfChanged(path, body string) (bool, error) {
	existing, err := os.ReadFile(path)
	if err == nil && string(existing) == body {
		return false, nil
	}
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		return false, err
	}
	return true, nil
}
