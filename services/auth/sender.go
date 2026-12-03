package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/omarmaarouf18/core-framework/kit/obs"
	"github.com/omarmaarouf18/core-framework/kit/service"
)

// Sender delivers a one-time code.
type Sender interface {
	Send(ctx context.Context, dest, code string, ttl time.Duration) error
}

// LogSender prints codes to the log. Dev only: it is refused in production.
type LogSender struct {
	Channel string
	Log     *slog.Logger
}

// Send implements Sender.
func (l LogSender) Send(_ context.Context, dest, code string, ttl time.Duration) error {
	l.Log.Warn("DEV OTP (never enabled in production)", slog.String("channel", l.Channel), slog.String("to", dest),
		slog.String("code_dev_only", code), slog.Duration("ttl", ttl))
	return nil
}

var externalClient = &http.Client{Timeout: 10 * time.Second, Transport: obs.Transport(nil)}

// ResendSender sends email through the Resend HTTP API.
type ResendSender struct {
	APIKey string
	From   string
	URL    string // default https://api.resend.com/emails
}

// Send implements Sender.
func (r ResendSender) Send(ctx context.Context, dest, code string, ttl time.Duration) error {
	body, _ := json.Marshal(map[string]any{
		"from":    r.From,
		"to":      []string{dest},
		"subject": "Your sign-in code: " + code,
		"text":    fmt.Sprintf("Your sign-in code is %s. It expires in %d minutes. If you did not ask for it, ignore this email.", code, int(ttl.Minutes())),
	})
	u := r.URL
	if u == "" {
		u = "https://api.resend.com/emails"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.APIKey)
	req.Header.Set("Content-Type", "application/json")
	return doExternal(req, "resend")
}

// WebhookSender posts {"to","code","ttl_seconds"} to an SMS gateway of your
// choice (a small adapter for Twilio, Vonage, a local SMS provider, ...).
type WebhookSender struct {
	URL   string
	Token string
}

// Send implements Sender.
func (h WebhookSender) Send(ctx context.Context, dest, code string, ttl time.Duration) error {
	body, _ := json.Marshal(map[string]any{"to": dest, "code": code, "ttl_seconds": int(ttl.Seconds())})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	return doExternal(req, "sms webhook")
}

func doExternal(req *http.Request, name string) error {
	resp, err := externalClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s: HTTP %d", name, resp.StatusCode)
	}
	return nil
}

func emailSender(s *service.Service) Sender {
	env := s.Env
	switch p := env.String("EMAIL_PROVIDER", "log"); p {
	case "resend":
		key := env.Required("RESEND_API_KEY")
		from := env.Required("EMAIL_FROM")
		return ResendSender{APIKey: key, From: from}
	case "log":
		if !s.Config.Dev {
			env.Check(errors.New("config: EMAIL_PROVIDER=log is dev only; use resend"))
		}
		return LogSender{Channel: ChannelEmail, Log: s.Log}
	default:
		env.Check(fmt.Errorf("config: unknown EMAIL_PROVIDER %q", p))
		return nil
	}
}

func smsSender(s *service.Service) Sender {
	env := s.Env
	switch p := env.String("SMS_PROVIDER", "log"); p {
	case "webhook":
		raw := env.Required("SMS_WEBHOOK_URL")
		if u, err := url.Parse(raw); raw != "" && (err != nil || u.Scheme != "https") && !s.Config.Dev {
			env.Check(errors.New("config: SMS_WEBHOOK_URL must be https outside dev"))
		}
		return WebhookSender{URL: raw, Token: env.OptionalSecret("SMS_WEBHOOK_TOKEN")}
	case "log":
		if !s.Config.Dev {
			env.Check(errors.New("config: SMS_PROVIDER=log is dev only; use webhook"))
		}
		return LogSender{Channel: ChannelPhone, Log: s.Log}
	default:
		env.Check(fmt.Errorf("config: unknown SMS_PROVIDER %q", p))
		return nil
	}
}
