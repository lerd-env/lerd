package cli

import (
	"fmt"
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

// execWithListener becomes the dev command with the socket on fd 3, where
// LISTEN_FDS says it is. The shell moves it there: fd 3 here can be the Go
// runtime's poller, and writing over it before the exec crashes the process.
func execWithListener(command string, f *os.File) error {
	// F_DUPFD takes the lowest free fd, never one in use, and clears close-on-exec.
	fd, err := unix.FcntlInt(f.Fd(), unix.F_DUPFD, 3)
	if err != nil {
		return err
	}
	// POSIX sh only reads one-digit fds in a redirection.
	if fd > 9 {
		unix.Close(fd)
		return fmt.Errorf("the held socket landed on fd %d, past the 9 a shell can redirect", fd)
	}
	if fd != 3 {
		command = fmt.Sprintf("exec 3<&%d %d<&-; %s", fd, fd, command)
	}
	return sysExec("/bin/sh", []string{"/bin/sh", "-c", command}, listenEnv(os.Environ()))
}

// sysExec is syscall.Exec, a var so a test sees the process state just before it.
var sysExec = syscall.Exec
