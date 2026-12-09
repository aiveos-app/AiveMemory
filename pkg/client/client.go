// Package client provides the bounded AiveMemory HTTP transport for local tools.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	base  string
	token string
	http  *http.Client
}

type Error struct {
	Status    int    `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func (e *Error) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s (%s)", e.Message, e.Code)
	}
	return fmt.Sprintf("memory endpoint HTTP %d", e.Status)
}

func New(base, token string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid memory endpoint URL")
	}
	local := strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, fmt.Errorf("memory endpoint requires HTTPS or loopback HTTP")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if local {
		transport.Proxy = nil
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{
		Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Do(ctx context.Context, method, path string, input, output any) error {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return fmt.Errorf("invalid API path")
	}
	var body io.Reader
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20+1))
	if err != nil {
		return err
	}
	if len(payload) > 32<<20 {
		return fmt.Errorf("memory API response exceeds limit")
	}
	if resp.StatusCode/100 != 2 {
		var details struct {
			Error     Error  `json:"error"`
			RequestID string `json:"request_id"`
		}
		_ = json.Unmarshal(payload, &details)
		details.Error.Status = resp.StatusCode
		details.Error.RequestID = details.RequestID
		return &details.Error
	}
	if output == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.Unmarshal(payload, output)
}
