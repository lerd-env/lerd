package serviceops

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestExternalLoginRefused(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.ServiceFilesDir("own"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ExternalDBPasswordFile("own"), []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := phpInContainer
	t.Cleanup(func() { phpInContainer = orig })

	const denied = "SQLSTATE[HY000] [1045] Access denied for user 'app'@'192.168.1.5' (using password: YES)"
	const noHBA = `SQLSTATE[08006] [7] FATAL:  no pg_hba.conf entry for host "192.168.1.5", user "app"`
	for name, tc := range map[string]struct {
		family, out string
		err         error
		code        int
		want        []string
	}{
		"logs in":                     {family: "mysql"},
		"mysql grants only localhost": {family: "mysql", out: denied, code: loginRefusedCode, want: []string{"Access denied", "CREATE USER"}},
		"postgres has no hba line":    {family: "postgres", out: noHBA, code: loginRefusedCode, want: []string{"no pg_hba.conf entry", "pg_hba.conf"}},
		"no php in the container":     {family: "mysql", code: 127},
		"no driver":                   {family: "mysql", code: loginUnknownCode},
		"podman could not run":        {family: "mysql", err: errors.New("no podman"), code: -1},
	} {
		t.Run(name, func(t *testing.T) {
			var stdin, script string
			phpInContainer = func(_, code, in string) (string, int, error) {
				script, stdin = code, in
				return tc.out, tc.code, tc.err
			}
			err := ExternalLoginRefused(&config.CustomService{Name: "own", Family: tc.family, External: &config.ExternalDB{Host: "host.containers.internal", Port: 3306, User: "app"}}, "lerd-php85-fpm")
			if (err != nil) != (len(tc.want) > 0) {
				t.Fatalf("err = %v", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %v, want %q", err, w)
				}
			}
			if strings.Contains(script, "s3cret") || !strings.Contains(stdin, "s3cret") {
				t.Error("the password belongs on stdin, not in the process list")
			}
			if err != nil && strings.Contains(err.Error(), "s3cret") {
				t.Error("the error shows the password")
			}
		})
	}
	phpInContainer = func(_, _, _ string) (string, int, error) {
		t.Error("asked PHP to log in to a redis server")
		return "", 0, nil
	}
	if err := ExternalLoginRefused(&config.CustomService{Name: "own", Family: "redis", External: &config.ExternalDB{}}, "c"); err != nil {
		t.Error(err)
	}
}
