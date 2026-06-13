// Package distill is the library behind the distill command line:
// the HTTP client, request shaping, and the typed data models for distill.pub.
//
// The Client here is the spine every command shares. It sets a real
// User-Agent, paces requests so a busy session stays polite, and retries the
// transient failures (429 and 5xx) that any public site throws under load.
package distill

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultUserAgent identifies the client to distill.pub.
const DefaultUserAgent = "distill/dev (+https://github.com/tamnd/distill-cli)"

// DefaultBaseURL is the canonical distill.pub base URL.
const DefaultBaseURL = "https://distill.pub"

// Config holds constructor parameters.
type Config struct {
	BaseURL   string
	UserAgent string
	RateLimit time.Duration
	Retries   int
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		BaseURL:   DefaultBaseURL,
		UserAgent: DefaultUserAgent,
		RateLimit: 200 * time.Millisecond,
		Retries:   5,
	}
}

// Client talks to distill.pub over HTTP.
type Client struct {
	HTTP      *http.Client
	cfg       Config
	last      time.Time
}

// NewClient returns a Client configured from cfg.
func NewClient(cfg Config) *Client {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = DefaultUserAgent
	}
	if cfg.RateLimit == 0 {
		cfg.RateLimit = 200 * time.Millisecond
	}
	if cfg.Retries == 0 {
		cfg.Retries = 5
	}
	return &Client{
		HTTP: &http.Client{Timeout: 30 * time.Second},
		cfg:  cfg,
	}
}

// Article is the record emitted for a distill.pub article.
type Article struct {
	Title     string `json:"title"`
	Authors   string `json:"authors"`
	Abstract  string `json:"abstract"`
	Published string `json:"published"`
	DOI       string `json:"doi"`
	URL       string `json:"url"`
}

// rssChannel models the RSS feed returned by distill.pub/rss.xml.
type rssChannel struct {
	XMLName xml.Name  `xml:"channel"`
	Items   []rssItem `xml:"item"`
}

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Channel rssChannel `xml:"channel"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	// dc:creator is not in the standard RSS namespace here; distill.pub omits it
	// so Authors stays empty unless the feed adds it in future.
	Creator string `xml:"creator"`
}

// Latest fetches the RSS feed and returns up to limit articles.
// limit <= 0 returns all articles in the feed.
func (c *Client) Latest(ctx context.Context, limit int) ([]Article, error) {
	body, err := c.Get(ctx, c.cfg.BaseURL+"/rss.xml")
	if err != nil {
		return nil, fmt.Errorf("fetch rss: %w", err)
	}
	var feed rssFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, fmt.Errorf("parse rss: %w", err)
	}
	items := feed.Channel.Items
	if limit > 0 && limit < len(items) {
		items = items[:limit]
	}
	out := make([]Article, 0, len(items))
	for _, it := range items {
		out = append(out, rssItemToArticle(it))
	}
	return out, nil
}

// Search returns articles whose title or abstract contains query (case-insensitive).
// It fetches the full feed first, then filters in memory.
// limit <= 0 returns all matching articles.
func (c *Client) Search(ctx context.Context, query string, limit int) ([]Article, error) {
	all, err := c.Latest(ctx, 0)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(query)
	var out []Article
	for _, a := range all {
		if strings.Contains(strings.ToLower(a.Title), q) ||
			strings.Contains(strings.ToLower(a.Abstract), q) {
			out = append(out, a)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// Get fetches url and returns the response body. It paces and retries according
// to the client's settings. The caller owns nothing extra; the body is read
// fully and closed here.
func (c *Client) Get(ctx context.Context, url string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.cfg.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff(attempt)):
			}
		}
		body, retry, err := c.do(ctx, url)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if !retry {
			return nil, err
		}
	}
	return nil, fmt.Errorf("get %s: %w", url, lastErr)
}

func (c *Client) do(ctx context.Context, url string) (body []byte, retry bool, err error) {
	c.pace()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, true, fmt.Errorf("http %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("http %d", resp.StatusCode)
	}

	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, true, err
	}
	return b, false, nil
}

// pace blocks until at least RateLimit has passed since the previous request.
func (c *Client) pace() {
	if c.cfg.RateLimit <= 0 {
		return
	}
	if wait := c.cfg.RateLimit - time.Since(c.last); wait > 0 {
		time.Sleep(wait)
	}
	c.last = time.Now()
}

func backoff(attempt int) time.Duration {
	d := time.Duration(attempt) * 500 * time.Millisecond
	if d > 5*time.Second {
		d = 5 * time.Second
	}
	return d
}

// rssItemToArticle maps an rssItem to the public Article type.
func rssItemToArticle(it rssItem) Article {
	// The distill.pub RSS does not carry a DOI element; derive it from the URL
	// path when possible. Articles at /YYYY/slug map to 10.23915/distill.YYYYNN
	// but that mapping is not deterministic from the feed alone, so we leave DOI
	// empty and fill URL from the link/guid.
	u := it.Link
	if u == "" {
		u = it.GUID
	}
	pub := parseRSSDate(it.PubDate)
	return Article{
		Title:     strings.TrimSpace(it.Title),
		Authors:   strings.TrimSpace(it.Creator),
		Abstract:  strings.TrimSpace(it.Description),
		Published: pub,
		DOI:       "",
		URL:       u,
	}
}

// parseRSSDate parses the RFC 1123 / RFC 2822 date used in RSS pubDate fields
// and returns an RFC 3339 string. Returns the raw string on parse failure.
func parseRSSDate(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	formats := []string{
		time.RFC1123Z,
		time.RFC1123,
		"Mon, 02 Jan 2006 15:4:5 Z07:00",
		"Mon, 02 Jan 2006 15:4:5 MST",
		"02 Jan 2006 15:04:05 -0700",
		"Mon, 02 Jan 2006 15:04:05 Z",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return s
}
