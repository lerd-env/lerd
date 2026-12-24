package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/spf13/cobra"
)

func newServiceExternalCmd() *cobra.Command {
	var req serviceops.ExternalRequest
	var passwordStdin, update bool
	cmd := &cobra.Command{
		Use:   "external <name>",
		Short: "Add a database, redis, meilisearch or mail server lerd does not run, such as DBngin, as a service",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			req.Name = args[0]
			if update && !passwordStdin && req.Tools != "" {
				return UpdateExternalDB(req.Name, "", req.Tools)
			}
			password, err := externalPassword(passwordStdin)
			if err != nil {
				return err
			}
			req.Password = password
			if update {
				return UpdateExternalDB(req.Name, password, req.Tools)
			}
			svc, err := serviceops.AddExternalDB(req)
			if err != nil {
				return err
			}
			added := fmt.Sprintf("Added %s, using the server at %s", svc.Name, svc.External.Address())
			if svc.External.Tools != "" {
				added += " with the clients in " + svc.External.Tools
			}
			feedback.Done(added)
			// Only a warning: a site whose PHP runs on the host can use it as it is.
			if err := externalOutOfReachFn(svc); err != nil {
				feedback.Warn("%v", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&req.Engine, "engine", "mysql", strings.Join(serviceops.ExternalEngines(), ", ")+", or a preset standing in for one")
	cmd.Flags().StringVar(&req.Host, "host", "127.0.0.1", "Where the server listens, or its URL such as https://search.example.com; 127.0.0.1 means this machine")
	cmd.Flags().IntVar(&req.Port, "port", 0, "The server's port; the engine's usual one when left out")
	cmd.Flags().StringVar(&req.User, "user", "", "For a database, a user allowed to list, create and drop databases (root when left out); for redis with ACLs or a mail server, its login")
	cmd.Flags().StringVar(&req.Tools, "tools", "", "The folder holding the server's clients, such as mysqldump or pg_dump; found on your PATH when left out")
	cmd.Flags().BoolVar(&update, "update", false, "Change the password, key or tools folder of a server already added")
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "Read the password, or Meilisearch's key, from stdin rather than asking for it")
	return cmd
}

// externalPassword never comes from a flag, where any process could read it.
func externalPassword(fromStdin bool) (string, error) {
	if !fromStdin {
		return readPasswordOnce()
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return "", fmt.Errorf("reading password: %w", err)
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

// UpdateExternalDB changes a server's password or tools folder, then rewrites the
// env of every site on it through lerd env, whose run carries it to their worktrees.
func UpdateExternalDB(name, password, tools string) error {
	if err := serviceops.UpdateExternalDB(name, password, tools); err != nil {
		return err
	}
	svc, err := config.LoadCustomService(name)
	if err != nil {
		return err
	}
	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	for _, site := range reg.Sites {
		if !siteOnExternal(site.Path, svc) {
			continue
		}
		cmd := exec.Command(self, "env")
		cmd.Dir = site.Path
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("updating %s: %s", site.Name, strings.TrimSpace(string(out)))
		}
		feedback.Note("updated " + site.Name)
	}
	feedback.Done("Updated " + name)
	return nil
}

// siteOnExternal reports whether a site is on the server: a database by what its
// env names, any other server by the site's .lerd.yaml.
func siteOnExternal(path string, svc *config.CustomService) bool {
	if config.ExternalDBFamily(svc.Family) != "" {
		on := config.ExternalDBServiceFor(path)
		return on != nil && on.Name == svc.Name
	}
	proj, err := config.LoadProjectConfig(path)
	return err == nil && proj != nil && slices.ContainsFunc(proj.Services, func(s config.ProjectService) bool { return s.Name == svc.Name })
}
