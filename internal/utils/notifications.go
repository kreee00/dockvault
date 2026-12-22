package utils

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// WebhookPayload is the JSON body POSTed to a job's webhook URL on backup
// completion or error. The field names are generic on purpose so the same
// payload is usable as-is by Slack (via a formatter step), Discord, or an
// n8n workflow trigger. A Google Chat URL gets a formatted chat message
// instead - see IsGoogleChatURL.
type WebhookPayload struct {
	Job       string    `json:"job"`
	Status    string    `json:"status"` // "success" | "failure"
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
	SizeBytes int64     `json:"size_bytes,omitempty"`
	Elapsed   string    `json:"elapsed,omitempty"`
}

// googleChatMaxText stays under Google Chat's 4096-character limit for a
// message's text field.
const googleChatMaxText = 4000

// IsGoogleChatURL reports whether rawURL is a Google Chat incoming
// webhook. Google Chat rejects arbitrary JSON (HTTP 400), so these URLs
// get a {"text": ...} message rather than the generic payload.
func IsGoogleChatURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && strings.EqualFold(u.Host, "chat.googleapis.com")
}

// SendWebhook POSTs payload to url: as a formatted chat message for a
// Google Chat URL, as JSON otherwise. Failures are returned, not
// swallowed - callers should log-and-continue rather than fail the backup
// job over a notification error.
func SendWebhook(ctx context.Context, url string, payload WebhookPayload) error {
	if url == "" {
		return nil
	}
	if IsGoogleChatURL(url) {
		icon := "✅"
		if payload.Status != "success" {
			icon = "❌"
		}
		return postJSON(ctx, url, googleChatMessage{Text: truncate(fmt.Sprintf("%s *%s*: %s", icon, payload.Job, payload.Message), googleChatMaxText)})
	}
	return postJSON(ctx, url, payload)
}

// RunSummary describes one `dockvault backup` run on one host, sent once
// per run to config.json's summary_webhook_url.
type RunSummary struct {
	Host        string        `json:"host"`
	Environment string        `json:"environment"`
	Started     time.Time     `json:"started"`
	Elapsed     time.Duration `json:"-"`
	ElapsedText string        `json:"elapsed"`
	LocalCopies bool          `json:"local_copies"`
	Succeeded   int           `json:"succeeded"`
	Failed      int           `json:"failed"`
	Jobs        []JobSummary  `json:"jobs"`
}

// JobSummary is one job's line in a RunSummary.
type JobSummary struct {
	Name      string `json:"name"`
	Status    string `json:"status"` // "success" | "failure"
	File      string `json:"file,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	Elapsed   string `json:"elapsed"`
	Local     bool   `json:"local_copy"`
	Error     string `json:"error,omitempty"`
}

// SendRunSummary POSTs s to url: a formatted chat message for Google
// Chat, the RunSummary as JSON for anything else.
func SendRunSummary(ctx context.Context, url string, s RunSummary) error {
	if url == "" {
		return nil
	}
	s.ElapsedText = s.Elapsed.Round(time.Second).String()
	if IsGoogleChatURL(url) {
		return postJSON(ctx, url, googleChatMessage{Text: FormatRunSummaryText(s)})
	}
	return postJSON(ctx, url, s)
}

// FormatRunSummaryText renders s as a Google Chat message (Chat's own
// lightweight markup: *bold*, `code`). Kept under Chat's length limit:
// failure messages are shortened first, then the whole text is cut.
func FormatRunSummaryText(s RunSummary) string {
	var b strings.Builder
	headIcon := "✅"
	if s.Failed > 0 {
		headIcon = "⚠️"
	}
	env := ""
	if s.Environment != "" {
		env = " (" + s.Environment + ")"
	}
	fmt.Fprintf(&b, "%s *DockVault backup: %s*%s\n", headIcon, s.Host, env)
	fmt.Fprintf(&b, "%d/%d succeeded", s.Succeeded, s.Succeeded+s.Failed)
	if s.Failed > 0 {
		fmt.Fprintf(&b, ", *%d failed*", s.Failed)
	}
	local := "local copy kept"
	if !s.LocalCopies {
		local = "local copies off"
	}
	fmt.Fprintf(&b, " · %s · %s · %s\n\n", s.Elapsed.Round(time.Second), local, s.Started.Local().Format("2006-01-02 15:04"))

	for _, j := range s.Jobs {
		if j.Status == "success" {
			fmt.Fprintf(&b, "✅ `%s`: %s (%s)\n", j.Name, formatSize(j.SizeBytes), j.Elapsed)
		} else {
			fmt.Fprintf(&b, "❌ `%s`: %s\n", j.Name, truncate(firstLine(j.Error), 200))
		}
	}
	return truncate(strings.TrimRight(b.String(), "\n"), googleChatMaxText)
}

type googleChatMessage struct {
	Text string `json:"text"`
}

func postJSON(ctx context.Context, endpoint string, v interface{}) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		// *url.Error embeds the full URL, and webhook URLs carry their
		// secret (Google Chat's key/token) in the query string - report
		// only the underlying cause so the URL never reaches a log.
		if uerr, ok := err.(*url.Error); ok {
			err = uerr.Err
		}
		return fmt.Errorf("webhook request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// truncate cuts s to at most max runes, marking the cut with "…".
func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// formatSize mirrors backup.FormatBytes (not imported: internal/backup
// already imports this package).
func formatSize(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), []string{"KB", "MB", "GB", "TB"}[exp])
}
