package cli

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"golang.org/x/sys/unix"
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

// The helper binds through listenFile and execs a server that only accepts on
// fd 3, like a listenfd app behind cargo watch. It binds port 0 and reports it:
// a port freed here could be taken by another package before the helper binds.
func TestExecWithListener_aChildAcceptsOnTheHeldSocket(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperExecWithListener$")
	cmd.Env = append(os.Environ(), "LERD_HELPER_SOCKET=1", "LISTEN_PID=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	// The first line that parses as host:port, past any the test runner prints.
	var addr string
	for sc := bufio.NewScanner(stdout); addr == "" && sc.Scan(); {
		if _, _, err := net.SplitHostPort(strings.TrimSpace(sc.Text())); err == nil {
			addr = strings.TrimSpace(sc.Text())
		}
	}
	if addr == "" {
		t.Fatalf("the helper reported no address\n%s", stderr.String())
	}
	conn, err := net.DialTimeout("tcp", strings.TrimSpace(addr), 10*time.Second)
	if err != nil {
		t.Fatalf("nothing listening on %s: %v\n%s", addr, err, stderr.String())
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	got, _ := io.ReadAll(conn)
	if string(got) != "fds=1 pid=-" {
		t.Fatalf("the server saw %q\n%s", got, stderr.String())
	}
}

func TestHelperExecWithListener(t *testing.T) {
	if os.Getenv("LERD_HELPER_SOCKET") == "" {
		t.Skip("helper process only")
	}
	f, err := listenFile("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// A listener over a dup of the socket reads its address; closing it leaves f.
	l, err := net.FileListener(f)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println(l.Addr())
	_ = l.Close()
	server := `python3 -c 'import os,socket; s=socket.socket(fileno=3); c,_=s.accept(); c.send(("fds="+os.environ["LISTEN_FDS"]+" pid="+os.environ.get("LISTEN_PID","-")).encode()); c.close()'`
	t.Fatal(execWithListener(server, f))
}

// fd 3 can be the Go runtime's own kqueue or epoll: writing over it before the
// exec kills the poller. Runs in a helper so the clobber cannot take this binary down.
func TestExecWithListener_leavesFd3OfThisProcessAlone(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperFd3Untouched$")
	cmd.Env = append(os.Environ(), "LERD_HELPER_FD3=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "fd3=untouched") {
		t.Fatalf("err %v\n%s", err, out)
	}
}

func TestHelperFd3Untouched(t *testing.T) {
	if os.Getenv("LERD_HELPER_FD3") == "" {
		t.Skip("helper process only")
	}
	// Whatever holds fd 3, often the runtime's poller, must survive. If nothing
	// does, a pipe takes it: open hands out the lowest free descriptor.
	var before, after unix.Stat_t
	if unix.Fstat(3, &before) != nil {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		if err := unix.Fstat(3, &before); err != nil {
			t.Fatalf("fd 3 still free after opening a pipe: %v", err)
		}
	}
	f, err := listenFile("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sysExec = func(string, []string, []string) error {
		_ = unix.Fstat(3, &after)
		return nil
	}
	if err := execWithListener("true", f); err != nil {
		t.Fatal(err)
	}
	if before.Ino != after.Ino || before.Dev != after.Dev {
		t.Fatal("execWithListener wrote over fd 3")
	}
	fmt.Println("fd3=untouched")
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
