package cli

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

// nginxPair is the HTTP and HTTPS host ports an install was told to use.
type nginxPair struct{ http, https int }

// installPortFlags reads --http-port and --https-port, nil when neither is given.
// One alone keeps the other port as it is. A port to move to has to be free, one
// that stays is left to the port check every install makes.
func installPortFlags(cmd *cobra.Command) (*nginxPair, error) {
	if !cmd.Flags().Changed("http-port") && !cmd.Flags().Changed("https-port") {
		return nil, nil
	}
	oldHTTP, oldHTTPS := config.NginxPorts()
	pair := nginxPair{oldHTTP, oldHTTPS}
	if cmd.Flags().Changed("http-port") {
		pair.http, _ = cmd.Flags().GetInt("http-port")
	}
	if cmd.Flags().Changed("https-port") {
		pair.https, _ = cmd.Flags().GetInt("https-port")
	}
	if _, _, err := parseNginxPorts([]string{strconv.Itoa(pair.http), strconv.Itoa(pair.https)}); err != nil {
		return nil, err
	}
	// Moving an installed nginx also moves every site, which the command does.
	if pair != (nginxPair{oldHTTP, oldHTTPS}) && readInstalledVersion() != "" {
		return nil, fmt.Errorf("lerd is already installed, change its ports with: lerd nginx:ports %d %d", pair.http, pair.https)
	}
	var moved []int
	for _, p := range []int{pair.http, pair.https} {
		if p != oldHTTP && p != oldHTTPS {
			moved = append(moved, p)
		}
	}
	if err := refuseTakenNginxPorts(portsNginxRunningFn(), moved...); err != nil {
		return nil, err
	}
	return &pair, nil
}

// mayOfferHighPorts is true on a first install only. An install that stopped
// early leaves a config.yaml too, so it goes by the record a finished install leaves.
func mayOfferHighPorts(fromUpdate bool) bool { return !fromUpdate && readInstalledVersion() == "" }

// offerHighPorts asks whether to serve on high ports when another program holds
// 80 or 443, nil when there is nothing to ask or the answer is no.
func offerHighPorts(conflicts []PortCheck, portList string, ask func(question string, defaultYes bool) (yes, answered bool)) *nginxPair {
	if !slices.ContainsFunc(conflicts, func(c PortCheck) bool { return c.Container == podman.WebServerUnit }) {
		return nil
	}
	pair := freeHighPorts(portList)
	yes, _ := ask(fmt.Sprintf("Or serve sites on ports %d and %d instead, as in https://myapp.test:%d?", pair.http, pair.https, pair.https), false)
	if !yes {
		return nil
	}
	return &pair
}

// freeHighPorts is 18080 and 18443, or the next pair up that nothing listens on
// and lerd does not use itself.
func freeHighPorts(portList string) nginxPair {
	pair := nginxPair{18080, 18443}
	taken := func(p int) bool { return PortInUseIn(strconv.Itoa(p), portList) || lerdPortOwner(p) != "" }
	for taken(pair.http) || taken(pair.https) {
		pair.http, pair.https = pair.http+1, pair.https+1
	}
	return pair
}

// withoutMovedPorts drops the conflicts on ports nginx no longer wants.
func withoutMovedPorts(conflicts []PortCheck, pair *nginxPair) []PortCheck {
	if pair == nil {
		return conflicts
	}
	var left []PortCheck
	for _, c := range conflicts {
		if c.Container != podman.WebServerUnit || c.Port == strconv.Itoa(pair.http) || c.Port == strconv.Itoa(pair.https) {
			left = append(left, c)
		}
	}
	return left
}

// saveInstallChoices records the ports before the root step, which reads them, and
// on a first install the DNS answer with them. Any later step can write config.yaml,
// whose presence makes the next run skip the DNS question.
func saveInstallChoices(ports *nginxPair, firstInstall, wantDNS bool) error {
	if ports == nil && !firstInstall {
		return nil
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if ports != nil {
		cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort = ports.http, ports.https
	}
	if firstInstall {
		cfg.DNS.Enabled, cfg.DNS.TLD = wantDNS, "test"
		if !wantDNS {
			cfg.DNS.TLD = "localhost"
		}
	}
	return config.SaveGlobal(cfg)
}
