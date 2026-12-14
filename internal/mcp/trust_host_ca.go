package mcp

import "github.com/geodro/lerd/internal/config"

// execTrustHostCA turns php:trust-host-ca on or off and rebuilds the PHP
// images, since the setting only reaches PHP through a rebuild.
func execTrustHostCA(args map[string]any) (any, *rpcError) {
	mode := strArg(args, "mode")
	if mode == "" {
		cfg, err := config.LoadGlobal()
		if err != nil {
			return toolErr("loading config: " + err.Error()), nil
		}
		if cfg.PHP.TrustHostCA {
			return toolOK("on: the PHP images trust the root CAs this machine added"), nil
		}
		return toolOK("off: the PHP images do not trust the root CAs this machine added"), nil
	}
	if mode != "on" && mode != "off" {
		return toolErr(`mode must be on or off, got "` + mode + `"`), nil
	}
	gate, err := phpRebuildGate(args, nil, "Rebuilding the PHP images")
	if err != nil {
		return toolErr("listing PHP versions: " + err.Error()), nil
	}
	if gate != nil {
		return gate, nil
	}
	set, err := runLerdLong("php:trust-host-ca", mode)
	if err != nil {
		return toolErr(stripANSI(set)), nil
	}
	rebuilt, err := runLerdLong("php:rebuild")
	if err != nil {
		return toolErr("saved, but the rebuild failed:\n" + stripANSI(rebuilt)), nil
	}
	// The setting's own output says to run the rebuild that just ran.
	saved := "on: the PHP images now trust the root CAs this machine added"
	if mode == "off" {
		saved = "off: the PHP images no longer trust the root CAs this machine added"
	}
	return toolOK(saved + "\n" + rebuilt), nil
}
