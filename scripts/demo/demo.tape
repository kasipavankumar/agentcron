# Records docs/dash.gif, the README demo of `agentcron dash`.
#
#   vhs scripts/demo/demo.tape        # run from the repository root
#
# Needs vhs (https://github.com/charmbracelet/vhs), go and python3. It runs
# against a throwaway AGENTCRON_HOME with a fake `claude` (scripts/demo), so it
# never touches ~/.agent-cron and spends no tokens.

Output docs/dash.gif

Require go
Require python3

Set Shell "bash"
Set FontSize 16
Set Width 1440
Set Height 860
Set Padding 20
Set TypingSpeed 55ms
# A low frame rate keeps playback at real speed: at the default rate vhs
# can't capture fast enough at this size and the GIF plays back too fast.
Set Framerate 10

# Build the binary, create six jobs with a few weeks of history, start a daemon.
Hide
Type `eval "$(python3 scripts/demo/setup.py)" && clear`
Enter
Wait@2m
Show

Type "agentcron dash"
Sleep 500ms
Enter
Sleep 4s

# The job that needs attention is listed first: read its last run, then its state.
Enter
Sleep 3.5s
Type "q"
Sleep 800ms
Type "s"
Sleep 3s
Type "q"
Sleep 1s

# Move to pr-sweeper, leave it a note, and run it now.
Down@600ms 4
Sleep 1.5s
Type "n"
Sleep 600ms
Type "ignore PR #812, it's a draft"
Sleep 700ms
Enter
Sleep 1.5s
Type "r"
Sleep 10s

# Filter to one project, then quit.
Type "/"
Sleep 400ms
Type "api"
Sleep 2s
Escape
Sleep 1s
Type "q"
Sleep 600ms

Hide
Type `kill "$(cat "$DEMO_DIR/daemon.pid")"; rm -rf "$DEMO_DIR"`
Enter
Sleep 500ms
