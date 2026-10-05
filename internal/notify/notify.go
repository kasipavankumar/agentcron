// Package notify delivers notifications. Every notification is appended to
// <home>/notifications.jsonl; it is also pushed to ntfy when a topic is set.
package notify

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kasipavankumar/agentcron/internal/config"
	"github.com/kasipavankumar/agentcron/internal/fsutil"
)

// Notification is one message to the user.
type Notification struct {
	Time     time.Time `json:"time"`
	Job      string    `json:"job,omitempty"`
	RunID    string    `json:"run_id,omitempty"`
	Status   string    `json:"status,omitempty"`
	Title    string    `json:"title"`
	Message  string    `json:"message"`
	Priority int       `json:"priority"` // ntfy priority 1-5
	Tags     []string  `json:"tags,omitempty"`
	// Delivery results, filled in by Send.
	Channels []string `json:"channels,omitempty"`
	Error    string   `json:"error,omitempty"`
}

var client = &http.Client{Timeout: 15 * time.Second}

// Send delivers n and logs it. Delivery errors are recorded and returned but
// should never fail the caller's real work.
func Send(cfg *config.Config, n Notification) error {
	if n.Time.IsZero() {
		n.Time = time.Now()
	}
	if n.Priority == 0 {
		n.Priority = 3
	}
	var err error
	if cfg.Notify.Ntfy.Topic != "" {
		if err = sendNtfy(cfg.Notify.Ntfy, n); err == nil {
			n.Channels = append(n.Channels, "ntfy")
		} else {
			n.Error = err.Error()
		}
	}
	if logErr := fsutil.AppendJSONLine(config.NotificationsLog(), n); logErr != nil && err == nil {
		err = logErr
	}
	return err
}

func sendNtfy(c config.NtfyConfig, n Notification) error {
	url := strings.TrimRight(c.Server, "/") + "/" + c.Topic
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(n.Message))
	if err != nil {
		return err
	}
	// ntfy reads metadata from headers; header values must be ASCII-safe.
	req.Header.Set("Title", asciiHeader(n.Title))
	req.Header.Set("Priority", fmt.Sprint(n.Priority))
	if len(n.Tags) > 0 {
		req.Header.Set("Tags", strings.Join(n.Tags, ","))
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("ntfy: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("ntfy: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return nil
}

func asciiHeader(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		} else if r == '\n' || r == '\t' {
			b.WriteByte(' ')
		}
	}
	return b.String()
}
