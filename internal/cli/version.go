package cli

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

// Commit is set at build time like Version.
var Commit = ""

type versionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	GoVersion string `json:"go_version"`
	Platform  string `json:"platform"`
}

// buildVersion returns the release version stamped in by the release build,
// falling back to Go's build info for `go install ...@vX.Y.Z` and source
// builds.
func buildVersion() versionInfo {
	v := versionInfo{Version: Version, Commit: Commit, GoVersion: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return v
	}
	if v.Version == "dev" && info.Main.Version != "" && info.Main.Version != "(devel)" {
		v.Version = strings.TrimPrefix(info.Main.Version, "v")
	}
	if v.Commit == "" {
		dirty := false
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				v.Commit = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if len(v.Commit) > 12 {
			v.Commit = v.Commit[:12]
		}
		if v.Commit != "" && dirty {
			v.Commit += "-dirty"
		}
	}
	return v
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the agentcron version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			v := buildVersion()
			if jsonOut {
				printJSON(v)
				return
			}
			fmt.Printf("agentcron %s", v.Version)
			if v.Commit != "" {
				fmt.Printf(" (%s)", v.Commit)
			}
			fmt.Printf(" %s %s\n", v.GoVersion, v.Platform)
		},
	}
}
