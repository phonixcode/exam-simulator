package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/metrics"
)

type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message)
}

func (e *StatusError) StatusCode() int {
	return e.Status
}

type Meta struct {
	Page        int  `json:"page"`
	TotalPages  int  `json:"totalPages"`
	HasNextPage bool `json:"hasNextPage"`
}

type Envelope struct {
	Data    json.RawMessage `json:"data"`
	Meta    *Meta           `json:"meta"`
	Message json.RawMessage `json:"message"`
}

type File struct {
	Field    string
	Name     string
	Content  []byte
	MimeType string
}

type Client struct {
	baseURL string
	http    *http.Client
	metrics *metrics.Recorder
	header  http.Header

	mu     sync.Mutex
	token  string
	reauth func(ctx context.Context) (string, error)
}

var sharedTransport = &http.Transport{
	Proxy:               http.ProxyFromEnvironment,
	DialContext:         (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	MaxIdleConns:        4096,
	MaxIdleConnsPerHost: 4096,
	IdleConnTimeout:     90 * time.Second,
	TLSHandshakeTimeout: 15 * time.Second,
}

func New(baseURL string, recorder *metrics.Recorder) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Transport: sharedTransport, Timeout: 120 * time.Second},
		metrics: recorder,
		header:  http.Header{},
	}
}

func (c *Client) WithHeader(header http.Header) *Client {
	for key, values := range header {
		c.header[key] = values
	}
	return c
}

func (c *Client) SetToken(token string) {
	c.mu.Lock()
	c.token = token
	c.mu.Unlock()
}

func (c *Client) Token() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

func (c *Client) OnUnauthorized(reauth func(ctx context.Context) (string, error)) {
	c.reauth = reauth
}

func (c *Client) JSON(ctx context.Context, op, method, path string, body any, out any) (*Envelope, error) {
	var payload []byte
	contentType := ""
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload, contentType = encoded, "application/json"
	}
	return c.Send(ctx, op, method, path, contentType, payload, nil, out)
}

func (c *Client) Multipart(ctx context.Context, op, path string, files []File, out any) (*Envelope, error) {
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	for _, file := range files {
		header := make(map[string][]string)
		header["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name=%q; filename=%q`, file.Field, file.Name)}
		header["Content-Type"] = []string{file.MimeType}
		part, err := writer.CreatePart(header)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(file.Content); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return c.Send(ctx, op, http.MethodPost, path, writer.FormDataContentType(), buffer.Bytes(), nil, out)
}

func (c *Client) Send(ctx context.Context, op, method, path, contentType string, payload []byte, extra http.Header, out any) (*Envelope, error) {
	envelope, err := c.attempt(ctx, op, method, path, contentType, payload, extra, out)
	var status *StatusError
	if c.reauth != nil && errors.As(err, &status) && status.Status == http.StatusUnauthorized {
		token, reauthErr := c.reauth(ctx)
		if reauthErr != nil {
			return nil, fmt.Errorf("%w (signing in again failed: %v)", err, reauthErr)
		}
		c.SetToken(token)
		return c.attempt(ctx, op, method, path, contentType, payload, extra, out)
	}
	return envelope, err
}

func (c *Client) attempt(ctx context.Context, op, method, path, contentType string, payload []byte, extra http.Header, out any) (*Envelope, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	for key, values := range c.header {
		request.Header[key] = values
	}
	for key, values := range extra {
		request.Header[key] = values
	}
	if token := c.Token(); token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	started := time.Now()
	envelope, err := c.do(request, out)
	if c.metrics != nil && op != "" {
		c.metrics.Observe(op, time.Since(started), err)
	}
	return envelope, err
}

func (c *Client) do(request *http.Request, out any) (*Envelope, error) {
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= 400 {
		return nil, &StatusError{Status: response.StatusCode, Message: errorMessage(raw)}
	}

	envelope := &Envelope{}
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, envelope) != nil {
		envelope = &Envelope{}
	}
	if out == nil || len(raw) == 0 {
		return envelope, nil
	}
	target := raw
	if len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		target = envelope.Data
	}
	if err := json.Unmarshal(target, out); err != nil {
		return envelope, fmt.Errorf("%s %s: unexpected response: %w", request.Method, request.URL.Path, err)
	}
	return envelope, nil
}

func errorMessage(raw []byte) string {
	var body struct {
		Message any `json:"message"`
		Error   any `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil {
		switch message := body.Message.(type) {
		case string:
			return message
		case []any:
			parts := make([]string, 0, len(message))
			for _, part := range message {
				parts = append(parts, fmt.Sprint(part))
			}
			return strings.Join(parts, "; ")
		}
		if body.Error != nil {
			return fmt.Sprint(body.Error)
		}
	}
	text := strings.TrimSpace(string(raw))
	if len(text) > 200 {
		text = text[:200] + "…"
	}
	return text
}
