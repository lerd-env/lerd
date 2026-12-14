package mcp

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
