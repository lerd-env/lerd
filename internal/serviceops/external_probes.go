package serviceops

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// dialExternal opens a connection that gives up with the probe's timeout.
func dialExternal(e config.ExternalDB) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(e.LocalHost(), strconv.Itoa(e.Port)), externalProbeTimeout)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(externalProbeTimeout))
	return conn, nil
}

// probeRedis sends PING, after AUTH (with the user when given) when there is a
// password, and reads the version from INFO.
func probeRedis(svc *config.CustomService, password string) (string, error) {
	conn, err := dialExternal(*svc.External)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	if password != "" {
		// A user is how an ACL server, managed redis among them, takes the login.
		auth := []string{"AUTH", password}
		if svc.External.User != "" {
			auth = []string{"AUTH", svc.External.User, password}
		}
		if _, err := redisCommand(conn, r, auth...); err != nil {
			return "", err
		}
	}
	pong, err := redisCommand(conn, r, "PING")
	if err != nil {
		return "", err
	}
	if pong != "PONG" {
		return "", fmt.Errorf("answered %q to PING, so it is not a redis server", pong)
	}
	info, _ := redisCommand(conn, r, "INFO", "server")
	for line := range strings.SplitSeq(info, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "redis_version:"); ok {
			return v, nil
		}
	}
	return "", nil
}

// redisCommand sends one command and reads a status, error or bulk reply.
func redisCommand(w io.Writer, r *bufio.Reader, args ...string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return "", err
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	switch {
	case line == "":
		return "", errors.New("empty reply")
	case line[0] == '-':
		return "", errors.New(line[1:])
	case line[0] == '$':
		n, err := strconv.Atoi(line[1:])
		if err != nil || n < 0 || n > 1<<20 {
			return "", fmt.Errorf("unexpected reply %q", line)
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		return string(buf[:n]), nil
	}
	return line[1:], nil
}

// probeMeilisearch checks /health, then asks /version with the key, which a
// server holding a master key refuses without the right one.
func probeMeilisearch(svc *config.CustomService, key string) (string, error) {
	e := svc.External
	base := cmp.Or(e.Scheme, "http") + "://" + net.JoinHostPort(e.LocalHost(), strconv.Itoa(e.Port))
	// A redirect would carry the key along, to plain http even on the same host.
	client := &http.Client{Timeout: externalProbeTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	res, err := client.Get(base + "/health")
	if err != nil {
		return "", err
	}
	res.Body.Close()
	if err := refuseRedirect("/health", res); err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("/health answered %s", res.Status)
	}
	req, err := http.NewRequest(http.MethodGet, base+"/version", nil)
	if err != nil {
		return "", err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if res, err = client.Do(req); err != nil {
		return "", err
	}
	defer res.Body.Close()
	if err := refuseRedirect("/version", res); err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("/version answered %s, so the key is wrong or missing", res.Status)
	}
	var v struct {
		PkgVersion string `json:"pkgVersion"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&v); err != nil || v.PkgVersion == "" {
		return "", errors.New("/version named no version, so it is not a Meilisearch server")
	}
	return v.PkgVersion, nil
}

// refuseRedirect fails a probe the server sent elsewhere, naming where, so the
// user adds that address rather than lerd following it with the key.
func refuseRedirect(path string, res *http.Response) error {
	if res.StatusCode < 300 || res.StatusCode > 399 {
		return nil
	}
	return fmt.Errorf("%s redirected to %q, which lerd does not follow; add the server at that address instead", path, res.Header.Get("Location"))
}

// probeSMTP waits for the server's 220 greeting; SMTP has no version to read.
func probeSMTP(svc *config.CustomService, _ string) (string, error) {
	conn, err := dialExternal(*svc.External)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if _, _, err := textproto.NewReader(bufio.NewReader(conn)).ReadResponse(220); err != nil {
		return "", fmt.Errorf("no SMTP greeting: %w", err)
	}
	_, _ = io.WriteString(conn, "QUIT\r\n")
	return "", nil
}
