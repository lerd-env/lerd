package services

import (
	"reflect"
	"testing"
)

func TestSplitExecStart(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []string
	}{
		{
			name: "plain command",
			line: "/usr/bin/podman exec -w /Users/me/shop lerd-php84-fpm php artisan queue:work",
			want: []string{"/usr/bin/podman", "exec", "-w", "/Users/me/shop", "lerd-php84-fpm", "php", "artisan", "queue:work"},
		},
		{
			// Without quote handling podman is handed "Projects/shop'" as the
			// container name and the worker never starts (#893).
			name: "single-quoted path with spaces",
			line: "/usr/bin/podman exec -w '/Users/me/My Projects/shop' lerd-php84-fpm php artisan horizon",
			want: []string{"/usr/bin/podman", "exec", "-w", "/Users/me/My Projects/shop", "lerd-php84-fpm", "php", "artisan", "horizon"},
		},
		{
			name: "double-quoted path with spaces",
			line: `/bin/sh "/Users/me/My Data/lerd/workers/queue.sh"`,
			want: []string{"/bin/sh", "/Users/me/My Data/lerd/workers/queue.sh"},
		},
		{
			name: "escaped quote inside double quotes",
			line: `/bin/echo "a \"b\" c"`,
			want: []string{"/bin/echo", `a "b" c`},
		},
		{
			name: "runs of whitespace collapse",
			line: "  /bin/echo   a\tb  ",
			want: []string{"/bin/echo", "a", "b"},
		},
		{
			name: "empty quoted argument is kept",
			line: "/bin/echo '' x",
			want: []string{"/bin/echo", "", "x"},
		},
		{
			// ShellQuote renders an apostrophe as '\'', which only survives the
			// round trip if an escape outside quotes is honoured. Folders like
			// "Tim's Projects" are ordinary on macOS.
			name: "apostrophe in path, as ShellQuote writes it",
			line: `/usr/bin/podman exec -w '/Users/tim/Tim'\''s Projects/shop' lerd-php84-fpm php artisan queue:work`,
			want: []string{"/usr/bin/podman", "exec", "-w", "/Users/tim/Tim's Projects/shop", "lerd-php84-fpm", "php", "artisan", "queue:work"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SplitExecStart(tc.line); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("SplitExecStart(%q)\n got %q\nwant %q", tc.line, got, tc.want)
			}
		})
	}
}

// The Apple Stripe listener runs through sh -c; its quoted script must reach sh
// as one argument.
func TestSplitExecStartKeepsAShellScriptWhole(t *testing.T) {
	got := SplitExecStart("/bin/sh -c 'container rm -f x >/dev/null 2>&1; exec container run --rm x'")
	if len(got) != 3 || got[2] != "container rm -f x >/dev/null 2>&1; exec container run --rm x" {
		t.Errorf("SplitExecStart = %q", got)
	}
}

// The Apple Stripe listener's script is double-quoted for the unit, with its
// values single-quoted inside; the split hands sh exactly that script.
func TestSplitExecStartDecodesADoubleQuotedScript(t *testing.T) {
	got := SplitExecStart(`/bin/sh -c "'container' 'run' 'https://x/$(id)' 'a\"b'"`)
	if len(got) != 3 || got[2] != `'container' 'run' 'https://x/$(id)' 'a"b'` {
		t.Errorf("SplitExecStart = %q", got)
	}
}
