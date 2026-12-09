package gitea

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

// Client is a client for the Gitea REST API (/api/v1).
// The token is never included in logs or error messages.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// NewClient creates a Gitea client. baseURL example: http://gitea.example.internal:3000
func NewClient(baseURL, token string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: timeout},
	}
}

func (c *Client) apiURL(path string, q url.Values) string {
	u := c.baseURL + "/api/v1" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiURL(path, q), rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "token "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("gitea: request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{StatusCode: resp.StatusCode, Method: method, Path: path,
			Body: truncate(string(raw), 500)}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("gitea: cannot parse the response: %w", err)
		}
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// APIError is an error from the Gitea API.
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("gitea: %s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

// IsNotFound reports whether the error is a 404.
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == http.StatusNotFound
}

// IsRetryable reports whether the error should be retried.
func IsRetryable(err error) bool {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.StatusCode >= 500 || ae.StatusCode == http.StatusTooManyRequests ||
			ae.StatusCode == http.StatusBadRequest || ae.StatusCode == http.StatusConflict
	}
	// transport errors are retryable
	return true
}

type apiIssue struct {
	Number  int        `json:"number"`
	HTMLURL string     `json:"html_url"`
	Title   string     `json:"title"`
	Labels  []apiLabel `json:"labels"`
	State   string     `json:"state"`
}

type apiLabel struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

// Ping verifies that authenticated API calls work.
func (c *Client) Ping(ctx context.Context) error {
	var user map[string]any
	if err := c.do(ctx, http.MethodGet, "/user", nil, nil, &user); err != nil {
		return err
	}
	if _, ok := user["login"]; !ok {
		return fmt.Errorf("gitea: /user response has no login")
	}
	return nil
}

// FindIssueByMarker finds an existing issue by its internal task ID marker.
func (c *Client) FindIssueByMarker(ctx context.Context, owner, repo, marker string) (*Ticket, error) {
	q := url.Values{}
	q.Set("state", "all")
	q.Set("q", marker)
	q.Set("type", "issues")
	q.Set("limit", "20")
	var issues []apiIssue
	if err := c.do(ctx, http.MethodGet, "/repos/"+owner+"/"+repo+"/issues", q, nil, &issues); err != nil {
		return nil, err
	}
	for _, is := range issues {
		var detail apiIssue
		if err := c.do(ctx, http.MethodGet, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(is.Number), nil, nil, &detail); err != nil {
			continue
		}
		// also check the body to avoid false positives
		if issueBodyContains(ctx, c, owner, repo, is.Number, marker) {
			return &Ticket{Number: is.Number, URL: is.HTMLURL}, nil
		}
	}
	return nil, nil
}

func issueBodyContains(ctx context.Context, c *Client, owner, repo string, number int, marker string) bool {
	var detail struct {
		Body string `json:"body"`
	}
	if err := c.do(ctx, http.MethodGet, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number), nil, nil, &detail); err != nil {
		return false
	}
	return strings.Contains(detail.Body, marker)
}

// CreateIssue creates an issue, returning the existing one if the marker is present.
func (c *Client) CreateIssue(ctx context.Context, req CreateIssueRequest) (*Ticket, error) {
	if existing, err := c.FindIssueByMarker(ctx, req.Owner, req.Repo, req.DedupKey); err != nil {
		return nil, err
	} else if existing != nil {
		return existing, nil
	}
	body := map[string]any{
		"title": req.Title,
		"body":  req.Body,
	}
	if len(req.Labels) > 0 {
		body["labels"] = req.Labels
	}
	var issue apiIssue
	if err := c.do(ctx, http.MethodPost, "/repos/"+req.Owner+"/"+req.Repo+"/issues", nil, body, &issue); err != nil {
		return nil, err
	}
	return &Ticket{Number: issue.Number, URL: issue.HTMLURL}, nil
}

// AddComment adds a comment unless one already contains dedupKey.
func (c *Client) AddComment(ctx context.Context, owner, repo string, number int, bodyText, dedupKey string) error {
	if dedupKey != "" {
		var comments []struct {
			Body string `json:"body"`
		}
		if err := c.do(ctx, http.MethodGet,
			"/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number)+"/comments",
			url.Values{"limit": []string{"100"}}, nil, &comments); err == nil {
			for _, cm := range comments {
				if strings.Contains(cm.Body, dedupKey) {
					return nil // already applied
				}
			}
		}
	}
	if dedupKey != "" {
		bodyText += "\n\n<!-- " + dedupKey + " -->"
	}
	return c.do(ctx, http.MethodPost, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number)+"/comments",
		nil, map[string]string{"body": bodyText}, nil)
}

// ensureLabel creates the label if missing; existing labels are untouched.
func (c *Client) ensureLabel(ctx context.Context, owner, repo, name string) error {
	var label apiLabel
	err := c.do(ctx, http.MethodGet, "/repos/"+owner+"/"+repo+"/labels/"+url.PathEscape(name), nil, nil, &label)
	if err == nil {
		return nil // already exists
	}
	if !IsNotFound(err) {
		return err
	}
	return c.do(ctx, http.MethodPost, "/repos/"+owner+"/"+repo+"/labels", nil,
		map[string]string{"name": name, "color": "ededed"}, nil)
}

// SetLabels replaces the issue labels with the given set (never deletes the issue).
func (c *Client) SetLabels(ctx context.Context, owner, repo string, number int, labels []string) error {
	for _, l := range labels {
		if err := c.ensureLabel(ctx, owner, repo, l); err != nil {
			return err
		}
	}
	return c.do(ctx, http.MethodPut, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number)+"/labels",
		nil, map[string]any{"labels": labels}, nil)
}

// CloseIssue closes the issue; it is a no-op if already closed.
func (c *Client) CloseIssue(ctx context.Context, owner, repo string, number int) error {
	return c.do(ctx, http.MethodPatch, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number),
		nil, map[string]string{"state": "closed"}, nil)
}

// UpdateIssueBody updates the issue body.
func (c *Client) UpdateIssueBody(ctx context.Context, owner, repo string, number int, bodyText string) error {
	return c.do(ctx, http.MethodPatch, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number),
		nil, map[string]string{"body": bodyText}, nil)
}

// GetIssueState returns the issue state.
func (c *Client) GetIssueState(ctx context.Context, owner, repo string, number int) (string, error) {
	var issue apiIssue
	if err := c.do(ctx, http.MethodGet, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number), nil, nil, &issue); err != nil {
		return "", err
	}
	return issue.State, nil
}
