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

// Client は Gitea REST API (/api/v1) のクライアントです。
// トークンは Log や エラーメッセージに含めません。
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// NewClient は Gitea クライアントを生成します。baseURL は例: http://gitea.example.internal:3000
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
		return fmt.Errorf("gitea: 通信に失敗しました: %w", err)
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
			return fmt.Errorf("gitea: レスポンスを解析できません: %w", err)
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

// APIError は Gitea API のエラーです。
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("gitea: %s %s が %d を返しました: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

// IsNotFound は 404 かを返します。
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.StatusCode == http.StatusNotFound
}

// IsRetryable は再試行すべきエラーかを返します。
func IsRetryable(err error) bool {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.StatusCode >= 500 || ae.StatusCode == http.StatusTooManyRequests ||
			ae.StatusCode == http.StatusBadRequest || ae.StatusCode == http.StatusConflict
	}
	// 通信エラーは再試行可能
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

// IsAuthenticated は認証付き API 呼び出しが可能かを返します。
func (c *Client) Ping(ctx context.Context) error {
	var user map[string]any
	if err := c.do(ctx, http.MethodGet, "/user", nil, nil, &user); err != nil {
		return err
	}
	if _, ok := user["login"]; !ok {
		return fmt.Errorf("gitea: /user の応答に login がありません")
	}
	return nil
}

// FindIssueByMarker は Issue 本文中の内部タスクIDマーカーで既存 Issue を検索します。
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
		// 本文まで確認して誤検出を避ける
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

// CreateIssue は Issue を作成します。marker が本文に含まれていれば既存を返します。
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

// AddComment はコメントを追加します。既存コメントに dedupKey が含まれていれば追加しません。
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
					return nil // 既に反映済み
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

// ensureLabel はラベルが無ければ作成します。既存ラベルは変更しません。
func (c *Client) ensureLabel(ctx context.Context, owner, repo, name string) error {
	var label apiLabel
	err := c.do(ctx, http.MethodGet, "/repos/"+owner+"/"+repo+"/labels/"+url.PathEscape(name), nil, nil, &label)
	if err == nil {
		return nil // 既存
	}
	if !IsNotFound(err) {
		return err
	}
	return c.do(ctx, http.MethodPost, "/repos/"+owner+"/"+repo+"/labels", nil,
		map[string]string{"name": name, "color": "ededed"}, nil)
}

// SetLabels は Issue のラベルを指定集合にします(既存 Issue を削除はしません)。
func (c *Client) SetLabels(ctx context.Context, owner, repo string, number int, labels []string) error {
	for _, l := range labels {
		if err := c.ensureLabel(ctx, owner, repo, l); err != nil {
			return err
		}
	}
	return c.do(ctx, http.MethodPut, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number)+"/labels",
		nil, map[string]any{"labels": labels}, nil)
}

// CloseIssue は Issue をクローズします。既に閉じていれば何もしません。
func (c *Client) CloseIssue(ctx context.Context, owner, repo string, number int) error {
	return c.do(ctx, http.MethodPatch, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number),
		nil, map[string]string{"state": "closed"}, nil)
}

// UpdateIssueBody は Issue 本文を更新します(状態ラベル更新用)。
func (c *Client) UpdateIssueBody(ctx context.Context, owner, repo string, number int, bodyText string) error {
	return c.do(ctx, http.MethodPatch, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number),
		nil, map[string]string{"body": bodyText}, nil)
}

// GetIssueState は Issue の状態を返します。
func (c *Client) GetIssueState(ctx context.Context, owner, repo string, number int) (string, error) {
	var issue apiIssue
	if err := c.do(ctx, http.MethodGet, "/repos/"+owner+"/"+repo+"/issues/"+strconv.Itoa(number), nil, nil, &issue); err != nil {
		return "", err
	}
	return issue.State, nil
}
