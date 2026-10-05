// Command agentcron schedules AI agent runs that persist outside agent sessions.
package main

import (
	"os"

	"github.com/kasipavankumar/agentcron/internal/cli"
)

func main() {
	os.Exit(cli.Main())
}
