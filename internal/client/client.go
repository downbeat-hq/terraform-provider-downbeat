// Package client is a small client for the Downbeat REST API
// (https://app.downbeat.sh/docs/api), covering what the provider manages.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the hosted Downbeat service.
const DefaultBaseURL = "https://app.downbeat.sh"

// Client calls the API with one key.
type Client struct {
	BaseURL   string
	APIKey    string
	UserAgent string
	HTTP      *http.Client
}

// New returns a client for baseURL (DefaultBaseURL when empty).
func New(baseURL, apiKey, userAgent string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		BaseURL:   strings.TrimRight(baseURL, "/"),
		APIKey:    apiKey,
		UserAgent: userAgent,
		HTTP:      &http.Client{Timeout: 30 * time.Second},
	}
}

// Error is an answer the API refused.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("downbeat API: %d %s: %s", e.Status, http.StatusText(e.Status), e.Message)
}

// IsNotFound reports whether err is a 404 from the API.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// do sends in as JSON (when not nil) and decodes the answer into out (when
// not nil). It retries 429 and 5xx answers a few times, with backoff.
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			wait := time.Duration(1<<attempt) * 500 * time.Millisecond
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
		req.Header.Set("Accept", "application/json")
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.UserAgent != "" {
			req.Header.Set("User-Agent", c.UserAgent)
		}
		res, err := c.HTTP.Do(req)
		if err != nil {
			lastErr = err
			if method == http.MethodGet {
				continue
			}
			return err
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		if err != nil {
			return err
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			if out == nil || len(data) == 0 {
				return nil
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("downbeat API: decoding %s %s: %w", method, path, err)
			}
			return nil
		}
		apiErr := &Error{Status: res.StatusCode, Message: strings.TrimSpace(string(data))}
		var eb struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &eb) == nil && eb.Error != "" {
			apiErr.Message = eb.Error
		}
		lastErr = apiErr
		// Only retry what is safe to repeat: rate limits, and server
		// errors on reads and deletes.
		if res.StatusCode == http.StatusTooManyRequests ||
			(res.StatusCode >= 500 && (method == http.MethodGet || method == http.MethodDelete)) {
			continue
		}
		return apiErr
	}
	return lastErr
}

// ---- account ----

// Me is who the key acts as.
type Me struct {
	Account          string `json:"account"`
	Role             string `json:"role"`
	Kind             string `json:"kind"`
	Email            string `json:"email,omitempty"`
	ServiceAccountID string `json:"service_account_id,omitempty"`
	ServiceAccount   string `json:"service_account,omitempty"`
	KeyID            string `json:"key_id,omitempty"`
}

func (c *Client) Me(ctx context.Context) (Me, error) {
	var m Me
	err := c.do(ctx, http.MethodGet, "/api/v1/me", nil, &m)
	return m, err
}

// ---- checks ----

// Kubernetes is set on checks the Kubernetes agent made.
type Kubernetes struct {
	Cluster   string `json:"cluster"`
	ClusterID string `json:"cluster_id"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// Assertion is a rule on a value the job reports with its success pings.
type Assertion struct {
	Metric string  `json:"metric"`
	Op     string  `json:"op"`
	Value  float64 `json:"value"`
}

// Check is a check as the API returns it.
type Check struct {
	ID                string      `json:"id"`
	Name              string      `json:"name"`
	Status            string      `json:"status"`
	PingURL           string      `json:"ping_url"`
	Cron              string      `json:"cron,omitempty"`
	IntervalSeconds   int64       `json:"interval_seconds,omitempty"`
	TimeZone          string      `json:"time_zone"`
	GraceSeconds      int64       `json:"grace_seconds"`
	MaxRuntimeSeconds int64       `json:"max_runtime_seconds,omitempty"`
	HeartbeatSeconds  int64       `json:"heartbeat_seconds,omitempty"`
	Assertions        []Assertion `json:"assertions"`
	AlertEmails       []string    `json:"alert_emails"`
	ChannelIDs        []int64     `json:"channel_ids"`
	LastPingAt        *time.Time  `json:"last_ping_at"`
	RunStartedAt      *time.Time  `json:"run_started_at"`
	NextDeadline      *time.Time  `json:"next_deadline"`
	CreatedAt         time.Time   `json:"created_at"`
	Kubernetes        *Kubernetes `json:"kubernetes,omitempty"`
}

// NewCheck is the body that creates a check.
type NewCheck struct {
	Name              string      `json:"name"`
	Cron              string      `json:"cron,omitempty"`
	IntervalSeconds   int64       `json:"interval_seconds,omitempty"`
	TimeZone          string      `json:"time_zone,omitempty"`
	GraceSeconds      *int64      `json:"grace_seconds,omitempty"`
	MaxRuntimeSeconds int64       `json:"max_runtime_seconds,omitempty"`
	HeartbeatSeconds  int64       `json:"heartbeat_seconds,omitempty"`
	Assertions        []Assertion `json:"assertions"`
	AlertEmails       []string    `json:"alert_emails"`
	ChannelIDs        []int64     `json:"channel_ids"`
}

// CheckPatch changes the fields that are set.
type CheckPatch struct {
	Name              *string      `json:"name,omitempty"`
	Cron              *string      `json:"cron,omitempty"`
	IntervalSeconds   *int64       `json:"interval_seconds,omitempty"`
	TimeZone          *string      `json:"time_zone,omitempty"`
	GraceSeconds      *int64       `json:"grace_seconds,omitempty"`
	MaxRuntimeSeconds *int64       `json:"max_runtime_seconds,omitempty"`
	HeartbeatSeconds  *int64       `json:"heartbeat_seconds,omitempty"`
	Assertions        *[]Assertion `json:"assertions,omitempty"`
	AlertEmails       *[]string    `json:"alert_emails,omitempty"`
	ChannelIDs        *[]int64     `json:"channel_ids,omitempty"`
}

func (c *Client) ListChecks(ctx context.Context) ([]Check, error) {
	var out struct {
		Checks []Check `json:"checks"`
	}
	err := c.do(ctx, http.MethodGet, "/api/v1/checks", nil, &out)
	return out.Checks, err
}

func (c *Client) GetCheck(ctx context.Context, id string) (Check, error) {
	var ch Check
	err := c.do(ctx, http.MethodGet, "/api/v1/checks/"+url.PathEscape(id), nil, &ch)
	return ch, err
}

func (c *Client) CreateCheck(ctx context.Context, in NewCheck) (Check, error) {
	var ch Check
	err := c.do(ctx, http.MethodPost, "/api/v1/checks", in, &ch)
	return ch, err
}

func (c *Client) UpdateCheck(ctx context.Context, id string, in CheckPatch) (Check, error) {
	var ch Check
	err := c.do(ctx, http.MethodPatch, "/api/v1/checks/"+url.PathEscape(id), in, &ch)
	return ch, err
}

// SetPaused pauses or resumes a check.
func (c *Client) SetPaused(ctx context.Context, id string, paused bool) (Check, error) {
	op := "/resume"
	if paused {
		op = "/pause"
	}
	var ch Check
	err := c.do(ctx, http.MethodPost, "/api/v1/checks/"+url.PathEscape(id)+op, nil, &ch)
	return ch, err
}

func (c *Client) DeleteCheck(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/checks/"+url.PathEscape(id), nil, nil)
}

// ---- alert channels ----

// Channel is a Slack, Telegram, ntfy, Pushover or webhook channel.
type Channel struct {
	ID            int64  `json:"id"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Target        string `json:"target"`
	SigningSecret string `json:"signing_secret,omitempty"`
	// Alerts also carry the link to the run and the end of its output.
	IncludeRunDetails bool      `json:"include_run_details"`
	LastError         *string   `json:"last_error"`
	Checks            int       `json:"checks"`
	CreatedAt         time.Time `json:"created_at"`
}

// NewChannel is the body that adds a Slack, webhook, ntfy or Pushover
// channel.
type NewChannel struct {
	Kind              string `json:"kind"`
	URL               string `json:"url,omitempty"`
	UserKey           string `json:"user_key,omitempty"`
	Token             string `json:"token,omitempty"`
	Name              string `json:"name,omitempty"`
	IncludeRunDetails bool   `json:"include_run_details,omitempty"`
}

// ChannelPatch changes the fields that are set. The API refuses an empty one.
type ChannelPatch struct {
	Name              *string `json:"name,omitempty"`
	IncludeRunDetails *bool   `json:"include_run_details,omitempty"`
}

func (c *Client) ListChannels(ctx context.Context) ([]Channel, error) {
	var out struct {
		Channels []Channel `json:"channels"`
	}
	err := c.do(ctx, http.MethodGet, "/api/v1/channels", nil, &out)
	return out.Channels, err
}

func (c *Client) GetChannel(ctx context.Context, id int64) (Channel, error) {
	var ch Channel
	err := c.do(ctx, http.MethodGet, "/api/v1/channels/"+strconv.FormatInt(id, 10), nil, &ch)
	return ch, err
}

func (c *Client) CreateChannel(ctx context.Context, in NewChannel) (Channel, error) {
	var ch Channel
	err := c.do(ctx, http.MethodPost, "/api/v1/channels", in, &ch)
	return ch, err
}

func (c *Client) UpdateChannel(ctx context.Context, id int64, in ChannelPatch) (Channel, error) {
	var ch Channel
	err := c.do(ctx, http.MethodPatch, "/api/v1/channels/"+strconv.FormatInt(id, 10), in, &ch)
	return ch, err
}

func (c *Client) DeleteChannel(ctx context.Context, id int64) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/channels/"+strconv.FormatInt(id, 10), nil, nil)
}

// ---- service accounts and keys ----

// Key is an API key, without its secret.
type Key struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Role      string     `json:"role"`
	Prefix    string     `json:"prefix"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at"`
}

// CreatedKey is a new key with its secret, shown only once.
type CreatedKey struct {
	Key
	Secret string `json:"secret"`
}

// ServiceAccount is a non-human member of the account.
type ServiceAccount struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	Keys      []Key     `json:"keys"`
}

func (c *Client) ListServiceAccounts(ctx context.Context) ([]ServiceAccount, error) {
	var out struct {
		ServiceAccounts []ServiceAccount `json:"service_accounts"`
	}
	err := c.do(ctx, http.MethodGet, "/api/v1/service-accounts", nil, &out)
	return out.ServiceAccounts, err
}

func (c *Client) GetServiceAccount(ctx context.Context, id string) (ServiceAccount, error) {
	var sa ServiceAccount
	err := c.do(ctx, http.MethodGet, "/api/v1/service-accounts/"+url.PathEscape(id), nil, &sa)
	return sa, err
}

func (c *Client) CreateServiceAccount(ctx context.Context, name, role string) (ServiceAccount, error) {
	var sa ServiceAccount
	err := c.do(ctx, http.MethodPost, "/api/v1/service-accounts", map[string]string{"name": name, "role": role}, &sa)
	return sa, err
}

// UpdateServiceAccount changes the fields that are not nil.
func (c *Client) UpdateServiceAccount(ctx context.Context, id string, name, role *string) (ServiceAccount, error) {
	body := map[string]string{}
	if name != nil {
		body["name"] = *name
	}
	if role != nil {
		body["role"] = *role
	}
	var sa ServiceAccount
	err := c.do(ctx, http.MethodPatch, "/api/v1/service-accounts/"+url.PathEscape(id), body, &sa)
	return sa, err
}

func (c *Client) DeleteServiceAccount(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/service-accounts/"+url.PathEscape(id), nil, nil)
}

// CreateKey makes a key; role may be empty for the service account's role.
func (c *Client) CreateKey(ctx context.Context, serviceAccountID, name, role string) (CreatedKey, error) {
	body := map[string]string{"name": name}
	if role != "" {
		body["role"] = role
	}
	var k CreatedKey
	err := c.do(ctx, http.MethodPost, "/api/v1/service-accounts/"+url.PathEscape(serviceAccountID)+"/keys", body, &k)
	return k, err
}

func (c *Client) RevokeKey(ctx context.Context, serviceAccountID, keyID string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/service-accounts/"+url.PathEscape(serviceAccountID)+"/keys/"+url.PathEscape(keyID), nil, nil)
}

// ---- maintenance windows ----

// Window is a maintenance window: alerts are held back while it is active.
type Window struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
	State     string    `json:"state"`
	AllChecks bool      `json:"all_checks"`
	CheckIDs  []string  `json:"check_ids"`
	CreatedAt time.Time `json:"created_at"`
}

// NewWindow is the body that creates a window.
type NewWindow struct {
	Name      string    `json:"name"`
	StartsAt  time.Time `json:"starts_at"`
	EndsAt    time.Time `json:"ends_at"`
	AllChecks bool      `json:"all_checks"`
	CheckIDs  []string  `json:"check_ids"`
}

// WindowPatch changes the fields that are set.
type WindowPatch struct {
	Name      *string    `json:"name,omitempty"`
	StartsAt  *time.Time `json:"starts_at,omitempty"`
	EndsAt    *time.Time `json:"ends_at,omitempty"`
	AllChecks *bool      `json:"all_checks,omitempty"`
	CheckIDs  *[]string  `json:"check_ids,omitempty"`
}

func (c *Client) GetWindow(ctx context.Context, id string) (Window, error) {
	var w Window
	err := c.do(ctx, http.MethodGet, "/api/v1/maintenance/"+url.PathEscape(id), nil, &w)
	return w, err
}

func (c *Client) CreateWindow(ctx context.Context, in NewWindow) (Window, error) {
	var w Window
	err := c.do(ctx, http.MethodPost, "/api/v1/maintenance", in, &w)
	return w, err
}

func (c *Client) UpdateWindow(ctx context.Context, id string, in WindowPatch) (Window, error) {
	var w Window
	err := c.do(ctx, http.MethodPatch, "/api/v1/maintenance/"+url.PathEscape(id), in, &w)
	return w, err
}

func (c *Client) EndWindow(ctx context.Context, id string) (Window, error) {
	var w Window
	err := c.do(ctx, http.MethodPost, "/api/v1/maintenance/"+url.PathEscape(id)+"/end", nil, &w)
	return w, err
}

func (c *Client) DeleteWindow(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/maintenance/"+url.PathEscape(id), nil, nil)
}
