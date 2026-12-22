package vpnagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// maxPeersBytes bounds the peer list. Both address pools full are about 5 MB.
	maxPeersBytes = 8 << 20
	httpTimeout   = 8 * time.Second
)

// Client talks to the hub endpoints of the API.
type Client struct {
	base      *url.URL
	tokenFile string
	http      *http.Client
}

// NewClient refuses plain HTTP except to this machine: the peer list carries
// password hashes and every request carries the hub token.
func NewClient(rawURL, tokenFile string) (*Client, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("API URL cannot be parsed") // err would repeat the URL
	}
	if u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("API URL must be scheme://host[/prefix] without credentials or query")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return nil, errors.New("API URL must use https")
	}
	return &Client{
		base:      u,
		tokenFile: tokenFile,
		http: &http.Client{
			Timeout: httpTimeout,
			// A redirect could carry the token somewhere else; it ends up as a
			// non-200 status instead.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

type peersEnvelope struct {
	Success bool `json:"success"`
	Data    struct {
		OpenVPN []struct {
			Name           string `json:"name"`
			PasswordSHA256 string `json:"password_sha256"`
			Address        string `json:"address"`
		} `json:"openvpn"`
		WireGuard []struct {
			Name      string `json:"name"`
			PublicKey string `json:"public_key"`
			Address   string `json:"address"`
		} `json:"wireguard"`
	} `json:"data"`
}

// Peers returns the desired peers. Any doubt about the response is an error, so
// that a broken API never empties the hub. An unreadable address becomes the
// zero Addr, which validation skips without rejecting the rest.
func (c *Client) Peers(ctx context.Context) (Peers, error) {
	res, err := c.do(ctx, http.MethodGet, "peers", nil)
	if err != nil {
		return Peers{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Peers{}, fmt.Errorf("status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxPeersBytes+1))
	if err != nil {
		return Peers{}, err
	}
	if len(body) > maxPeersBytes {
		return Peers{}, errors.New("response too large")
	}
	var env peersEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return Peers{}, errors.New("response is not the expected JSON") // err could quote the body
	}
	if !env.Success || env.Data.OpenVPN == nil || env.Data.WireGuard == nil {
		return Peers{}, errors.New("response has no complete peer list")
	}
	out := Peers{
		OpenVPN:   make([]OpenVPNPeer, 0, len(env.Data.OpenVPN)),
		WireGuard: make([]WireGuardPeer, 0, len(env.Data.WireGuard)),
	}
	for _, p := range env.Data.OpenVPN {
		addr, _ := netip.ParseAddr(p.Address)
		out.OpenVPN = append(out.OpenVPN, OpenVPNPeer{Name: p.Name, PasswordSHA256: p.PasswordSHA256, Address: addr})
	}
	for _, p := range env.Data.WireGuard {
		addr, _ := netip.ParseAddr(p.Address)
		out.WireGuard = append(out.WireGuard, WireGuardPeer{Name: p.Name, PublicKey: p.PublicKey, Address: addr})
	}
	return out, nil
}

func (c *Client) SendStatus(ctx context.Context, statuses []PeerStatus) error {
	if statuses == nil {
		statuses = []PeerStatus{} // the API rejects null
	}
	body, err := json.Marshal(struct {
		Peers []PeerStatus `json:"peers"`
	}{statuses})
	if err != nil {
		return err
	}
	res, err := c.do(ctx, http.MethodPost, "status", body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	return nil
}

func (c *Client) do(ctx context.Context, method, endpoint string, body []byte) (*http.Response, error) {
	token, err := c.token()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.JoinPath("internal/vpn", endpoint).String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "vpnagent")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(req)
}

// token is read for every request so the token can be rotated without a restart.
func (c *Client) token() (string, error) {
	raw, err := os.ReadFile(c.tokenFile)
	if err != nil {
		return "", fmt.Errorf("read hub token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("hub token file is empty or not a single token")
	}
	return token, nil
}
