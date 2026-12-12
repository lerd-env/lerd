package tui

// helpSection groups related keybindings under a heading.
type helpSection struct {
	title string
	rows  [][2]string // {key, description}
}

// helpReference is the canonical list of every keybinding in the TUI. It
// lives here rather than inline in panes.go so a future keymap overhaul
// (remappable keys, user-defined shortcuts) has one place to edit.
var helpReference = []helpSection{
	{
		title: "Navigation",
		rows: [][2]string{
			{"↑ ↓  j k", "move in the sidebar, or in whatever the main area shows"},
			{"enter", "open the selected sidebar row, or the selected dashboard card"},
			{"tab / esc", "move focus from the sidebar to the main area, and back"},
			{"ctrl+p", "go to any site, service or worktree, or run a quick action"},
			{"click", "click a sidebar row, tab, worktree or card to open it"},
			{"1-5 · b", "switch a site's tabs · switch between its worktrees"},
			{"tab · \\", "show the sidebar over the main area on a narrow terminal"},
			{"ctrl+← / ctrl+→", "step between Dashboard, Sites, Services and Databases"},
			{"pgup / pgdn", "jump by 10 rows"},
			{"home / end · g G", "jump to first / last row"},
		},
	},
	{
		title: "Filter & sort",
		rows: [][2]string{
			{"/", "type to filter the focused list by name"},
			{"  enter", "apply filter and leave input mode"},
			{"  esc", "clear filter and leave input mode"},
			{"o", "cycle the focused list's sort order"},
			{"  sites", "name · status · framework · workspace"},
			{"  services", "name · status · usage"},
		},
	},
	{
		title: "Actions",
		rows: [][2]string{
			{"space / enter", "toggle the focused detail row (worker, HTTPS, LAN share, PHP, Node), or the focused client-tool shim on the Services tab"},
			{"s", "start / unpause the focused site or start the focused service"},
			{"x", "stop / pause the focused site or stop / remove the focused domain"},
			{"r", "restart the focused site or service"},
			{"p", "pause / unpause toggle for a site"},
			{"t", "open an interactive shell inside the focused container"},
			{"E", "open the selected site in your editor"},
			{"F", "open the selected site's folder"},
			{"W", "create a worktree for the selected site"},
			{"O", "open in the browser: the focused site's primary domain, or the focused service's dashboard URL"},
			{"u", "service update — pull a newer image and restart (an opened service)"},
			{"b", "service rollback — revert to the previously-running image (an opened service)"},
		},
	},
	{
		title: "Databases",
		rows: [][2]string{
			{"↑ ↓", "move between the databases of every installed engine"},
			{"n", "take a snapshot of the focused database"},
			{"K", "keep an automatic snapshot, or put it back under retention"},
			{"e", "export the focused database to a .sql file in its site's folder"},
			{"c", "create a database (and its testing twin) on the focused engine"},
			{"a", "include or exclude the database's site from automatic snapshots"},
			{"R", "re-list the engines (each listing queries inside its container)"},
			{"", "restore, drop, import and export overwrite data and stay in the CLI"},
		},
	},
	{
		title: "Site detail tabs",
		rows: [][2]string{
			{"1", "Overview tab (default: workers, toggles, worktrees)"},
			{"2", "Logs tab (FPM / container, every worker, the framework's app logs)"},
			{"3", "Env tab (read-only .env display)"},
			{"4", "Debug tab (this site's lenses: dumps, queries, jobs, mail, …)"},
			{"5", "Doctor tab (framework-agnostic health checks; press again to re-run)"},
			{"i", "pick the next instance of a site with instances; its URL, workers and logs follow it"},
		},
	},
	{
		title: "Debug view",
		rows: [][2]string{
			{"[ / ]", "switch lens (Dumps · Queries · Jobs · Views · Mail · Cache · Events · HTTP · Logs · Exceptions · Messages)"},
			{"/", "search the active lens (site, request, worker, file, text, payload)"},
			{"1 / 2", "toggle the `fpm` / `cli` context-filter chips"},
			{"enter / space", "expand the selected row (bindings, caller, exception, …)"},
			{"w", "toggle worker capture (queue / scheduler events)"},
			{"c", "clear the in-memory buffer and run `lerd dump clear`"},
			{"T", "toggle the debug bridge globally (lerd dump on/off)"},
		},
	},
	{
		title: "Toasts",
		rows: [][2]string{
			{"d", "dismiss the newest toast in the bottom-right corner"},
		},
	},
	{
		title: "Domains",
		rows: [][2]string{
			{"a", "add a new domain to the focused site (inline input)"},
			{"e", "edit / rename the focused domain row (add new + remove old)"},
			{"x", "remove the focused domain"},
		},
	},
	{
		title: "Worktrees",
		rows: [][2]string{
			{"space / enter", "toggle the focused per-worktree row (worker, isolated DB)"},
		},
	},
	{
		title: "Logs",
		rows: [][2]string{
			{"l", "jump to a site's Logs tab, or toggle the logs pane elsewhere"},
			{"[ / ]", "cycle through the site's log sources (FPM, workers, app logs)"},
			{"{ / }", "scroll back through buffered output / return to tail"},
			{"f", "find within the tailed buffer — matches highlighted, non-matches dimmed"},
		},
	},
	{
		title: "Panes & overlays",
		rows: [][2]string{
			{"Dashboard", "what needs attention first, with its fix one key away, then resources, system health and recent activity"},
			{"Databases tab", "every engine with its databases, sizes, owning sites and snapshots"},
			{"S", "swap the detail pane for global Settings (LAN expose, autostart, Xdebug) — Sites tab"},
			{"Y", "swap the detail pane for the System overview (DNS, Nginx, Watcher, PHP, Node, Lerd) — Sites tab"},
			{"D", "open the Debug window (dumps, queries with N+1, jobs, mail, …) — Sites tab"},
			{"ctrl+p", "go to any site, service or worktree, or run a quick action"},
			{"?", "swap the detail pane for this help reference"},
			{"esc", "close picker or return to site detail"},
		},
	},
	{
		title: "General",
		rows: [][2]string{
			{":", "open the command palette — type any `lerd <args>` and press enter"},
			{"R", "force a manual refresh"},
			{"H", "heal every failed worker (reset-failed + start)"},
			{"q / ctrl+c", "quit"},
		},
	},
}

// helpContentLines builds the lines drawn inside the detail pane when
// detailMode == detailHelp. Same padding / clipping convention as the other
// detail renderers so the border wraps cleanly.
func helpContentLines(m *Model, innerW int) []string {
	out := make([]string, 0, 64)
	add := func(s string) { out = append(out, padToWidth(clipLine(s, innerW), innerW)) }

	for i, sec := range helpReference {
		if i > 0 {
			add("")
		}
		add(sectionStyle.Render(sec.title))
		for _, row := range sec.rows {
			key := padRight(truncatePlain(row[0], 18), 18)
			add("  " + accentStyle.Render(key) + "  " + row[1])
		}
	}
	return out
}
