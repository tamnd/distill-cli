package distill_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tamnd/distill-cli/distill"
)

const testRSS = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
  <channel>
    <title>Distill</title>
    <link>https://distill.pub</link>
    <description>Homepage articles from Distill</description>
    <item>
      <title>Attention and Augmented Recurrent Neural Networks</title>
      <link>https://distill.pub/2016/augmented-rnns</link>
      <description>A gentle introduction to attention and its use in recurrent networks.</description>
      <guid>https://distill.pub/2016/augmented-rnns</guid>
      <pubDate>Mon, 07 Sep 2016 00:00:00 +0000</pubDate>
    </item>
    <item>
      <title>Understanding Convolutions on Graphs</title>
      <link>https://distill.pub/2021/understanding-gnns</link>
      <description>Understanding the building blocks and design choices of graph neural networks.</description>
      <guid>https://distill.pub/2021/understanding-gnns</guid>
      <pubDate>Thu, 02 Sep 2021 20:00:00 +0000</pubDate>
    </item>
    <item>
      <title>A Gentle Introduction to Graph Neural Networks</title>
      <link>https://distill.pub/2021/gnn-intro</link>
      <description>What components are needed for building learning algorithms that leverage the structure and properties of graphs?</description>
      <guid>https://distill.pub/2021/gnn-intro</guid>
      <pubDate>Thu, 02 Sep 2021 20:00:00 +0000</pubDate>
    </item>
  </channel>
</rss>`

func newTestServer(t *testing.T, body string, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("request carried no User-Agent")
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func newTestClient(baseURL string) *distill.Client {
	cfg := distill.Config{
		BaseURL:   baseURL,
		UserAgent: distill.DefaultUserAgent,
		RateLimit: 0,
		Retries:   2,
	}
	return distill.NewClient(cfg)
}

func TestLatest(t *testing.T) {
	srv := newTestServer(t, testRSS, http.StatusOK)
	defer srv.Close()

	c := newTestClient(srv.URL)
	articles, err := c.Latest(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(articles) != 3 {
		t.Fatalf("got %d articles, want 3", len(articles))
	}
	if articles[0].Title != "Attention and Augmented Recurrent Neural Networks" {
		t.Errorf("first title = %q", articles[0].Title)
	}
	if articles[0].URL != "https://distill.pub/2016/augmented-rnns" {
		t.Errorf("first url = %q", articles[0].URL)
	}
}

func TestLatestLimit(t *testing.T) {
	srv := newTestServer(t, testRSS, http.StatusOK)
	defer srv.Close()

	c := newTestClient(srv.URL)
	articles, err := c.Latest(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(articles) != 2 {
		t.Fatalf("got %d articles, want 2", len(articles))
	}
}

func TestSearch(t *testing.T) {
	srv := newTestServer(t, testRSS, http.StatusOK)
	defer srv.Close()

	c := newTestClient(srv.URL)
	hits, err := c.Search(context.Background(), "graph", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2", len(hits))
	}
	for _, h := range hits {
		if !strings.Contains(strings.ToLower(h.Title+h.Abstract), "graph") {
			t.Errorf("unexpected hit: %q", h.Title)
		}
	}
}

func TestSearchLimit(t *testing.T) {
	srv := newTestServer(t, testRSS, http.StatusOK)
	defer srv.Close()

	c := newTestClient(srv.URL)
	hits, err := c.Search(context.Background(), "graph", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("got %d hits, want 1", len(hits))
	}
}

func TestGetRetriesOn503(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("recovered"))
	}))
	defer srv.Close()

	cfg := distill.Config{
		BaseURL:   srv.URL,
		UserAgent: distill.DefaultUserAgent,
		RateLimit: 0,
		Retries:   5,
	}
	c := distill.NewClient(cfg)

	start := time.Now()
	body, err := c.Get(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "recovered" {
		t.Errorf("body = %q after retries", body)
	}
	if hits != 3 {
		t.Errorf("server saw %d hits, want 3", hits)
	}
	if time.Since(start) < 500*time.Millisecond {
		t.Error("retries did not back off")
	}
}

func TestUserAgent(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	cfg := distill.Config{
		BaseURL:   srv.URL,
		UserAgent: "myagent/1.0",
		RateLimit: 0,
		Retries:   1,
	}
	c := distill.NewClient(cfg)
	if _, err := c.Get(context.Background(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if got != "myagent/1.0" {
		t.Errorf("User-Agent = %q, want %q", got, "myagent/1.0")
	}
}
