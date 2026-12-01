//go:build darwin

package runner

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A request is one line, "start <name>", "stop <name>" or "status". The answer
// is "ok" and, for status, one "<name> <pid>" line per unit, or "error" and the
// reason up to the end of the stream.
const (
	replyOK    = "ok"
	replyError = "error"
)

// ErrNoRunner means nothing answers on the socket: the watcher is not running.
var ErrNoRunner = errors.New("lerd-watcher is not running, run `lerd start`")

// Resolver turns a unit name into the command and log file to run it with.
// Only names cross the socket, so a caller can never hand the watcher a command.
type Resolver func(name string) (argv []string, logPath string, err error)

// askWait bounds one request; a stop may wait out the TERM→KILL window.
var askWait = 30 * time.Second

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)

// Ask sends start or stop for name and waits for the watcher's answer.
func Ask(path, verb, name string) error {
	_, err := request(path, verb+" "+name)
	return err
}

// Status returns every started unit and its pid, 0 while it waits to restart.
func Status(path string) (map[string]int, error) {
	lines, err := request(path, "status")
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(lines))
	for _, l := range lines {
		name, pid, _ := strings.Cut(l, " ")
		out[name], _ = strconv.Atoi(pid)
	}
	return out, nil
}

func request(path, line string) ([]string, error) {
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return nil, ErrNoRunner
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(askWait))
	if _, err := io.WriteString(conn, line+"\n"); err != nil {
		return nil, ErrNoRunner
	}
	r := bufio.NewReader(conn)
	head, err := r.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("runner: no answer to %q: %w", line, err)
	}
	rest, _ := io.ReadAll(r)
	if strings.TrimSpace(head) != replyOK {
		return nil, errors.New(string(rest))
	}
	body := strings.TrimSpace(string(rest))
	if body == "" {
		return nil, nil
	}
	return strings.Split(body, "\n"), nil
}

// Listen binds the runner socket, readable by this user only.
func Listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Serve answers requests on l until it closes, each on its own goroutine.
func Serve(l net.Listener, r *Runner, resolve Resolver) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		go answer(conn, r, resolve)
	}
}

func answer(conn net.Conn, r *Runner, resolve Resolver) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(conn, 256)).ReadString('\n')
	if err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	body, err := handle(strings.TrimRight(line, "\n"), r, resolve)
	if err != nil {
		_, _ = io.WriteString(conn, replyError+"\n"+err.Error())
		return
	}
	_, _ = io.WriteString(conn, replyOK+"\n"+body)
}

func handle(line string, r *Runner, resolve Resolver) (string, error) {
	if line == "status" {
		var b strings.Builder
		for _, n := range r.Names() {
			fmt.Fprintf(&b, "%s %d\n", n, r.PID(n))
		}
		return b.String(), nil
	}
	verb, name, _ := strings.Cut(line, " ")
	if !validName.MatchString(name) {
		return "", fmt.Errorf("not a unit name: %q", name)
	}
	switch verb {
	case "start":
		argv, logPath, err := resolve(name)
		if err != nil {
			return "", err
		}
		return "", r.Start(name, argv, logPath)
	case "stop":
		if err := r.Stop(name); err != nil && !errors.Is(err, errUnknown) {
			return "", err
		}
		return "", nil
	}
	return "", fmt.Errorf("unknown request %q", verb)
}
