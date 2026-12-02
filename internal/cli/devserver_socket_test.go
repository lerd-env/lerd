package cli

import (
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

func TestListenAddrFromCommand_readsThePortLerdInjected(t *testing.T) {
	cases := []struct{ cmd, port, host, want string }{
		{"env PORT=3000 HOST=169.254.1.2 cargo run", "PORT", "HOST", "169.254.1.2:3000"},
		{"'/home/u/.local/bin/mise' exec node@22 -- env PORT=43100 HOST=0.0.0.0 npm run dev", "PORT", "HOST", "0.0.0.0:43100"},
		{"env SERVER_PORT=8000 SERVER_HOST=10.0.0.1 cargo run -- serve", "SERVER_PORT", "SERVER_HOST", "10.0.0.1:8000"},
		// A server lerd does not tell where to bind chooses for itself, and lerd
		// would bind wider than it might.
		{"env PORT=3000 cargo run", "PORT", "HOST", ""},
		// A key that only ends in PORT is another variable.
		{"env APP_PORT=9 cargo run", "PORT", "HOST", ""},
		{"cargo run", "PORT", "HOST", ""},
	}
	for _, c := range cases {
		if got := listenAddrFromCommand(c.cmd, c.port, c.host); got != c.want {
			t.Errorf("%q: got %q, want %q", c.cmd, got, c.want)
		}
	}
}

func TestListenEnv_handsOverOneSocketToAnyDescendant(t *testing.T) {
	got := listenEnv([]string{"PATH=/bin", "LISTEN_PID=42", "LISTEN_FDS=3", "LISTEN_FDNAMES=a:b:c"})
	joined := strings.Join(got, " ")
	if !strings.Contains(joined, "LISTEN_FDS=1") || !strings.Contains(joined, "PATH=/bin") {
		t.Fatalf("got %v", got)
	}
	// A pid would tie the socket to the shell; the server is a grandchild.
	for _, v := range got {
		if strings.HasPrefix(v, "LISTEN_PID=") || strings.HasPrefix(v, "LISTEN_FDNAMES=") || v == "LISTEN_FDS=3" {
			t.Fatalf("stale %s survived: %v", v, got)
		}
	}
}

// The helper process binds through listenFile and execs a server that only
// accepts on fd 3, the way a listenfd app behind cargo watch does.
func TestExecWithListener_aChildAcceptsOnTheHeldSocket(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperExecWithListener$")
	cmd.Env = append(os.Environ(), "LERD_HELPER_ADDR="+addr, "LISTEN_PID=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	var conn net.Conn
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if conn, err = net.Dial("tcp", addr); err == nil {
			break
		}
	}
	if conn == nil {
		t.Fatalf("nothing listening on %s: %v", addr, err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	got, _ := io.ReadAll(conn)
	if string(got) != "fds=1 pid=-" {
		t.Fatalf("the server saw %q", got)
	}
}

func TestHelperExecWithListener(t *testing.T) {
	addr := os.Getenv("LERD_HELPER_ADDR")
	if addr == "" {
		t.Skip("helper process only")
	}
	f, err := listenFile(addr)
	if err != nil {
		t.Fatal(err)
	}
	server := `python3 -c 'import os,socket; s=socket.socket(fileno=3); c,_=s.accept(); c.send(("fds="+os.environ["LISTEN_FDS"]+" pid="+os.environ.get("LISTEN_PID","-")).encode()); c.close()'`
	t.Fatal(execWithListener(server, f))
}

func TestHoldSocket_onlyForAProjectThatInheritsIt(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(dir+"/.lerd.yaml", []byte("proxy:\n  command: cargo run\n  port: 3000\n"), 0o644)
	site := &config.Site{Name: "rs", Path: dir, HostPort: 3000}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	command := "env PORT=" + port + " HOST=127.0.0.1 cargo run"
	inherits := &config.FrameworkDevServer{Socket: &config.DevServerSocket{Mode: "inherit"}}

	f := holdSocket(site, inherits, dir, command)
	if f == nil {
		t.Fatal("no socket held for a server that inherits one")
	}
	if _, err := net.Dial("tcp", "127.0.0.1:"+port); err != nil {
		t.Fatalf("the held socket does not accept: %v", err)
	}
	// Taken by the held socket now: a second hold reports and steps aside.
	if again := holdSocket(site, inherits, dir, command); again != nil {
		t.Fatal("a port in use was held twice")
	}
	f.Close()

	if got := holdSocket(site, &config.FrameworkDevServer{}, dir, command); got != nil {
		t.Fatal("a server that binds for itself got a socket")
	}
	if got := holdSocket(site, inherits, dir, "cargo run"); got != nil {
		t.Fatal("a command without its port got a socket")
	}
}
