package cli

import (
	"net"
	"os"
	"regexp"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// listenAddrFromCommand reads the address lerd told the server to bind from
// the port and host it injected into the command. Empty unless lerd set both:
// a server choosing its own address could bind narrower than lerd would.
func listenAddrFromCommand(command, portKey, hostKey string) string {
	port, host := envAssignment(command, portKey), envAssignment(command, hostKey)
	if port == "" || host == "" || strings.Trim(port, "0123456789") != "" {
		return ""
	}
	return net.JoinHostPort(host, port)
}

func envAssignment(command, key string) string {
	m := regexp.MustCompile(`(?:^|\s)` + regexp.QuoteMeta(key) + `=([^\s'"]+)`).FindStringSubmatch(command)
	if m == nil {
		return ""
	}
	return m[1]
}

// listenFile binds addr and returns the listening socket as a file to hand on.
func listenFile(addr string) (*os.File, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	return ln.(*net.TCPListener).File()
}

// listenEnv is the environment handing one socket on fd 3 to the server. No
// LISTEN_PID: the server runs under a shell and often a watcher, and listenfd
// accepts the socket in any descendant only when the pid is unset.
func listenEnv(environ []string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, v := range environ {
		if strings.HasPrefix(v, "LISTEN_PID=") || strings.HasPrefix(v, "LISTEN_FDS=") || strings.HasPrefix(v, "LISTEN_FDNAMES=") {
			continue
		}
		out = append(out, v)
	}
	return append(out, "LISTEN_FDS=1")
}

// execWithListener puts the socket on fd 3, where LISTEN_FDS says it is, and
// becomes the dev command. dup2 clears close-on-exec, so it survives the exec.
func execWithListener(command string, f *os.File) error {
	if err := unix.Dup2(int(f.Fd()), 3); err != nil {
		return err
	}
	return syscall.Exec("/bin/sh", []string{"/bin/sh", "-c", command}, listenEnv(os.Environ()))
}
