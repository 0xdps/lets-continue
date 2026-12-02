// Package cloud is the HTTP client for the LetsContinue sync API. It moves opaque bytes and
// routing metadata; it never sees plaintext.
package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Error is a non-success response from the server.
type Error struct {
	Status int
	Code   string
	Detail string
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("server said %d %s (%s)", e.Status, e.Code, e.Detail)
	}
	return fmt.Sprintf("server said %d %s", e.Status, e.Code)
}

// ErrUnauthorized means the device was revoked or never linked.
var ErrUnauthorized = errors.New("this device is not authorized; link it again with: letscontinue link")

// Retryable reports whether trying again later could succeed: network trouble, rate limits and
// server errors. A 4xx means the request itself is wrong.
func Retryable(err error) bool {
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr.Status >= 500 || apiErr.Status == 429
	}
	return !errors.Is(err, ErrUnauthorized) && !errors.Is(err, context.Canceled)
}

// ErrInsecureServer means the server address would send the device secret in the clear.
var ErrInsecureServer = errors.New("the sync server must use https (plain http is allowed only for localhost)")

// maxResponseBytes bounds what is read from one response. The largest legitimate one is a sealed
// 8 MiB chunk or a listing of chats; anything far larger is refused instead of filling memory.
const maxResponseBytes = 64 << 20

// CheckServer reports whether base is a server address the device secret may be sent to: https,
// or plain http to this computer for local development.
func CheckServer(base string) error {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: %q is not a server address", ErrInsecureServer, base)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrInsecureServer, base)
}

type Client struct {
	Base   string
	Secret string // the device secret; empty before linking
	HTTP   *http.Client
}

func New(base, secret string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Secret: secret, HTTP: &http.Client{Timeout: 5 * time.Minute}}
}

func (c *Client) do(ctx context.Context, method, path string, headers map[string]string, body io.Reader, contentType string) ([]byte, error) {
	// Also checked when linking; checked here too so an address saved by an older version is never
	// used to send the secret over plain http.
	if err := CheckServer(c.Base); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return nil, err
	}
	if c.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.Secret)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("the server's response is larger than %d MiB", maxResponseBytes>>20)
	}
	if resp.StatusCode == http.StatusUnauthorized && c.Secret != "" {
		return nil, ErrUnauthorized
	}
	if resp.StatusCode >= 300 {
		e := &Error{Status: resp.StatusCode}
		var parsed struct{ Error, Detail string }
		if json.Unmarshal(data, &parsed) == nil {
			e.Code, e.Detail = parsed.Error, parsed.Detail
		}
		if e.Code == "" {
			e.Code = http.StatusText(resp.StatusCode)
		}
		return nil, e
	}
	return data, nil
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	data, err := c.do(ctx, http.MethodGet, path, nil, nil, "")
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func (c *Client) sendJSON(ctx context.Context, method, path string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	data, err := c.do(ctx, method, path, nil, bytes.NewReader(raw), "application/json")
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// ---- enrolment ----

type LinkInfo struct {
	LinkID    string `json:"linkId"`
	UserCode  string `json:"userCode"`
	ExpiresAt string `json:"expiresAt"`
}

func (c *Client) LinkStart(ctx context.Context, deviceID, label, secretHash string) (LinkInfo, error) {
	var out LinkInfo
	err := c.sendJSON(ctx, http.MethodPost, "/v1/link/start", map[string]string{"deviceId": deviceID, "label": label, "secretHash": secretHash}, &out)
	return out, err
}

// LinkPoll returns "pending", "approved" or "expired".
func (c *Client) LinkPoll(ctx context.Context, linkID string) (string, error) {
	var out struct{ Status string }
	err := c.getJSON(ctx, "/v1/link/"+url.PathEscape(linkID), &out)
	return out.Status, err
}

// ---- account ----

type Me struct {
	UserID    string  `json:"userId"`
	DeviceID  string  `json:"deviceId"`
	KeyCheck  *string `json:"keyCheck"`
	UsedBytes int64   `json:"usedBytes"`
}

func (c *Client) Me(ctx context.Context) (Me, error) {
	var out Me
	err := c.getJSON(ctx, "/v1/me", &out)
	return out, err
}

func (c *Client) PutKeyCheck(ctx context.Context, blobB64 string) error {
	return c.sendJSON(ctx, http.MethodPut, "/v1/key-check", map[string]string{"blob": blobB64}, nil)
}

type Device struct {
	ID         string  `json:"device_id"`
	Label      string  `json:"label"`
	CreatedAt  string  `json:"created_at"`
	LastSeenAt *string `json:"last_seen_at"`
	RevokedAt  *string `json:"revoked_at"`
}

func (c *Client) Devices(ctx context.Context) ([]Device, string, error) {
	var out struct {
		Devices []Device `json:"devices"`
		Current string   `json:"current"`
	}
	err := c.getJSON(ctx, "/v1/devices", &out)
	return out.Devices, out.Current, err
}

func (c *Client) RevokeDevice(ctx context.Context, id string) error {
	_, err := c.do(ctx, http.MethodPost, "/v1/devices/"+url.PathEscape(id)+"/revoke", nil, nil, "")
	return err
}

// ---- events ----

type EventBatch struct {
	ServerSeq int64  `json:"server_seq"`
	BatchID   string `json:"batch_id"`
	DeviceID  string `json:"device_id"`
	ChatKey   string `json:"chat_key"`
	Size      int64  `json:"size"`
}

func (c *Client) PutEvents(ctx context.Context, batchID, chatKey string, sealed []byte) error {
	_, err := c.do(ctx, http.MethodPut, "/v1/events/"+url.PathEscape(batchID), map[string]string{"X-LC-Chat-Key": chatKey}, bytes.NewReader(sealed), "application/octet-stream")
	return err
}

func (c *Client) ListEvents(ctx context.Context, after int64, limit int) ([]EventBatch, error) {
	var out struct {
		Batches []EventBatch `json:"batches"`
	}
	err := c.getJSON(ctx, fmt.Sprintf("/v1/events?after=%d&limit=%d", after, limit), &out)
	return out.Batches, err
}

func (c *Client) GetEvents(ctx context.Context, batchID string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, "/v1/events/"+url.PathEscape(batchID), nil, nil, "")
}

// ---- artifacts ----

type RemoteArtifact struct {
	ChatKey   string `json:"chat_key"`
	UploadID  string `json:"upload_id"`
	Chunks    int    `json:"chunks"`
	Size      int64  `json:"size"`
	Meta      string `json:"meta"`
	DeviceID  string `json:"device_id"`
	UpdatedAt string `json:"updated_at"`
}

func (c *Client) PutChunk(ctx context.Context, chatKey, uploadID string, n int, sealed []byte) error {
	_, err := c.do(ctx, http.MethodPut, fmt.Sprintf("/v1/artifacts/%s/%s/%d", url.PathEscape(chatKey), url.PathEscape(uploadID), n), nil, bytes.NewReader(sealed), "application/octet-stream")
	return err
}

type Commit struct {
	UploadID string `json:"uploadId"`
	Chunks   int    `json:"chunks"`
	Size     int64  `json:"size"`
	Meta     string `json:"meta"`
}

func (c *Client) Commit(ctx context.Context, chatKey string, req Commit) error {
	return c.sendJSON(ctx, http.MethodPost, "/v1/artifacts/"+url.PathEscape(chatKey)+"/commit", req, nil)
}

func (c *Client) ListArtifacts(ctx context.Context) ([]RemoteArtifact, error) {
	var out struct {
		Artifacts []RemoteArtifact `json:"artifacts"`
	}
	err := c.getJSON(ctx, "/v1/artifacts", &out)
	return out.Artifacts, err
}

func (c *Client) GetChunk(ctx context.Context, chatKey, uploadID string, n int) ([]byte, error) {
	return c.do(ctx, http.MethodGet, fmt.Sprintf("/v1/artifacts/%s/%s/%d", url.PathEscape(chatKey), url.PathEscape(uploadID), n), nil, nil, "")
}

func (c *Client) DeleteChat(ctx context.Context, chatKey string) error {
	_, err := c.do(ctx, http.MethodDelete, "/v1/chats/"+url.PathEscape(chatKey), nil, nil, "")
	return err
}
