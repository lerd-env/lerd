package cli

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/podman"
)

const movingDatabasesURL = "https://lerd.sh/getting-started/moving-databases"

// lerdRunsOnPort reports whether a running lerd service holds a port here, so an
// answer on it is not another server's; a seam for tests.
var lerdRunsOnPort = func(port string) bool {
	p, err := strconv.Atoi(port)
	if err != nil {
		return false
	}
	owner := lerdPortOwner(p)
	if owner == "" {
		return false
	}
	status, _ := podman.UnitStatus("lerd-" + owner)
	return status == "active"
}

// answeringForeignDB is the server a project's env names that is not lerd's and is
// up, or nil. A stock env names one too, on which nothing listens.
func answeringForeignDB(dir string) *config.ForeignDB {
	db, foreign := config.ForeignDBServer(dir)
	if !foreign || db.Port == "" {
		return nil
	}
	host := db.Host
	if host == podman.HostGateway {
		host = "127.0.0.1"
	}
	if host == "localhost" || net.ParseIP(host).IsLoopback() {
		host = "127.0.0.1"
		if lerdRunsOnPort(db.Port) {
			return nil
		}
	}
	if addedToLerd(host, db.Port) {
		return nil
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, db.Port), 400*time.Millisecond)
	if err != nil {
		return nil
	}
	_ = conn.Close()
	return &db
}

// addedToLerd reports whether a server is one the user added, which a site then
// leaves on purpose, or through db:move, which copies the data.
func addedToLerd(host, port string) bool {
	customs, _ := config.ListCustomServices()
	return slices.ContainsFunc(customs, func(svc *config.CustomService) bool {
		return svc.External != nil && svc.External.LocalHost() == host && strconv.Itoa(svc.External.Port) == port
	})
}

// noteLeftDatabase says a run moved a site off a working server, whose data does
// not come along, and how to bring it over or go back.
func noteLeftDatabase(dir string, left *config.ForeignDB, backedUp bool) {
	if left == nil {
		return
	}
	if _, still := config.ForeignDBHost(dir); still {
		return
	}
	envInterrupt(func() {
		feedback.Warn("this site used the database at %s and is now on lerd's own. Nothing was copied, your data is still there", net.JoinHostPort(left.Host, left.Port))
		feedback.Note("bring the data over: " + movingDatabasesURL)
		if left.Engine != "" {
			feedback.Note("or keep your server: " + keepServerCommand(*left, backedUp))
		}
	})
}

var plainArg = regexp.MustCompile(`^[A-Za-z0-9._@:-]+$`)

// keepServerCommand puts a site back on its server, as an external one of lerd's.
// The env is restored first, since it alone still names the site's database there.
func keepServerCommand(db config.ForeignDB, backedUp bool) string {
	arg := func(s string) string {
		if plainArg.MatchString(s) {
			return s
		}
		return podman.ShellQuote(s)
	}
	name := "my-" + db.Engine
	cmd := fmt.Sprintf("lerd service external %s --engine %s --host %s --port %s", name, db.Engine, arg(db.Host), arg(db.Port))
	if db.User != "" {
		cmd += " --user " + arg(db.User)
	}
	cmd += " && lerd db:use " + name
	if backedUp {
		cmd = "lerd env:restore && " + cmd
	}
	return cmd
}
