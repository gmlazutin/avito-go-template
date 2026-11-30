package push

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

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

const maxResponseSize = 64 << 10

type (
	Client struct {
		http     *http.Client
		endpoint string
	}
	HTTPError struct{ StatusCode int }
)

func (e *HTTPError) Error() string { return fmt.Sprintf("push service returned HTTP %d", e.StatusCode) }

func New(baseURL string, timeout time.Duration) (*Client, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse push service URL: %w", err)
	}
	if (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("push service URL must be an HTTP(S) base URL without query or fragment")
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("push request timeout must be positive")
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/api/v1/push"
	base.RawPath = ""
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: timeout}).DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       timeout,
	}
	return &Client{endpoint: base.String(), http: &http.Client{
		Timeout:       timeout,
		Transport:     otelhttp.NewTransport(transport),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error {
	body, err := json.Marshal(struct {
		RequestID   string            `json:"request_id"`
		RecipientID uuid.UUID         `json:"recipient_id"`
		Kind        string            `json:"kind"`
		Data        map[string]string `json:"data"`
	}{RequestID: uuid.NewString(), RecipientID: driverID, Kind: "REQUEST_POSITION", Data: map[string]string{"trip_id": tripID.String()}})
	if err != nil {
		return fmt.Errorf("encode position push: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create position push request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("send position push: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		// Discard a bounded body for connection reuse, without leaking provider details.
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseSize))
		return &HTTPError{StatusCode: response.StatusCode}
	}
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxResponseSize+1))
	if err != nil {
		return fmt.Errorf("read position push response: %w", err)
	}
	if len(payload) > maxResponseSize {
		return fmt.Errorf("position push response exceeds size limit")
	}
	var accepted struct {
		MessageID  string    `json:"message_id"`
		AcceptedAt time.Time `json:"accepted_at"`
	}
	if err := json.Unmarshal(payload, &accepted); err != nil {
		return fmt.Errorf("decode position push response: %w", err)
	}
	if accepted.MessageID == "" || accepted.AcceptedAt.IsZero() {
		return fmt.Errorf("position push response is missing acceptance details")
	}
	return nil
}
func (c *Client) Close() { c.http.CloseIdleConnections() }
