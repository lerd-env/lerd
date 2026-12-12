package mcp

import (
	"fmt"
	"strconv"

	"github.com/geodro/lerd/internal/serviceops"
)

// execServiceExternal saves a server lerd does not run as a service, the way
// lerd service external does: it connects first and saves nothing on failure.
func execServiceExternal(args map[string]any) (any, *rpcError) {
	req := serviceops.ExternalRequest{
		Name:     strArg(args, "name"),
		Engine:   strArg(args, "engine"),
		Host:     strArg(args, "host"),
		User:     strArg(args, "user"),
		Password: strArg(args, "password"),
		Tools:    strArg(args, "tools"),
	}
	if req.Name == "" {
		return toolErr("name is required: what to call the server, e.g. dbngin"), nil
	}
	if req.Engine == "" {
		return toolErr("engine is required: mysql, mariadb, postgres, redis, meilisearch, mailpit, or a preset standing in for one"), nil
	}
	if req.Host == "" {
		req.Host = "127.0.0.1"
	}
	if p := strArg(args, "port"); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil {
			return toolErr(fmt.Sprintf("port %q is not a number", p)), nil
		}
		req.Port = port
	}
	svc, err := serviceops.AddExternalDB(req)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK(fmt.Sprintf("Added %s, using the server at %s. Point a project at it with service use.", svc.Name, svc.External.Address())), nil
}

// execServiceUse runs lerd service use in the project, which swaps the server
// in for whatever fills its role in .lerd.yaml and rewrites the env.
func execServiceUse(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required: an external server added with service external"), nil
	}
	project := resolvedPath(args)
	if project == "" {
		return toolErr("path is required — pass a path argument or open Claude in the project directory"), nil
	}
	out, err := runIn(project, lerdSelf(), "service", "use", name)
	if err != nil {
		return toolErr(stripANSI(out)), nil
	}
	return toolOK(stripANSI(out)), nil
}
