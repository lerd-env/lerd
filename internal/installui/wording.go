package installui

// Wording is what the screen says about the command it runs.
type Wording struct {
	Window  string // the terminal's title
	Tagline string // beside the name, above the questions and the progress
	Stopped string // over the error of a run that failed
	Done    string
	// FirstSite adds how to link one to the finish, for someone who may have none.
	FirstSite bool
	// Cancelled and Interrupted come before the command to run again.
	Cancelled, Interrupted string
	// Start names what enter does on the last page.
	Start func(Answers) string
}

// Installing is the wording a run gets that brings none of its own.
var Installing = Wording{
	Window:      "Installing Lerd",
	Tagline:     "setting up your PHP environment",
	Stopped:     "The install stopped",
	Done:        "Lerd is ready",
	FirstSite:   true,
	Cancelled:   "Nothing was installed. When you are ready, run:",
	Interrupted: "Install stopped. To go on, run:",
	Start:       Say("install"),
}
