package config

import "strconv"

// PublicPort is the port a browser reaches nginx on for the scheme.
func PublicPort(secured bool) int {
	httpPort, httpsPort := NginxPorts()
	if secured {
		return httpsPort
	}
	return httpPort
}

// SiteURL is the address domain answers on in the browser, with the port when
// nginx is not on the scheme's default one.
func SiteURL(domain string, secured bool) string {
	scheme, standard := "http", 80
	if secured {
		scheme, standard = "https", 443
	}
	port := PublicPort(secured)
	if port == standard {
		return scheme + "://" + domain
	}
	return scheme + "://" + domain + ":" + strconv.Itoa(port)
}
