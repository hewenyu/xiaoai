package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultBaseURL = "https://openrouter.ai"

	defaultHTTPTimeout   = 15 * time.Second
	maxEndpointsBodySize = 8 << 20
)

type Client struct {
	baseURL    string
	httpClient *http.Client
}

type Option func(*Client)

func WithBaseURL(baseURL string) Option {
	return func(c *Client) { c.baseURL = strings.TrimRight(baseURL, "/") }
}

func WithHTTPClient(httpClient *http.Client) Option {
	return func(c *Client) { c.httpClient = httpClient }
}

func NewClient(opts ...Option) *Client {
	c := &Client{
		baseURL:    DefaultBaseURL,
		httpClient: &http.Client{Timeout: defaultHTTPTimeout},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func SplitModelID(modelID string) (author, slug string, err error) {
	author, slug, ok := strings.Cut(modelID, "/")
	if !ok || author == "" || slug == "" || strings.Contains(slug, "/") || strings.ContainsAny(modelID, " \t\r\n") {
		return "", "", fmt.Errorf("模型 ID %q 不是 author/slug 形式", modelID)
	}
	return author, slug, nil
}

type endpointsResponse struct {
	Data struct {
		ID        string     `json:"id"`
		Endpoints []Endpoint `json:"endpoints"`
	} `json:"data"`
}

func (c *Client) ListEndpoints(ctx context.Context, apiKey, modelID string) ([]Endpoint, error) {
	author, slug, err := SplitModelID(modelID)
	if err != nil {
		return nil, err
	}
	target := fmt.Sprintf("%s/api/v1/models/%s/%s/endpoints", c.baseURL, url.PathEscape(author), url.PathEscape(slug))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("构造 %s 的 /endpoints 请求: %w", modelID, err)
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 的 /endpoints: %w", modelID, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxEndpointsBodySize))
		return nil, fmt.Errorf("%s 的 /endpoints 返回状态码 %d", modelID, res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxEndpointsBodySize+1))
	if err != nil {
		return nil, fmt.Errorf("读取 %s 的 /endpoints 响应: %w", modelID, err)
	}
	if len(body) > maxEndpointsBodySize {
		return nil, fmt.Errorf("%s 的 /endpoints 响应超过 %d 字节", modelID, maxEndpointsBodySize)
	}
	var parsed endpointsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 %s 的 /endpoints 响应: %w", modelID, err)
	}
	endpoints := parsed.Data.Endpoints
	for i := range endpoints {
		endpoints[i].Quantization = NormalizeQuantization(endpoints[i].Quantization)
		if endpoints[i].ModelID == "" {
			endpoints[i].ModelID = parsed.Data.ID
		}
		if endpoints[i].ModelID == "" {
			endpoints[i].ModelID = modelID
		}
	}
	return endpoints, nil
}
