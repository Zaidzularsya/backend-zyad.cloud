package cloudflaredns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const DefaultBaseURL = "https://api.cloudflare.com/client/v4"

type Config struct {
	BaseURL        string
	APIToken       string
	AccountID      string
	TimeoutSeconds int
}

type Zone struct {
	ID          string
	Name        string
	Nameservers []string
}

// Client provisions authoritative DNS zones and DNS-only A records in Cloudflare
// so newly registered domains point straight to Zyad Cloud for Caddy On-Demand TLS.
type Client interface {
	EnsureZone(ctx context.Context, domain string) (Zone, error)
	UpsertARecord(ctx context.Context, zoneID, name, ipv4 string) error
}

type HTTPClient struct {
	baseURL    string
	apiToken   string
	accountID  string
	httpClient *http.Client
}

func NewHTTPClient(cfg Config) *HTTPClient {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &HTTPClient{
		baseURL:    base,
		apiToken:   strings.TrimSpace(cfg.APIToken),
		accountID:  strings.TrimSpace(cfg.AccountID),
		httpClient: &http.Client{Timeout: timeout},
	}
}

func (c *HTTPClient) EnsureZone(ctx context.Context, domain string) (Zone, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" {
		return Zone{}, fmt.Errorf("domain is required")
	}

	// 1. Check if zone already exists.
	var listResp struct {
		Success bool `json:"success"`
		Result  []struct {
			ID          string   `json:"id"`
			Name        string   `json:"name"`
			NameServers []string `json:"name_servers"`
		} `json:"result"`
	}
	q := url.Values{}
	q.Set("name", domain)
	if c.accountID != "" {
		q.Set("account.id", c.accountID)
	}
	if err := c.doJSON(ctx, http.MethodGet, "/zones?"+q.Encode(), nil, &listResp); err != nil {
		return Zone{}, err
	}
	for _, z := range listResp.Result {
		if strings.EqualFold(z.Name, domain) {
			return Zone{ID: z.ID, Name: z.Name, Nameservers: z.NameServers}, nil
		}
	}

	// 2. Create new full DNS zone.
	payload := map[string]any{
		"name": domain,
		"type": "full",
	}
	if c.accountID != "" {
		payload["account"] = map[string]string{"id": c.accountID}
	}
	var createResp struct {
		Success bool `json:"success"`
		Result  struct {
			ID          string   `json:"id"`
			Name        string   `json:"name"`
			NameServers []string `json:"name_servers"`
		} `json:"result"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/zones", payload, &createResp); err != nil {
		return Zone{}, err
	}
	return Zone{
		ID:          createResp.Result.ID,
		Name:        createResp.Result.Name,
		Nameservers: createResp.Result.NameServers,
	}, nil
}

func (c *HTTPClient) UpsertARecord(ctx context.Context, zoneID, name, ipv4 string) error {
	zoneID = strings.TrimSpace(zoneID)
	name = strings.ToLower(strings.TrimSpace(name))
	ipv4 = strings.TrimSpace(ipv4)
	if zoneID == "" || name == "" || ipv4 == "" {
		return fmt.Errorf("zoneID, name, and ipv4 are required")
	}

	q := url.Values{}
	q.Set("type", "A")
	q.Set("name", name)

	var listResp struct {
		Success bool `json:"success"`
		Result  []struct {
			ID      string `json:"id"`
			Content string `json:"content"`
		} `json:"result"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/dns_records?"+q.Encode(), nil, &listResp); err != nil {
		return err
	}

	// DNS-only (proxied=false) so Caddy On-Demand TLS terminates TLS directly at Zyad origin.
	recordPayload := map[string]any{
		"type":    "A",
		"name":    name,
		"content": ipv4,
		"ttl":     300,
		"proxied": false,
	}
	if len(listResp.Result) > 0 {
		recID := listResp.Result[0].ID
		return c.doJSON(ctx, http.MethodPut, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(recID), recordPayload, nil)
	}
	return c.doJSON(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records", recordPayload, nil)
}

func (c *HTTPClient) doJSON(ctx context.Context, method, path string, body any, out any) error {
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
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("cloudflare dns %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("cloudflare dns error (%d): %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	if out == nil || len(bytes.TrimSpace(respBytes)) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBytes, out); err != nil {
		return fmt.Errorf("decode cloudflare response: %w", err)
	}
	return nil
}

// MockClient simulates Cloudflare DNS zones and A records in memory for dev/CI.
type MockClient struct {
	mu      sync.Mutex
	zones   map[string]Zone
	records map[string]map[string]string // zoneID -> name -> ipv4
}

func NewMockClient() *MockClient {
	return &MockClient{
		zones:   make(map[string]Zone),
		records: make(map[string]map[string]string),
	}
}

func (m *MockClient) EnsureZone(_ context.Context, domain string) (Zone, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := strings.ToLower(strings.TrimSpace(domain))
	if z, ok := m.zones[key]; ok {
		return z, nil
	}
	z := Zone{
		ID:          "mock-zone-" + strings.ReplaceAll(key, ".", "-"),
		Name:        key,
		Nameservers: []string{"ns1.mock.cloudflare.com", "ns2.mock.cloudflare.com"},
	}
	m.zones[key] = z
	m.records[z.ID] = make(map[string]string)
	return z, nil
}

func (m *MockClient) UpsertARecord(_ context.Context, zoneID, name, ipv4 string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.records[zoneID] == nil {
		m.records[zoneID] = make(map[string]string)
	}
	m.records[zoneID][strings.ToLower(strings.TrimSpace(name))] = strings.TrimSpace(ipv4)
	return nil
}

func (m *MockClient) Records(zoneID string) map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.records[zoneID]))
	for k, v := range m.records[zoneID] {
		out[k] = v
	}
	return out
}

var (
	_ Client = (*HTTPClient)(nil)
	_ Client = (*MockClient)(nil)
)
