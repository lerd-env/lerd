package mcp

import (
	"bufio"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func externalFixture(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
}

// pongServer answers PING and INFO, enough for lerd's redis probe.
func pongServer(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch strings.TrimSpace(line) {
					case "PING":
						io.WriteString(conn, "+PONG\r\n")
					case "INFO":
						body := "# Server\r\nredis_version:7.2.4\r\n"
						io.WriteString(conn, "$"+strconv.Itoa(len(body))+"\r\n"+body+"\r\n")
					}
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func callService(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	h, ok := groupDispatch["service"][args["action"].(string)]
	if !ok {
		t.Fatalf("service has no action %v", args["action"])
	}
	res, _ := h(args)
	return toolText(res), resultIsError(res)
}

func TestServiceExternal_addsAServerThatAnswers(t *testing.T) {
	externalFixture(t)
	port := pongServer(t)
	text, isErr := callService(t, map[string]any{"action": "external", "name": "cache", "engine": "redis", "host": "127.0.0.1", "port": strconv.Itoa(port)})
	if isErr {
		t.Fatalf("error: %s", text)
	}
	svc, err := config.LoadCustomService("cache")
	if err != nil || svc.External == nil {
		t.Fatalf("service not saved: %v", err)
	}
	if !strings.Contains(text, "cache") {
		t.Errorf("text = %q", text)
	}
}

func TestServiceExternal_savesNothingWhenTheServerDoesNotAnswer(t *testing.T) {
	externalFixture(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	text, isErr := callService(t, map[string]any{"action": "external", "name": "cache", "engine": "redis", "port": strconv.Itoa(port)})
	if !isErr || !strings.Contains(text, "could not connect") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
	if config.CustomServiceExists("cache") {
		t.Fatal("a server that did not answer was saved")
	}
}

func TestServiceExternal_needsANameAndEngine(t *testing.T) {
	externalFixture(t)
	if text, isErr := callService(t, map[string]any{"action": "external", "engine": "redis"}); !isErr || !strings.Contains(text, "name") {
		t.Fatalf("no name: isErr=%v text=%q", isErr, text)
	}
	if text, isErr := callService(t, map[string]any{"action": "external", "name": "cache"}); !isErr || !strings.Contains(text, "engine") {
		t.Fatalf("no engine: isErr=%v text=%q", isErr, text)
	}
}

func TestServiceUse_runsServiceUseInTheProject(t *testing.T) {
	externalFixture(t)
	project := t.TempDir()
	var gotDir string
	var gotArgs []string
	prev := runIn
	t.Cleanup(func() { runIn = prev })
	runIn = func(dir, _ string, args ...string) (string, error) {
		gotDir, gotArgs = dir, args
		return "This project now uses cache", nil
	}
	text, isErr := callService(t, map[string]any{"action": "use", "name": "cache", "path": project})
	if isErr {
		t.Fatalf("error: %s", text)
	}
	if gotDir != project || strings.Join(gotArgs, " ") != "service use cache" {
		t.Fatalf("ran %v in %s", gotArgs, gotDir)
	}
}

func TestServiceUse_needsAProject(t *testing.T) {
	externalFixture(t)
	prev := defaultSitePath
	t.Cleanup(func() { defaultSitePath = prev })
	defaultSitePath = ""
	if text, isErr := callService(t, map[string]any{"action": "use", "name": "cache"}); !isErr || !strings.Contains(text, "path") {
		t.Fatalf("isErr=%v text=%q", isErr, text)
	}
}

// use acts on a project, so the schema has to let a caller name it.
func TestServiceTool_advertisesPathForUse(t *testing.T) {
	if _, ok := serviceTool().InputSchema.Properties["path"]; !ok {
		t.Fatal("service tool does not advertise path, so use can only act on the server's own directory")
	}
}
