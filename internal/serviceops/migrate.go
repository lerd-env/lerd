package serviceops

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// migratorFn drives a one-shot version migration for a single service family.
// Implementations dump current data, swap the data dir aside, switch image,
// restart, and restore the dump. Backups land in config.BackupsDir().
type migratorFn func(name, targetImage string, emit func(PhaseEvent)) error

// migrators is restricted to families with stable text-format dumps that load
// cleanly across versions (mysqldump / pg_dumpall). Engines whose dumps are
// version-specific binary blobs need manual upgrades.
var migrators = map[string]migratorFn{
	"mysql":    migrateMysql,
	"mariadb":  migrateMysql,
	"postgres": migratePostgres,
}

// dumpRestoreTimeout caps any single in-container dump or restore exec so a
// wedged container can't block the migrate forever.
const dumpRestoreTimeout = 30 * time.Minute

// SupportsMigration reports whether a registered family migrator exists for
// the named service.
func SupportsMigration(name string) bool {
	_, ok := migrators[familyOf(name)]
	return ok
}

// MigrateService runs a per-family dump/restore migration so the service can
// move across data-incompatible SQL versions (e.g. mysql 8.0 → 9.0). Errors
// when no handler is registered for the service family.
func MigrateService(name, targetImage string, emit func(PhaseEvent)) error {
	if externalServiceFor(name) != nil {
		return fmt.Errorf("%s is an external server, so upgrading it is up to whatever runs it", name)
	}
	unlock := lockService(name)
	defer unlock()

	fam := familyOf(name)
	fn, ok := migrators[fam]
	if !ok {
		return fmt.Errorf("no migration handler for %s (family=%q) — dump and restore manually following the service's docs", name, fam)
	}
	if targetImage == "" {
		return fmt.Errorf("targetImage is required")
	}
	if err := os.MkdirAll(config.BackupsDir(), 0700); err != nil {
		return fmt.Errorf("creating backups dir: %w", err)
	}
	if err := startEngineForDump(name, fam, emit); err != nil {
		return err
	}
	return fn(name, targetImage, emit)
}

// migrateProbe returns the in-container command that answers once the family's
// engine is accepting connections.
func migrateProbe(family string) string {
	switch family {
	case "mysql", "mariadb":
		return mysqlMigrateProbeCommand()
	case "postgres":
		return pgMigrateProbeCommand()
	}
	return ""
}

// startEngineForDump brings the engine up before a dump. A service that no site
// uses is auto-stopped, and the dump execs into its container, so dumping one in
// that state failed on "no such container" before anything had run. Families
// with no dump-time probe of their own wait on the generic readiness check.
func startEngineForDump(name, family string, emit func(PhaseEvent)) error {
	unit := "lerd-" + name
	if status, _ := podman.UnitStatus(unit); status == "active" {
		return nil
	}
	emit(PhaseEvent{Phase: "waiting_ready", Unit: unit, Message: "starting the engine to dump from"})
	if err := podman.StartUnit(unit); err != nil {
		return fmt.Errorf("starting %s to dump from: %w", unit, err)
	}
	probe := migrateProbe(family)
	if probe == "" {
		return podman.WaitReady(name, 90*time.Second)
	}
	return waitContainerReady(unit, probe, snapshotEnv(family), 90*time.Second)
}

// familyOf returns the service family for a default preset or installed
// custom service.
func familyOf(name string) string {
	if config.IsDefaultPreset(name) {
		if p, err := config.LoadPreset(name); err == nil {
			return p.Family
		}
	}
	return config.FamilyOfName(name)
}

// presetForService returns the bundled preset a service was installed from, or
// nil when it has none or cannot be resolved. A nil result makes the migrate
// target fall back to literal-tag substitution on the current image.
func presetForService(name string) *config.Preset {
	if config.IsDefaultPreset(name) {
		p, _ := config.LoadPreset(name)
		return p
	}
	svc, err := config.LoadCustomService(name)
	if err != nil || svc.Preset == "" {
		return nil
	}
	p, _ := config.LoadPreset(svc.Preset)
	return p
}

// ResolveMigrateTarget maps a migrate version argument to a target image. A
// bare preset version ("18") resolves to that version's full preset image; an
// unknown argument is substituted as a literal tag onto the current image.
func ResolveMigrateTarget(name, currentImage, version string) (string, error) {
	version = strings.TrimSpace(version)
	if version == "" {
		return "", fmt.Errorf("a target version is required")
	}
	return migrateTargetImage(presetForService(name), currentImage, version)
}

// migrateTargetImage is the pure resolution behind ResolveMigrateTarget, split
// out so the rules can be tested without an installed service on disk.
func migrateTargetImage(p *config.Preset, currentImage, version string) (string, error) {
	if p != nil && len(p.Versions) > 0 {
		if svc, err := p.Resolve(version); err == nil {
			p.ApplyPlatformOverride(svc, runtime.GOOS)
			return svc.Image, nil
		}
	}
	if currentImage == "" {
		return "", fmt.Errorf("no preset version %q and no current image to derive a tag from", version)
	}
	if at := strings.LastIndex(currentImage, ":"); at > 0 {
		return currentImage[:at] + ":" + version, nil
	}
	return currentImage + ":" + version, nil
}

func timestamped() string { return time.Now().UTC().Format("20060102-150405") }

// serviceCmd runs shellCmd where a service's clients live: in its container, or
// on this machine for an external server, which has none.
func serviceCmd(ctx context.Context, container string, stdin bool, envPairs []string, shellCmd string) *exec.Cmd {
	if svc := externalServiceFor(strings.TrimPrefix(container, "lerd-")); svc != nil {
		return ExternalShell(ctx, svc, shellCmd)
	}
	args := []string{"exec"}
	if stdin {
		args = append(args, "-i")
	}
	for _, kv := range envPairs {
		args = append(args, "--env", kv)
	}
	return podman.UnitCmdContext(ctx, container, append(args, container, "sh", "-c", shellCmd)...)
}

// containerExec runs shellCmd inside a running container with a hard timeout.
// envPairs are passed via the exec env (not argv) so secrets don't leak into
// /proc/<pid>/cmdline. Captured output includes stderr.
func containerExec(container, shellCmd string, envPairs []string, stdin *os.File, timeout time.Duration) ([]byte, error) {
	if svc, ok := strings.CutPrefix(container, "lerd-"); ok {
		if err := wakeForData(svc); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := serviceCmd(ctx, container, true, envPairs, shellCmd)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	return cmd.CombinedOutput()
}

// dumpToHost streams the output of a container command into a host file with
// 0600 permissions. envPairs go through podman exec --env so secrets stay out
// of argv.
func dumpToHost(container, shellCmd string, envPairs []string, hostPath string, timeout time.Duration) error {
	out, err := os.OpenFile(hostPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("creating dump file %s: %w", hostPath, err)
	}
	defer out.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := serviceCmd(ctx, container, false, envPairs, shellCmd)
	if err := runStreaming(cmd, out); err != nil {
		return fmt.Errorf("dump command failed: %w", err)
	}
	return nil
}

// runStreaming runs cmd with stdout written to out and stderr captured for
// error context. CombinedOutput refuses to run once Stdout is set, so the dump
// path has to wire the two streams explicitly instead.
func runStreaming(cmd *exec.Cmd, out *os.File) error {
	var stderr bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w\n%s", err, stderr.String())
	}
	return nil
}

// restoreFromHost streams a host file into a container command's stdin. The
// expected complaints are the ones the load's declared import says it always
// makes, which the report then leaves out of its error count.
func restoreFromHost(container, shellCmd string, envPairs []string, hostPath string, timeout time.Duration, expected []string) (ImportReport, error) {
	in, err := os.Open(hostPath)
	if err != nil {
		return ImportReport{}, fmt.Errorf("opening dump file %s: %w", hostPath, err)
	}
	defer in.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := serviceCmd(ctx, container, true, envPairs, shellCmd)
	cmd.Stdin = in
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ImportReport{}, fmt.Errorf("restore command failed: %w\n%s", err, string(out))
	}
	return parseImportOutput(string(out), expected), nil
}

// swapDataDirAside moves the current data dir to a timestamped backup name so
// the new container starts empty. Returns the backup path on success; empty
// string with no error means there was no data dir to swap.
func swapDataDirAside(svcName string) (string, error) {
	src := config.DataSubDir(svcName)
	if _, err := os.Stat(src); err != nil {
		return "", nil
	}
	dst := src + ".pre-migrate-" + timestamped()
	if err := os.Rename(src, dst); err != nil {
		return "", fmt.Errorf("moving data dir aside: %w", err)
	}
	if err := os.MkdirAll(src, 0755); err != nil {
		_ = os.Rename(dst, src)
		return "", fmt.Errorf("creating fresh data dir: %w", err)
	}
	return dst, nil
}

// restoreDataDirFromBackup undoes swapDataDirAside, used when migration fails
// before the new image is committed. Errors are bubbled — silent failure here
// would leave the data destroyed without operator awareness.
func restoreDataDirFromBackup(svcName, backupPath string) error {
	if backupPath == "" {
		return nil
	}
	src := config.DataSubDir(svcName)
	if err := os.RemoveAll(src); err != nil {
		return fmt.Errorf("clearing fresh data dir: %w", err)
	}
	if err := os.Rename(backupPath, src); err != nil {
		return fmt.Errorf("restoring data dir from %s: %w", backupPath, err)
	}
	return nil
}

// switchToTargetImage persists the new image, regenerates the quadlet, and
// restarts the unit.
func switchToTargetImage(name, targetImage string, emit func(PhaseEvent)) error {
	emit(PhaseEvent{Phase: "writing_quadlet", Image: targetImage})
	if err := persistImageChoice(name, targetImage, "migrate"); err != nil {
		return err
	}
	unit := "lerd-" + name
	emit(PhaseEvent{Phase: "restarting_unit", Unit: unit})
	return restartWithRetry(unit)
}

// waitContainerReady polls a service-specific readiness probe until it
// succeeds or timeout elapses.
func waitContainerReady(container, probeCmd string, envPairs []string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := containerExec(container, probeCmd, envPairs, nil, 5*time.Second); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("container %s never became ready within %s", container, timeout)
}

// serviceConfigSnapshot captures a service's pre-migrate config so a failed
// image switch can be fully reverted instead of left half-applied.
type serviceConfigSnapshot struct {
	defaultPreset bool
	entry         config.ServiceConfig
	custom        *config.CustomService
}

// captureServiceConfig snapshots the on-disk service config before a migrate
// mutates it.
func captureServiceConfig(name string) (*serviceConfigSnapshot, error) {
	if config.IsDefaultPreset(name) {
		cfg, err := config.LoadGlobal()
		if err != nil {
			return nil, err
		}
		return &serviceConfigSnapshot{defaultPreset: true, entry: cfg.Services[name]}, nil
	}
	svc, err := config.LoadCustomService(name)
	if err != nil {
		return nil, err
	}
	return &serviceConfigSnapshot{custom: svc}, nil
}

// restoreConfig writes the snapshot back. It skips the quadlet so the config
// revert stays unit-testable; restoreQuadlet regenerates the unit file.
func (s *serviceConfigSnapshot) restoreConfig(name string) error {
	invalidateUpdateAvailability(name)
	if s.defaultPreset {
		cfg, err := config.LoadGlobal()
		if err != nil {
			return err
		}
		cfg.Services[name] = s.entry
		return config.SaveGlobal(cfg)
	}
	if s.custom == nil {
		return nil
	}
	return config.SaveCustomService(s.custom)
}

// restoreQuadlet regenerates the unit file from the restored config.
func (s *serviceConfigSnapshot) restoreQuadlet(name string) error {
	if s.defaultPreset {
		return EnsureDefaultPresetQuadlet(name)
	}
	if s.custom == nil {
		return nil
	}
	return EnsureCustomServiceQuadlet(s.custom)
}

// moveToTargetImage stops the dumped service, sets its old data dir aside and
// brings it up on targetImage, rolling back to the old image and data on any
// failure. Returns where the old data dir now lives.
func moveToTargetImage(unit, name, targetImage string, snapshot *serviceConfigSnapshot, emit func(PhaseEvent)) (string, error) {
	emit(PhaseEvent{Phase: "stopping_unit", Unit: unit})
	if err := podman.StopUnit(unit); err != nil {
		return "", fmt.Errorf("stopping %s: %w", unit, err)
	}

	emit(PhaseEvent{Phase: "swapping_data_dir", Message: "old data preserved alongside the dump"})
	backup, err := swapDataDirAside(name)
	if err != nil {
		return "", abortMigrate(unit, name, "", nil, err)
	}

	discloseImagePull(targetImage, emit)
	if err := podman.PullImageWithProgress(targetImage, func(line string) {
		emit(PhaseEvent{Phase: "pulling_image", Message: line})
	}); err != nil {
		return "", abortMigrate(unit, name, backup, nil, fmt.Errorf("pulling target: %w", err))
	}

	if err := switchToTargetImage(name, targetImage, emit); err != nil {
		return "", abortMigrate(unit, name, backup, snapshot, err)
	}
	return backup, nil
}

// abortMigrate is the shared post-failure recovery: restore the old data dir,
// revert a persisted image switch via the snapshot, and bring the unit back up,
// joining errors so no fix is silent.
func abortMigrate(unit, name, backup string, snapshot *serviceConfigSnapshot, cause error) error {
	parts := []string{cause.Error()}
	if backup != "" {
		if err := restoreDataDirFromBackup(name, backup); err != nil {
			parts = append(parts, "data-dir restore failed: "+err.Error()+" (backup left at "+backup+")")
		}
	}
	if snapshot != nil {
		if err := snapshot.restoreConfig(name); err != nil {
			parts = append(parts, "reverting service config failed: "+err.Error())
		}
		if err := snapshot.restoreQuadlet(name); err != nil {
			parts = append(parts, "reverting quadlet failed: "+err.Error())
		}
	}
	if err := podman.StartUnit(unit); err != nil {
		parts = append(parts, "restarting unit failed: "+err.Error())
	}
	return fmt.Errorf("%s", strings.Join(parts, "; "))
}

// ---- mysql / mariadb -------------------------------------------------------

// mysqldumpFlags is the shell-string form of the family's dump flags, matching
// what the presets declare so a migrate dump carries the same objects.
var mysqldumpFlags = strings.Join(DumpFlags("mysql"), " ")

// The mariadb images ship mariadb/mariadb-dump and no mysql-named binaries, so
// every mysql-family command resolves its tool in the container rather than
// spelling one of the two names.
const (
	mysqlDumpBin   = "$(command -v mysqldump || command -v mariadb-dump)"
	mysqlClientBin = "$(command -v mysql || command -v mariadb)"
)

// The three in-container commands a mysql-family migrate runs. They resolve the
// client binary at runtime because the mariadb images carry only the mariadb
// names, and a literal `mysqldump` aborts the migrate before it dumps anything.
func mysqlMigrateDumpCommand() string {
	return mysqlDumpBin + " -h 127.0.0.1 -uroot --all-databases " + mysqldumpFlags
}

func mysqlMigrateProbeCommand() string {
	return mysqlClientBin + " -h 127.0.0.1 -uroot -e 'SELECT 1' >/dev/null 2>&1"
}

func mysqlMigrateRestoreCommand() string {
	return mysqlClientBin + " --max-allowed-packet=" + config.MySQLImportMaxPacket + " -h 127.0.0.1 -uroot 2>&1"
}

func migrateMysql(name, targetImage string, emit func(PhaseEvent)) error {
	unit := "lerd-" + name
	snapshot, err := captureServiceConfig(name)
	if err != nil {
		return fmt.Errorf("reading service config: %w", err)
	}
	dump := filepath.Join(config.BackupsDir(), name+"-"+timestamped()+".sql")
	rootEnv := []string{"MYSQL_PWD=lerd"}

	emit(PhaseEvent{Phase: "dumping_data", Message: "mysqldump → " + dump})
	if err := dumpToHost(unit, mysqlMigrateDumpCommand(), rootEnv, dump, dumpRestoreTimeout); err != nil {
		return fmt.Errorf("mysqldump: %w", err)
	}

	backup, err := moveToTargetImage(unit, name, targetImage, snapshot, emit)
	if err != nil {
		return err
	}

	emit(PhaseEvent{Phase: "waiting_ready", Unit: unit})
	if err := waitContainerReady(unit, mysqlMigrateProbeCommand(), rootEnv, 90*time.Second); err != nil {
		return fmt.Errorf("%w. Dump preserved at %s; old data dir at %s", err, dump, backup)
	}

	emit(PhaseEvent{Phase: "restoring_data", Message: dump})
	rep, err := restoreFromHost(unit, mysqlMigrateRestoreCommand(), rootEnv, dump, dumpRestoreTimeout, ExpectedImportErrors(name, true))
	if err != nil {
		return fmt.Errorf("restore: %w. Dump preserved at %s; old data dir at %s", err, dump, backup)
	}
	if rep.Errors > 0 {
		emit(PhaseEvent{Phase: "restore_warnings", Message: rep.Summary()})
	}

	if err := recordMigrateBackup(name, backup); err != nil {
		return fmt.Errorf("recording migrate backup: %w. Old data dir kept at %s", err, backup)
	}
	emit(PhaseEvent{Phase: "done", Image: targetImage, Unit: unit, Message: "Migrated. Old data dir kept at " + backup + "; remove when verified."})
	return nil
}

// ---- postgres --------------------------------------------------------------

func pgMigrateProbeCommand() string {
	return "psql -h 127.0.0.1 -U postgres -c 'SELECT 1' >/dev/null 2>&1"
}

func migratePostgres(name, targetImage string, emit func(PhaseEvent)) error {
	unit := "lerd-" + name
	snapshot, err := captureServiceConfig(name)
	if err != nil {
		return fmt.Errorf("reading service config: %w", err)
	}
	dump := filepath.Join(config.BackupsDir(), name+"-"+timestamped()+".sql")
	pgEnv := []string{"PGPASSWORD=lerd"}

	emit(PhaseEvent{Phase: "dumping_data", Message: "pg_dumpall → " + dump})
	dumpCmd := "pg_dumpall -h 127.0.0.1 -U postgres --clean --if-exists"
	if err := dumpToHost(unit, dumpCmd, pgEnv, dump, dumpRestoreTimeout); err != nil {
		return fmt.Errorf("pg_dumpall: %w", err)
	}

	backup, err := moveToTargetImage(unit, name, targetImage, snapshot, emit)
	if err != nil {
		return err
	}

	emit(PhaseEvent{Phase: "waiting_ready", Unit: unit})
	if err := waitContainerReady(unit, pgMigrateProbeCommand(), pgEnv, 90*time.Second); err != nil {
		return fmt.Errorf("%w. Dump preserved at %s; old data dir at %s", err, dump, backup)
	}

	emit(PhaseEvent{Phase: "restoring_data", Message: dump})
	restoreCmd := "psql -h 127.0.0.1 -U postgres -d postgres 2>&1"
	rep, err := restoreFromHost(unit, restoreCmd, pgEnv, dump, dumpRestoreTimeout, ExpectedImportErrors(name, true))
	if err != nil {
		return fmt.Errorf("restore: %w. Dump preserved at %s; old data dir at %s", err, dump, backup)
	}
	if rep.Errors > 0 {
		emit(PhaseEvent{Phase: "restore_warnings", Message: rep.Summary()})
	}

	if err := recordMigrateBackup(name, backup); err != nil {
		return fmt.Errorf("recording migrate backup: %w. Old data dir kept at %s", err, backup)
	}
	emit(PhaseEvent{Phase: "done", Image: targetImage, Unit: unit, Message: "Migrated. Old data dir kept at " + backup + "; remove when verified."})
	return nil
}
