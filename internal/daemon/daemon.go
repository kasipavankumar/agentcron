// Package daemon is the scheduler loop. Once a second it checks every
// enabled job's schedule and starts due runs as detached `agentcron run`
// processes, so runs survive a daemon restart.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
	"github.com/kasipavankumar/agentcron/internal/job"
	"github.com/kasipavankumar/agentcron/internal/lockfile"
	"github.com/kasipavankumar/agentcron/internal/sched"
)

// Info is <home>/daemon.json.
type Info struct {
	PID         int        `json:"pid"`
	StartedAt   time.Time  `json:"started_at"`
	HeartbeatAt time.Time  `json:"heartbeat_at"`
	Version     string     `json:"version"`
	StoppedAt   *time.Time `json:"stopped_at,omitempty"`
}

// ReadInfo returns the daemon's last written info and whether it is alive.
func ReadInfo() (*Info, bool) {
	data, err := os.ReadFile(config.DaemonStatePath())
	if err != nil {
		return nil, false
	}
	var in Info
	if json.Unmarshal(data, &in) != nil {
		return nil, false
	}
	alive := in.StoppedAt == nil && lockfile.IsLocked(config.DaemonLockPath()) && syscall.Kill(in.PID, 0) == nil
	return &in, alive
}

const (
	tick         = time.Second
	rescanEvery  = 5 * time.Second
	heartbeatInt = 30 * time.Second
)

type daemon struct {
	log     *log.Logger
	exe     string
	cfg     *config.Config
	jobs    []*job.Job
	mu      sync.Mutex
	running map[string]int // job ID -> pid
	// last message logged per job, to avoid repeating it every second
	noted map[string]string
}

// Run blocks until ctx is cancelled. Runs in progress are left running.
func Run(ctx context.Context, version string) error {
	lock, err := lockfile.TryLock(config.DaemonLockPath())
	if errors.Is(err, lockfile.ErrLocked) {
		return errors.New("another agentcron daemon is already running")
	}
	if err != nil {
		return err
	}
	defer lock.Unlock()

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	d := &daemon{
		log:     log.New(os.Stderr, "", log.LstdFlags),
		exe:     exe,
		running: map[string]int{},
		noted:   map[string]string{},
	}
	info := Info{PID: os.Getpid(), StartedAt: time.Now(), Version: version}
	writeInfo := func() {
		info.HeartbeatAt = time.Now()
		if err := fsutil.WriteJSONAtomic(config.DaemonStatePath(), info); err != nil {
			d.log.Printf("write daemon.json: %v", err)
		}
	}
	writeInfo()
	d.rescan()
	d.log.Printf("agentcron daemon %s started (pid %d, home %s, %d jobs)", version, info.PID, config.Home(), len(d.jobs))

	t := time.NewTicker(tick)
	defer t.Stop()
	lastScan, lastBeat := time.Now(), time.Now()
	for {
		select {
		case <-ctx.Done():
			now := time.Now()
			info.StoppedAt = &now
			writeInfo()
			d.mu.Lock()
			n := len(d.running)
			d.mu.Unlock()
			d.log.Printf("daemon stopping; %d run(s) in progress continue in the background", n)
			return nil
		case now := <-t.C:
			if now.Sub(lastScan) >= rescanEvery {
				d.rescan()
				lastScan = now
			}
			d.tick(now)
			if now.Sub(lastBeat) >= heartbeatInt {
				writeInfo()
				lastBeat = now
			}
		}
	}
}

// rescan reloads config and job definitions from disk.
func (d *daemon) rescan() {
	cfg, err := config.Load()
	if err != nil {
		d.note("config", "cannot load config, keeping previous: "+err.Error())
		if d.cfg == nil {
			d.cfg = config.Defaults()
		}
	} else {
		d.cfg = cfg
		d.note("config", "")
	}
	jobs, errs := job.LoadAll(config.JobsDir())
	for _, e := range errs {
		d.note(e.Dir, fmt.Sprintf("cannot load job: %v", e.Err))
	}
	d.jobs = jobs
}

func (d *daemon) tick(now time.Time) {
	for _, j := range d.jobs {
		if !j.Enabled {
			continue
		}
		s, err := j.ParsedSchedule()
		if err == nil {
			err = j.Validate()
		}
		if err != nil {
			d.note(j.ID, "invalid job, not scheduling: "+err.Error())
			continue
		}
		st, err := sched.LoadState(j.SchedPath())
		if err != nil {
			d.note(j.ID, "cannot read sched.json: "+err.Error())
			continue
		}
		dec := sched.Decide(s, j.Anchor(st.LastScheduled), now, j.Catchup)
		switch {
		case dec.Advance:
			st.LastScheduled = dec.ScheduledFor
			st.LastNote = fmt.Sprintf("skipped %d missed run(s) (catchup: skip)", dec.Missed)
			d.save(j, st)
			d.log.Printf("%s: %s", j.ID, st.LastNote)
		case dec.Fire:
			d.fire(j, st, dec, now)
		}
	}
}

func (d *daemon) fire(j *job.Job, st sched.State, dec sched.Decision, now time.Time) {
	d.mu.Lock()
	_, busy := d.running[j.ID]
	active := len(d.running)
	d.mu.Unlock()

	// Like systemd timers: a fire that comes due while the previous run is
	// still going is skipped, not queued.
	if busy || lockfile.IsLocked(j.LockPath()) {
		st.LastScheduled = dec.ScheduledFor
		st.LastNote = "skipped: previous run still in progress"
		d.save(j, st)
		d.log.Printf("%s: fire at %s skipped, previous run still in progress", j.ID, dec.ScheduledFor.Format(time.RFC3339))
		return
	}
	if active >= d.cfg.MaxConcurrent {
		d.note(j.ID, fmt.Sprintf("due, waiting for a free slot (max_concurrent=%d)", d.cfg.MaxConcurrent))
		return // stays due; fires when a slot frees up
	}

	st.LastScheduled = dec.ScheduledFor
	st.LastFired = now
	st.LastNote = ""
	if dec.Late || dec.Missed > 0 {
		st.LastNote = fmt.Sprintf("catch-up run covering %d missed fire(s)", dec.Missed)
	}
	if !d.save(j, st) {
		return // don't run if we can't record it, or we'd fire every second
	}

	logf, err := os.OpenFile(filepath.Join(config.Home(), "runner.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		d.log.Printf("%s: open runner.log: %v", j.ID, err)
		return
	}
	cmd := exec.Command(d.exe, "run", j.ID, "--trigger", "schedule", "--scheduled-for", dec.ScheduledFor.Format(time.RFC3339))
	// Own session: the run outlives a daemon restart, and its output goes to
	// a file rather than our stdout, which may be a pipe that closes.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		logf.Close()
		d.log.Printf("%s: start run: %v", j.ID, err)
		return
	}
	logf.Close()
	pid := cmd.Process.Pid
	d.mu.Lock()
	d.running[j.ID] = pid
	d.mu.Unlock()
	d.note(j.ID, "")
	msg := "started run"
	if st.LastNote != "" {
		msg += ", " + st.LastNote
	}
	d.log.Printf("%s: %s for %s (pid %d)", j.ID, msg, dec.ScheduledFor.Format(time.RFC3339), pid)

	go func() {
		err := cmd.Wait()
		d.mu.Lock()
		delete(d.running, j.ID)
		d.mu.Unlock()
		code := 0
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		}
		d.log.Printf("%s: run finished (pid %d, exit %d)", j.ID, pid, code)
	}()
}

func (d *daemon) save(j *job.Job, st sched.State) bool {
	if err := sched.SaveState(j.SchedPath(), st); err != nil {
		d.note(j.ID, "cannot write sched.json: "+err.Error())
		return false
	}
	return true
}

// note logs msg for key only when it changes; "" clears it.
func (d *daemon) note(key, msg string) {
	if d.noted[key] == msg {
		return
	}
	d.noted[key] = msg
	if msg != "" {
		d.log.Printf("%s: %s", key, msg)
	}
}
