package faceregistration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"
)

// retryDelay is how long to wait before the next attempt after a refusal or
// a failure. A 429 ("too many requests", seen from the host's edge in front of
// the face service) says how long to back off in Retry-After when it can, and
// otherwise gets a growing pause so polling doesn't keep feeding the limit.
func retryDelay(resp *http.Response, attempt int) time.Duration {
	if resp != nil {
		if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs > 0 {
			if secs > 15 {
				secs = 15
			}
			return time.Duration(secs) * time.Second
		}
	}
	d := time.Duration(3+attempt*2) * time.Second
	if d > 10*time.Second {
		d = 10 * time.Second
	}
	return d
}

// Client talks to the Python face service for the live-capture check
// (detection + liveness + anti-spoofing). It no longer performs face
// matching — see CaptureResult.
type Client struct {
	baseURL string
	http    *http.Client
}

func NewClient(baseURL string) *Client {
	// Generous on purpose: a hosted face service on a free tier sleeps when
	// idle, and waking it plus loading its models takes well over the 15s
	// this used to allow — which surfaced as "face service unavailable" on
	// the first scan after a quiet spell.
	return &Client{baseURL: baseURL, http: &http.Client{Timeout: 90 * time.Second}}
}

// Warm blocks until the face service answers /health or ctx expires, polling
// so a service that's still waking from sleep (where the host's proxy answers
// 502/503 or hangs) is retried rather than reported as down. Callers use it
// to wake the service before a scan is actually submitted.
func (c *Client) Warm(ctx context.Context) error {
	var lastErr error
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/health", nil)
		if err != nil {
			return err
		}
		resp, err := c.http.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("face service health returned %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("face service did not wake up: %w", lastErr)
		case <-time.After(retryDelay(resp, attempt)):
		}
	}
}

// ErrFaceService wraps a rejection from the face service (bad image, no
// face, liveness/anti-spoof failure, etc.) so handlers can surface the real
// reason.
type ErrFaceService struct {
	StatusCode int
	Message    string
}

func (e *ErrFaceService) Error() string { return e.Message }

// VerifyCapture submits a photo for the live-capture check — confirms
// exactly one real, live face is present. It does not identify who that is;
// the caller already knows (the employee is picked before the camera opens).
func (c *Client) VerifyCapture(imageBytes []byte, filename string) (*CaptureResult, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(imageBytes); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	payload := body.Bytes()
	contentType := writer.FormDataContentType()

	// Retries for transient failures only: a connection error, the host's
	// proxy answering 502/503/504 while the service is mid-wake, or a 429 from
	// the host's edge. A real rejection from the service itself (422 etc.) is
	// final and never retried.
	var respBody []byte
	var status int
	var header http.Header
	const maxAttempts = 4
	for attempt := 0; attempt < maxAttempts; attempt++ {
		respBody, status, header, err = c.post(payload, contentType)
		tooMany := err == nil && status == http.StatusTooManyRequests
		transient := err != nil || tooMany || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
		if !transient {
			break
		}
		if attempt < maxAttempts-1 {
			delay := 2 * time.Second
			if tooMany {
				delay = retryDelay(&http.Response{Header: header}, attempt)
			}
			time.Sleep(delay)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("face service unreachable: %w", err)
	}
	if status == http.StatusTooManyRequests {
		return nil, fmt.Errorf("face service rate limited (429) after retries")
	}

	if status != http.StatusOK {
		var errResp struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(respBody, &errResp)
		msg := errResp.Detail
		if msg == "" {
			msg = "face service request failed"
		}
		return nil, &ErrFaceService{StatusCode: status, Message: msg}
	}

	var result CaptureResult
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) post(payload []byte, contentType string) ([]byte, int, http.Header, error) {
	req, err := http.NewRequest(http.MethodPost, c.baseURL+"/verify-capture", bytes.NewReader(payload))
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, nil, err
	}
	return respBody, resp.StatusCode, resp.Header, nil
}
