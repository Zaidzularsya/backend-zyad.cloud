package idcloudhost

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

const maxWebhookReplayAge = 5 * time.Minute

type HTTPClient struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

func NewHTTPClient(cfg Config) *HTTPClient {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &HTTPClient{
		baseURL:    base,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		httpClient: &http.Client{Timeout: timeout},
	}
}

func (c *HTTPClient) ListPublicTLDs(ctx context.Context) ([]PublicTLD, error) {
	var resp struct {
		Data []PublicTLD `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/public/tlds", "", nil, &resp)
	return resp.Data, err
}

func (c *HTTPClient) ListDocTypes(ctx context.Context) ([]DocType, error) {
	var resp struct {
		Data []DocType `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/doc-types", "", nil, &resp)
	return resp.Data, err
}

func (c *HTTPClient) RequestDocumentUploadURL(ctx context.Context, req DocumentUploadURLRequest) (DocumentUploadURLResponse, error) {
	var resp struct {
		Data DocumentUploadURLResponse `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/documents/upload-url", "", req, &resp)
	return resp.Data, err
}

func (c *HTTPClient) UploadDocumentToPresignedURL(ctx context.Context, uploadURL string, headers map[string]string, contentType string, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, strings.TrimSpace(uploadURL), bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("build presigned upload request: %w", err)
	}
	req.ContentLength = int64(len(data))
	if strings.TrimSpace(contentType) != "" {
		req.Header.Set("Content-Type", strings.TrimSpace(contentType))
	}
	for k, v := range headers {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("upload to presigned url: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &APIError{
			StatusCode: resp.StatusCode,
			Code:       "s3_upload_failed",
			Message:    strings.TrimSpace(string(bodyBytes)),
		}
	}
	return nil
}

func (c *HTTPClient) ConfirmDocumentUpload(ctx context.Context, req ConfirmDocumentRequest) (DocumentRecord, error) {
	var resp struct {
		Data DocumentRecord `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/documents", "", req, &resp)
	return resp.Data, err
}

func (c *HTTPClient) ListDocuments(ctx context.Context, domainName string) ([]DocumentRecord, error) {
	q := url.Values{}
	if dn := strings.ToLower(strings.TrimSpace(domainName)); dn != "" {
		q.Set("domain_name", dn)
	}
	path := "/documents"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var resp struct {
		Data []DocumentRecord `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodGet, path, "", nil, &resp)
	return resp.Data, err
}

func (c *HTTPClient) CheckAvailability(ctx context.Context, names []string) ([]AvailabilityResult, error) {
	var resp struct {
		Data struct {
			Results []AvailabilityResult `json:"results"`
		} `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/domains/check", "", map[string]any{"names": names}, &resp)
	if err != nil {
		return nil, err
	}
	return resp.Data.Results, nil
}

func (c *HTTPClient) GetPricingQuote(ctx context.Context, domain string, years int, action string) (PricingQuote, error) {
	q := url.Values{}
	q.Set("domain", strings.ToLower(strings.TrimSpace(domain)))
	q.Set("years", strconv.Itoa(years))
	q.Set("action", strings.TrimSpace(action))

	var resp struct {
		Data PricingQuote `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/pricing/quote?"+q.Encode(), "", nil, &resp)
	return resp.Data, err
}

func (c *HTTPClient) CreateContact(ctx context.Context, req CreateContactRequest) (ContactResponse, error) {
	var resp struct {
		Data ContactResponse `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/contacts", "", req, &resp)
	return resp.Data, err
}

func (c *HTTPClient) RegisterDomain(ctx context.Context, idempotencyKey string, req RegisterDomainRequest) (RegisterDomainResponse, error) {
	var resp struct {
		Data RegisterDomainResponse `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/domains", idempotencyKey, req, &resp)
	return resp.Data, err
}

func (c *HTTPClient) GetDomain(ctx context.Context, name string) (DomainDetail, error) {
	var resp struct {
		Data DomainDetail `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/domains/"+url.PathEscape(strings.ToLower(strings.TrimSpace(name))), "", nil, &resp)
	return resp.Data, err
}

func (c *HTTPClient) UpdateDomain(ctx context.Context, name string, req UpdateDomainRequest) error {
	return c.doJSON(ctx, http.MethodPatch, "/domains/"+url.PathEscape(strings.ToLower(strings.TrimSpace(name))), "", req, nil)
}

func (c *HTTPClient) RenewDomain(ctx context.Context, idempotencyKey string, name string, req RenewDomainRequest) (RenewDomainResponse, error) {
	var resp struct {
		Data RenewDomainResponse `json:"data"`
	}
	path := "/domains/" + url.PathEscape(strings.ToLower(strings.TrimSpace(name))) + "/renew"
	err := c.doJSON(ctx, http.MethodPost, path, idempotencyKey, req, &resp)
	return resp.Data, err
}

func (c *HTTPClient) GenerateAuthInfo(ctx context.Context, name string) (AuthInfoResponse, error) {
	var resp struct {
		Data AuthInfoResponse `json:"data"`
	}
	path := "/domains/" + url.PathEscape(strings.ToLower(strings.TrimSpace(name))) + "/auth-info"
	err := c.doJSON(ctx, http.MethodPost, path, "", map[string]any{}, &resp)
	return resp.Data, err
}

func (c *HTTPClient) GetBalance(ctx context.Context) (AccountBalance, error) {
	var resp struct {
		Data AccountBalance `json:"data"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/account/balance", "", nil, &resp)
	return resp.Data, err
}

func (c *HTTPClient) doJSON(ctx context.Context, method, path, idempotencyKey string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	if strings.TrimSpace(idempotencyKey) != "" {
		req.Header.Set("Idempotency-Key", strings.TrimSpace(idempotencyKey))
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("idcloudhost http %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := parseAPIError(resp.StatusCode, resp.Header, respBytes)
		return apiErr
	}
	if out == nil || len(bytes.TrimSpace(respBytes)) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBytes, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func parseAPIError(statusCode int, headers http.Header, body []byte) *APIError {
	apiErr := &APIError{StatusCode: statusCode}
	if ra := strings.TrimSpace(headers.Get("Retry-After")); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
			apiErr.RetryAfter = time.Duration(secs) * time.Second
		}
	}

	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		apiErr.Code = strings.TrimSpace(envelope.Error.Code)
		if apiErr.Code == "" {
			apiErr.Code = strings.TrimSpace(envelope.Code)
		}
		apiErr.Message = strings.TrimSpace(envelope.Error.Message)
		if apiErr.Message == "" {
			apiErr.Message = strings.TrimSpace(envelope.Message)
		}
	}
	if apiErr.Message == "" {
		apiErr.Message = strings.TrimSpace(string(body))
		if len(apiErr.Message) > 240 {
			apiErr.Message = apiErr.Message[:240]
		}
	}
	return apiErr
}

var (
	ErrMissingWebhookSecret    = errors.New("webhook secret is not configured")
	ErrInvalidWebhookSignature = errors.New("invalid webhook signature")
	ErrExpiredWebhookTimestamp = errors.New("webhook timestamp outside replay window")
)

// VerifyWebhookSignature verifies IDCloudHost webhook signatures against rawBody.
// Prefers X-Webhook-Signature ("t=<unix>,v1=<hex>" with 5-minute replay check)
// when present, and also validates X-Signature ("sha256=<hex>").
func VerifyWebhookSignature(secret string, rawBody []byte, xSignature, xWebhookSignature string, now time.Time) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return ErrMissingWebhookSecret
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	xSig := strings.TrimSpace(xSignature)
	xWebSig := strings.TrimSpace(xWebhookSignature)
	if xSig == "" && xWebSig == "" {
		return ErrInvalidWebhookSignature
	}

	if xWebSig != "" {
		var tsStr, v1 string
		for _, part := range strings.Split(xWebSig, ",") {
			kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
			if len(kv) != 2 {
				continue
			}
			switch strings.TrimSpace(kv[0]) {
			case "t":
				tsStr = strings.TrimSpace(kv[1])
			case "v1":
				v1 = strings.TrimSpace(kv[1])
			}
		}
		ts, err := strconv.ParseInt(tsStr, 10, 64)
		if err != nil || v1 == "" {
			return ErrInvalidWebhookSignature
		}
		delta := now.Sub(time.Unix(ts, 0).UTC())
		if delta < -maxWebhookReplayAge || delta > maxWebhookReplayAge {
			return ErrExpiredWebhookTimestamp
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(tsStr))
		mac.Write([]byte("."))
		mac.Write(rawBody)
		expected := hex.EncodeToString(mac.Sum(nil))
		if !hmac.Equal([]byte(strings.ToLower(v1)), []byte(expected)) {
			return ErrInvalidWebhookSignature
		}
	}

	if xSig != "" {
		trimmed := strings.TrimPrefix(strings.ToLower(xSig), "sha256=")
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(rawBody)
		expected := hex.EncodeToString(mac.Sum(nil))
		if !hmac.Equal([]byte(trimmed), []byte(expected)) {
			return ErrInvalidWebhookSignature
		}
	}

	return nil
}

var _ Client = (*HTTPClient)(nil)
