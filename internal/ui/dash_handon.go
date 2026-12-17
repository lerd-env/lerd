package ui

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/geodro/lerd/internal/config"
)

// dashboardHandedOn reports whether an unproxied dashboard opens through
// /_svc/<name>/, which wakes its service and redirects to its own port. A frame
// pointed at a sleeping port is refused and never tries again.
func dashboardHandedOn(svc *config.CustomService) bool {
	if svc.DashboardExternal {
		return false
	}
	u, err := url.Parse(config.ServiceDashboard(svc))
	return err == nil && u.Scheme == "http" && isLoopbackTarget(u.Hostname())
}

// serveHandOn redirects the frame to the dashboard once its service is awake.
func serveHandOn(w http.ResponseWriter, r *http.Request, name string, target *url.URL) {
	if !serveWhileWaking(w, r, name, target) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, handOnURL(r, name, target), http.StatusFound)
}

// handOnURL carries what follows the mount over to the dashboard's own address.
// Only the path and query come from the request, never the host.
func handOnURL(r *http.Request, name string, target *url.URL) string {
	u := *target
	if rest := strings.TrimPrefix(r.URL.Path, dashProxyPath(name)); rest != "" {
		u.Path, u.RawPath = strings.TrimSuffix(u.Path, "/")+"/"+rest, ""
		u.RawQuery = r.URL.RawQuery
	} else if r.URL.RawQuery != "" {
		u.RawQuery = r.URL.RawQuery
	}
	return u.String()
}
