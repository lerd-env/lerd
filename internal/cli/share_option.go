package cli

import (
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/spf13/cobra"
)

// NewShareOptionCmd returns the share:option command.
func NewShareOptionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "share:option <tool> [key] [value]",
		Short: "Show or set the settings of a share tool a plugin adds",
		Long: `With only the tool, lists its settings and what is stored. A secret is
only shown as set, never printed.

With a key and a value, stores the value; "none" clears it. The tool is named
as "lerd share:tool" lists it, like opentunnel:tunnel. The dashboard's share
menu sets the same settings from the cog beside the tool.`,
		Example: `  lerd share:option opentunnel:tunnel
  lerd share:option opentunnel:tunnel route_name shop
  lerd share:option opentunnel:tunnel route_name none`,
		Args: cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			tool, err := pluginShareTool(args[0])
			if err != nil {
				return err
			}
			switch len(args) {
			case 1:
				for _, o := range tool.OptionStatus() {
					fmt.Fprintf(cmd.OutOrStdout(), "%-16s %s\n", o.Key, optionShown(o))
				}
				return nil
			case 2:
				return fmt.Errorf("give a value for %s, or none to clear it", args[1])
			}
			value := args[2]
			if value == "none" {
				value = ""
			}
			if err := tool.SetOptions(map[string]string{args[1]: value}); err != nil {
				return err
			}
			feedback.Begin()
			feedback.Done(args[0] + " " + feedback.Val(args[1]) + " saved")
			return nil
		},
	}
}

func optionShown(o plugins.OptionState) string {
	switch {
	case !o.Set:
		return "(not set)"
	case o.Type == plugins.OptionSecret:
		return "(set)"
	}
	return o.Value
}

// SetShareToolOptions stores settings for a plugin's share tool, for the
// dashboard's form.
func SetShareToolOptions(id string, values map[string]string) error {
	tool, err := pluginShareTool(id)
	if err != nil {
		return err
	}
	return tool.SetOptions(values)
}

func pluginShareTool(id string) (*plugins.PluginShareTool, error) {
	if t := plugins.ShareToolByID(id); t != nil {
		return t, nil
	}
	var ids []string
	for _, t := range plugins.ShareTools() {
		ids = append(ids, t.ID())
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("no share tool %q: no installed plugin adds one", id)
	}
	return nil, fmt.Errorf("no share tool %q: use %s", id, strings.Join(ids, ", "))
}
