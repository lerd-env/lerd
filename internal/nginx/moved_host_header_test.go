package nginx

import (
	"strings"
	"testing"
)

// A signed S3 request covers the Host header, and the dashboard's installed app
// starts at it, so both need the port the browser used, not the bare name.
func TestProxiedHost_KeepsTheBrowsersPort(t *testing.T) {
	setupConfD(t)
	lerd, err := renderLerdVhost()
	if err != nil {
		t.Fatal(err)
	}
	tmpl, err := GetTemplate("vhost-proxy.conf.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	for name, conf := range map[string]string{"dashboard": lerd, "plain service": string(tmpl)} {
		if !strings.Contains(conf, "proxy_set_header Host $http_host;") {
			t.Errorf("the %s vhost drops the port from Host", name)
		}
	}
}
