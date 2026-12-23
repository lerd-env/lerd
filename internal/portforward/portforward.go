// Package portforward serves nginx's privileged ports on macOS without pf, which
// turns iCloud Private Relay off (#2634): a launchd job holds the port and runs
// `lerd port-forward` as the user, relaying to nginx's high loopback port.
package portforward

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/geodro/lerd/internal/pfredirect"
)

// PlistDir is a var so tests can point it at a fixture.
var PlistDir = "/Library/LaunchDaemons"

// Target is the loopback port nginx publishes a forwarded port on.
func Target(port int) int { return pfredirect.Target(port) }

// Label is the launchd job holding port.
func Label(port int) string { return fmt.Sprintf("com.lerd.port-forward-%d", port) }

// PlistPath is where the job holding port is defined.
func PlistPath(port int) string { return filepath.Join(PlistDir, Label(port)+".plist") }

// Render returns the job holding port on every interface, so LAN exposure needs
// no root. Wait mode hands the forwarder the listening socket on stdin.
func Render(port int, user, bin string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>port-forward</string>
		<string>--to</string>
		<string>%d</string>
	</array>
	<key>UserName</key>
	<string>%s</string>
	<key>ProcessType</key>
	<string>Interactive</string>
	<key>inetdCompatibility</key>
	<dict>
		<key>Wait</key>
		<true/>
	</dict>
	<key>Sockets</key>
	<dict>
		<key>Listeners</key>
		<dict>
			<key>SockServiceName</key>
			<string>%d</string>
			<key>SockFamily</key>
			<string>IPv4</string>
			<key>SockType</key>
			<string>stream</string>
		</dict>
	</dict>
</dict>
</plist>
`, Label(port), escape(bin), Target(port), escape(user), port)
}

func escape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s)) //nolint:errcheck // writes to a buffer
	return b.String()
}

// Redirected returns nginx's ports a launchd job holds, or the legacy pf
// anchor's until lerd install replaces it, so nginx keeps its loopback publish.
func Redirected() map[int]bool {
	set := map[int]bool{}
	for _, p := range pfredirect.Ports() {
		if _, err := os.Stat(PlistPath(p)); err == nil {
			set[p] = true
		}
	}
	if len(set) > 0 {
		return set
	}
	return pfredirect.Redirected()
}

// Reaches reports whether a loopback connection to port arrives on its Target.
func Reaches(port int) bool { return pfredirect.Reaches(port) }

// Installed reports whether the launchd jobs, not the legacy pf rule, hold
// nginx's ports. They then serve the LAN too, so nginx never publishes wide.
func Installed() bool {
	for _, p := range pfredirect.Ports() {
		if _, err := os.Stat(PlistPath(p)); err == nil {
			return true
		}
	}
	return false
}

// reaches is a var so tests can stand in for launchd.
var reaches = Reaches

// Effective reports whether loopback connections to every redirected port
// arrive on its target.
func Effective() bool {
	for p := range Redirected() {
		if !reaches(p) {
			return false
		}
	}
	return true
}

// Serve relays every connection ln accepts to 127.0.0.1:to, dropping those
// from the LAN unless lanAllowed says it is exposed.
func Serve(ln net.Listener, to int, lanAllowed func() bool) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		if !allowed(c.LocalAddr(), lanAllowed) {
			c.Close()
			continue
		}
		go relay(c, fmt.Sprintf("127.0.0.1:%d", to))
	}
}

// allowed asks lanAllowed per connection, so an unexpose takes effect at once.
func allowed(local net.Addr, lanAllowed func() bool) bool {
	if a, ok := local.(*net.TCPAddr); ok && (a.IP.IsLoopback() || onVMBridgeFn(a.IP)) {
		return true
	}
	return lanAllowed()
}

// onVMBridgeFn reports whether ip is the Mac's end of the vmnet bridge Apple's
// containers reach the host's sites through. Only local VMs sit on it.
var onVMBridgeFn = onVMBridge

// vmnetBridge names the bridges vmnet creates (bridge100 and up); bridge0 is
// Thunderbolt and faces other machines.
var vmnetBridge = regexp.MustCompile(`^bridge1\d\d+$`)

// appleContainerNet is the subnet Apple's container runtime puts its VMs on.
// Internet Sharing also makes bridge1xx interfaces, on other subnets, and those
// face other devices, so only this one is served like loopback.
var appleContainerNet = &net.IPNet{IP: net.IPv4(192, 168, 64, 0), Mask: net.CIDRMask(24, 32)}

func onVMBridge(ip net.IP) bool {
	if !appleContainerNet.Contains(ip) {
		return false
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, iface := range ifaces {
		if !vmnetBridge.MatchString(iface.Name) {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			if n, ok := addr.(*net.IPNet); ok && n.IP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

func relay(c net.Conn, to string) {
	defer c.Close()
	up, err := net.DialTimeout("tcp", to, 5*time.Second)
	if err != nil {
		return
	}
	defer up.Close()
	go func() {
		io.Copy(up, c) //nolint:errcheck
		up.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(c, up) //nolint:errcheck
}
