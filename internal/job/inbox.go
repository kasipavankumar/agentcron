package job

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/lockfile"
)

// inbox.md has two writers (the CLI appends, the runner clears what a run
// consumed), so both sides take this lock around their read-modify-write.
func (j *Job) inboxLockPath() string { return filepath.Join(j.Dir, "inbox.lock") }

// AppendNote adds a timestamped message to inbox.md for the next run.
func (j *Job) AppendNote(msg string, now time.Time) error {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return fmt.Errorf("empty note")
	}
	l, err := lockfile.Acquire(j.inboxLockPath())
	if err != nil {
		return err
	}
	defer l.Unlock()

	cur, err := fsutil.ReadFileOr(j.InboxPath(), "")
	if err != nil {
		return err
	}
	lines := strings.Split(msg, "\n")
	entry := fmt.Sprintf("- [%s] %s\n", now.Format("2006-01-02 15:04"), lines[0])
	for _, l := range lines[1:] {
		entry += "  " + l + "\n"
	}
	if cur != "" && !strings.HasSuffix(cur, "\n") {
		cur += "\n"
	}
	return fsutil.WriteFileAtomic(j.InboxPath(), []byte(cur+entry), 0o644)
}

// ConsumeInbox removes the snapshot a run was given from the front of
// inbox.md, keeping any notes appended while the run was in progress. It
// reports false (and changes nothing) if the inbox was edited in a way that
// no longer starts with the snapshot.
func (j *Job) ConsumeInbox(snapshot string) (bool, error) {
	if snapshot == "" {
		return true, nil
	}
	l, err := lockfile.Acquire(j.inboxLockPath())
	if err != nil {
		return false, err
	}
	defer l.Unlock()

	cur, err := fsutil.ReadFileOr(j.InboxPath(), "")
	if err != nil {
		return false, err
	}
	if !strings.HasPrefix(cur, snapshot) {
		return false, nil
	}
	rest := strings.TrimLeft(cur[len(snapshot):], "\n")
	return true, fsutil.WriteFileAtomic(j.InboxPath(), []byte(rest), 0o644)
}
