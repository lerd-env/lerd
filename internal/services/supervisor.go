package services

// SupervisorUnit is the macOS launchd job that runs every runner unit, workers
// included. Linux has none: systemd supervises workers itself.
const SupervisorUnit = "lerd-supervisor"
