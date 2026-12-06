package ankra

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	BaseURL, Token string
	HTTP           *http.Client
}

func (c *Client) Call(ctx context.Context, org, method, path string, in, out any) error {
	if c.Token == "" {
		return fmt.Errorf("Ankra service connection is not configured")
	}
	b, e := json.Marshal(in)
	if e != nil {
		return e
	}
	r, e := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+"/api/v1"+path, bytes.NewReader(b))
	if e != nil {
		return e
	}
	r.Header.Set("Authorization", "Bearer "+c.Token)
	r.Header.Set("X-Ankra-Organisation-Id", org)
	r.Header.Set("Content-Type", "application/json")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}
	res, e := client.Do(r)
	if e != nil {
		return fmt.Errorf("Ankra connection unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Ankra returned HTTP %d", res.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
	}
	return nil
}
func (c *Client) Profiles(ctx context.Context, org string) (any, error) {
	var out any
	e := c.Call(ctx, org, "GET", "/org/stack-profiles?page=1&page_size=100", nil, &out)
	return out, e
}
func (c *Client) Playground(ctx context.Context, org string) (string, error) {
	var out struct {
		ID string `json:"cluster_id"`
	}
	e := c.Call(ctx, org, "POST", "/org/clusters/playground", map[string]any{}, &out)
	return out.ID, e
}
func (c *Client) CreateOrg(ctx context.Context, parent, name string) (string, error) {
	var out struct {
		ID string `json:"organisation_id"`
	}
	e := c.Call(ctx, parent, "POST", "/org/organisation", map[string]string{"name": name}, &out)
	return out.ID, e
}
func (c *Client) ProfileDraft(ctx context.Context, org, cluster, profile, stack string, version int) (string, error) {
	var out struct {
		ID string `json:"draft_id"`
	}
	e := c.Call(ctx, org, "POST", "/org/clusters/imported/"+url.PathEscape(cluster)+"/stacks/from-profile", map[string]any{"profile_id": profile, "version": version, "new_stack_name": stack, "parameters": []map[string]string{{"name": "namespace", "value": stack}}, "deploy": false}, &out)
	return out.ID, e
}
