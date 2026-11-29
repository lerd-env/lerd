package serviceops

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// A host nginx cannot resolve lerd-<service> on the podman network, so a service
// domain proxies to the loopback port the container publishes for that port.
func TestApplyServiceDomain_OnHostProxiesToThePublishedPort(t *testing.T) {
	domainTestConfig(t)
	rec := stubDomainSeams(t)
	prev := domainOnHostFn
	t.Cleanup(func() { domainOnHostFn = prev })
	domainOnHostFn = func() bool { return true }

	if _, err := SetServiceDomain("rustfs", "rustfs", 0); err != nil {
		t.Fatalf("SetServiceDomain: %v", err)
	}
	container := serviceDomainPort("rustfs")
	want := ""
	for _, m := range HostPortMappings("rustfs") {
		parts := strings.Split(m, ":")
		if strings.SplitN(parts[len(parts)-1], "/", 2)[0] == fmt.Sprint(container) {
			want = fmt.Sprint("|127.0.0.1|", parts[len(parts)-2], "|")
			break
		}
	}
	if want == "" {
		t.Fatalf("rustfs publishes no host port for %d: %v", container, HostPortMappings("rustfs"))
	}
	last := rec.vhosts[len(rec.vhosts)-1]
	if !strings.Contains(last, want) {
		t.Errorf("vhost = %q, want the loopback port (%q)", last, want)
	}
}

// Every port the unit publishes counts, not only the primary: a moved secondary
// port and an extra port both reach the host nginx at their own loopback port.
func TestServiceUpstream_OnHostFollowsEveryPublishedPort(t *testing.T) {
	domainTestConfig(t)
	prev := domainOnHostFn
	t.Cleanup(func() { domainOnHostFn = prev })
	domainOnHostFn = func() bool { return true }

	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	sc := cfg.Services["mailpit"]
	sc.PublishedPorts = map[int]int{8025: 18026}
	sc.ExtraPorts = []string{"19000:9000"}
	cfg.Services["mailpit"] = sc
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	for container, want := range map[int]int{8025: 18026, 9000: 19000} {
		host, port, err := serviceUpstream("mailpit", container)
		if err != nil || host != "127.0.0.1" || port != want {
			t.Errorf("serviceUpstream(mailpit, %d) = %s:%d, %v; want 127.0.0.1:%d", container, host, port, err, want)
		}
	}
}

// onHostWithDomain puts nginx on the host and gives service a domain on port,
// stubbing the restart a published-port move runs.
func onHostWithDomain(t *testing.T, service string, port int) *domainCalls {
	t.Helper()
	rec := stubDomainSeams(t)
	prevOnHost, prevSync := domainOnHostFn, syncLerdVhostFn
	prevStatus, prevStop, prevStart := portsUnitStatus, portsStopUnit, portsStartUnit
	prevWait, prevRerender, prevAvail := portsWaitReady, portsRerender, portsPortAvailable
	t.Cleanup(func() {
		domainOnHostFn, syncLerdVhostFn = prevOnHost, prevSync
		portsUnitStatus, portsStopUnit, portsStartUnit = prevStatus, prevStop, prevStart
		portsWaitReady, portsRerender, portsPortAvailable = prevWait, prevRerender, prevAvail
	})
	domainOnHostFn = func() bool { return true }
	syncLerdVhostFn = func() (bool, error) { return false, nil }
	portsPortAvailable = func(int) bool { return true }
	portsUnitStatus = func(string) (string, error) { return "active", nil }
	portsStopUnit = func(string) error { return nil }
	portsStartUnit = func(string) error { return nil }
	portsRerender = func(string) error { return nil }
	portsWaitReady = func(string, time.Duration) error { return nil }

	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	sc := cfg.Services[service]
	sc.Domain, sc.DomainPort = service+".test", port
	cfg.Services[service] = sc
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	return rec
}

// The host's nginx reaches a service domain at the published port, so moving
// that port has to move the domain's proxy with it or the domain answers 502.
func TestSetPublishedPortFor_OnHostMovesTheServiceDomain(t *testing.T) {
	domainTestConfig(t)
	fakeQuadletOnDisk(t, "mailpit")
	rec := onHostWithDomain(t, "mailpit", 8025)

	if _, err := SetPublishedPortFor("mailpit", 8025, 18026); err != nil {
		t.Fatalf("SetPublishedPortFor: %v", err)
	}
	if len(rec.vhosts) == 0 || !strings.Contains(rec.vhosts[len(rec.vhosts)-1], "|127.0.0.1|18026|") {
		t.Errorf("vhosts = %v, want the domain moved to 127.0.0.1:18026", rec.vhosts)
	}
}

func TestSetPublishedPort_OnHostMovesTheServiceDomain(t *testing.T) {
	domainTestConfig(t)
	fakeQuadletOnDisk(t, "mailpit")
	rec := onHostWithDomain(t, "mailpit", 1025)

	if _, err := SetPublishedPort("mailpit", 11025); err != nil {
		t.Fatalf("SetPublishedPort: %v", err)
	}
	if len(rec.vhosts) == 0 || !strings.Contains(rec.vhosts[len(rec.vhosts)-1], "|127.0.0.1|11025|") {
		t.Errorf("vhosts = %v, want the domain moved to 127.0.0.1:11025", rec.vhosts)
	}
}

// In its container nginx reaches the service by name, which a port move never changes.
func TestSetPublishedPortFor_InContainerLeavesTheServiceDomain(t *testing.T) {
	domainTestConfig(t)
	fakeQuadletOnDisk(t, "mailpit")
	rec := onHostWithDomain(t, "mailpit", 8025)
	domainOnHostFn = func() bool { return false }

	if _, err := SetPublishedPortFor("mailpit", 8025, 18026); err != nil {
		t.Fatalf("SetPublishedPortFor: %v", err)
	}
	if len(rec.vhosts) != 0 {
		t.Errorf("vhosts = %v, want none rewritten", rec.vhosts)
	}
}

// The port guard moving a service off a busy port is a port move too.
func TestPortGuardShift_OnHostMovesTheServiceDomain(t *testing.T) {
	domainTestConfig(t)
	prevReload, prevStatus := podman.DaemonReloadFn, ensureUnitStatus
	t.Cleanup(func() { podman.DaemonReloadFn, ensureUnitStatus = prevReload, prevStatus })
	podman.DaemonReloadFn = func() error { return nil }
	ensureUnitStatus = func(string) (string, error) { return "inactive", nil }

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot bind a loopback port: %v", err)
	}
	defer ln.Close()
	busy := ln.Addr().(*net.TCPAddr).Port
	svc := &config.CustomService{
		Name:  "mongo-express",
		Image: "docker.io/library/mongo-express:latest",
		Ports: []string{fmt.Sprintf("127.0.0.1:%d:8081", busy)},
	}
	if err := config.SaveCustomService(svc); err != nil {
		t.Fatal(err)
	}
	rec := onHostWithDomain(t, "mongo-express", 8081)

	if err := EnsureCustomServiceQuadlet(svc); err != nil {
		t.Fatalf("EnsureCustomServiceQuadlet: %v", err)
	}
	moved := config.ServicePublishedPort("mongo-express")
	if moved == 0 {
		t.Fatal("expected the guard to shift the busy port")
	}
	if len(rec.vhosts) == 0 || !strings.Contains(rec.vhosts[len(rec.vhosts)-1], fmt.Sprintf("|127.0.0.1|%d|", moved)) {
		t.Errorf("vhosts = %v, want the domain moved to 127.0.0.1:%d", rec.vhosts, moved)
	}
}

// Rolling back a failed ports save moves the port back, and the domain with it.
func TestRestorePublishedPorts_OnHostMovesTheServiceDomain(t *testing.T) {
	domainTestConfig(t)
	fakeQuadletOnDisk(t, "mailpit")
	rec := onHostWithDomain(t, "mailpit", 1025)
	snap, _ := SnapshotPublishedPorts("mailpit")

	if _, err := SetPublishedPort("mailpit", 11025); err != nil {
		t.Fatalf("SetPublishedPort: %v", err)
	}
	if err := RestorePublishedPorts("mailpit", snap); err != nil {
		t.Fatalf("RestorePublishedPorts: %v", err)
	}
	if len(rec.vhosts) == 0 || !strings.Contains(rec.vhosts[len(rec.vhosts)-1], "|127.0.0.1|1025|") {
		t.Errorf("vhosts = %v, want the domain back on 127.0.0.1:1025", rec.vhosts)
	}
}

// A domain on an extra port follows that port's host side when it changes.
func TestSetExtraPorts_OnHostMovesTheServiceDomain(t *testing.T) {
	domainTestConfig(t)
	fakeQuadletOnDisk(t, "mailpit")
	if err := SetExtraPorts("mailpit", []string{"19999:9999"}); err != nil {
		t.Fatalf("SetExtraPorts: %v", err)
	}
	rec := onHostWithDomain(t, "mailpit", 9999)

	if err := SetExtraPorts("mailpit", []string{"29999:9999"}); err != nil {
		t.Fatalf("SetExtraPorts: %v", err)
	}
	if len(rec.vhosts) == 0 || !strings.Contains(rec.vhosts[len(rec.vhosts)-1], "|127.0.0.1|29999|") {
		t.Errorf("vhosts = %v, want the domain moved to 127.0.0.1:29999", rec.vhosts)
	}
}
