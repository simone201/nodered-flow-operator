package nodered

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const responseLimit = 32 << 20

var ErrConflict = errors.New("Node-RED revision changed")

type Credentials struct {
	Version  string
	Bearer   string
	Username string
	Password string
}

type cachedToken struct {
	version string
	value   string
	expires time.Time
}

// Tokens caches one password-issued token per destination.
type Tokens struct {
	mu            sync.Mutex
	byDestination map[string]cachedToken
}

func (t *Tokens) Forget(destination string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.byDestination, destination)
}

type Client struct {
	base        *url.URL
	http        *http.Client
	credentials Credentials
	destination string
	tokens      *Tokens
}

type Snapshot struct {
	Revision string
	Nodes    []Node
}

func NewClient(rawURL string, ca []byte, auth Credentials, destination string, tokens *Tokens) (*Client, error) {
	base, err := url.Parse(rawURL)
	if err != nil || base.Hostname() == "" || base.User != nil || base.Fragment != "" || strings.Contains(rawURL, "#") ||
		base.RawQuery != "" || base.ForceQuery || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, errors.New("expected an HTTP(S) Admin API URL without user info, query or fragment")
	}
	if base.Scheme != "https" && (len(ca) != 0 || auth.Bearer != "" || auth.Username != "" || auth.Password != "") {
		return nil, errors.New("authentication and custom CA trust require HTTPS")
	}
	if auth.Bearer != "" && strings.ContainsAny(auth.Bearer, " \t\r\n") {
		return nil, errors.New("bearer token contains whitespace")
	}
	httpClient := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if len(ca) > 0 {
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, errors.New("could not load system CA certificates")
		}
		if !roots.AppendCertsFromPEM(ca) {
			return nil, errors.New("custom CA does not contain a valid certificate")
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		httpClient.Transport = transport
	}
	return &Client{base: base, http: httpClient, credentials: auth, destination: destination, tokens: tokens}, nil
}

func (c *Client) Close() {
	if c.http.Transport != nil {
		c.http.CloseIdleConnections()
	}
}

func (c *Client) Read(ctx context.Context) (Snapshot, error) {
	data, err := c.flows(ctx, http.MethodGet, nil)
	if err != nil {
		return Snapshot{}, err
	}
	var response struct {
		Revision *string `json:"rev"`
		Nodes    []Node  `json:"flows"`
	}
	if err := json.Unmarshal(data, &response); err != nil || response.Revision == nil || response.Nodes == nil {
		return Snapshot{}, errors.New("Node-RED returned an invalid v2 flows response")
	}
	ids := make(map[string]bool, len(response.Nodes))
	for _, node := range response.Nodes {
		id := node.string("id")
		if id == "" || node.string("type") == "" || ids[id] {
			return Snapshot{}, errors.New("Node-RED returned flows with a missing or duplicate ID or type")
		}
		ids[id] = true
	}
	return Snapshot{Revision: *response.Revision, Nodes: response.Nodes}, nil
}

func (c *Client) Deploy(ctx context.Context, revision string, nodes []Node) error {
	body, err := json.Marshal(struct {
		Revision string `json:"rev"`
		Nodes    []Node `json:"flows"`
	}{Revision: revision, Nodes: nodes})
	if err != nil {
		return errors.New("could not encode flows deployment")
	}
	_, err = c.flows(ctx, http.MethodPost, body)
	return err
}

func (c *Client) flows(ctx context.Context, method string, body []byte) ([]byte, error) {
	token, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	status, data, err := c.request(ctx, method, "flows", "application/json", token, body)
	if err == nil && status == http.StatusUnauthorized && c.credentials.Username != "" {
		c.tokens.Forget(c.destination)
		token, err = c.token(ctx)
		if err != nil {
			return nil, err
		}
		status, data, err = c.request(ctx, method, "flows", "application/json", token, body)
	}
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
		return data, nil
	case http.StatusConflict:
		return nil, ErrConflict
	default:
		return nil, fmt.Errorf("Node-RED %s /flows returned HTTP %d", method, status)
	}
}

func (c *Client) token(ctx context.Context) (string, error) {
	if c.credentials.Username == "" {
		c.tokens.Forget(c.destination)
		return c.credentials.Bearer, nil
	}
	c.tokens.mu.Lock()
	cached := c.tokens.byDestination[c.destination]
	c.tokens.mu.Unlock()
	if cached.version == c.credentials.Version && time.Now().Before(cached.expires) {
		return cached.value, nil
	}
	form := url.Values{
		"client_id":  {"node-red-admin"},
		"grant_type": {"password"},
		"scope":      {"*"},
		"username":   {c.credentials.Username},
		"password":   {c.credentials.Password},
	}
	status, data, err := c.request(ctx, http.MethodPost, "auth/token", "application/x-www-form-urlencoded", "", []byte(form.Encode()))
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("Node-RED login returned HTTP %d", status)
	}
	var token struct {
		Value     string `json:"access_token"`
		ExpiresIn int64  `json:"expires_in"`
	}
	if json.Unmarshal(data, &token) != nil || token.Value == "" || strings.ContainsAny(token.Value, " \t\r\n") {
		return "", errors.New("Node-RED returned an invalid access token")
	}
	if token.ExpiresIn > 0 {
		ttl := time.Duration(min(token.ExpiresIn, 86400)) * time.Second
		c.tokens.mu.Lock()
		if c.tokens.byDestination == nil {
			c.tokens.byDestination = make(map[string]cachedToken)
		}
		c.tokens.byDestination[c.destination] = cachedToken{c.credentials.Version, token.Value, time.Now().Add(ttl - min(ttl/10, 30*time.Second))}
		c.tokens.mu.Unlock()
	}
	return token.Value, nil
}

func (c *Client) request(ctx context.Context, method, path, contentType, token string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base.JoinPath(path).String(), bytes.NewReader(body))
	if err != nil {
		return 0, nil, errors.New("could not construct Node-RED request")
	}
	if path == "flows" {
		req.Header.Set("Node-RED-API-Version", "v2")
		if method == http.MethodPost {
			req.Header.Set("Node-RED-Deployment-Type", "flows")
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, errors.New("Node-RED request failed; check connectivity and TLS trust")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, nil, nil
	}
	if method == http.MethodPost && path == "flows" {
		// Once the server accepts the deployment, the response body is optional to us.
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil || len(data) > responseLimit {
		return 0, nil, errors.New("could not read Node-RED response or response exceeded 32 MiB")
	}
	return resp.StatusCode, data, nil
}
