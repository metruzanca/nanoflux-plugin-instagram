package instagram

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/metruzanca/nanoflux/pluginapi"
)

type hostFunc func(context.Context, pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error)

func (h hostFunc) Do(ctx context.Context, req pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error) {
	return h(ctx, req)
}
func (hostFunc) Now() time.Time      { return time.Now().UTC() }
func (hostFunc) Logf(string, ...any) {}

func TestIsProfileURL(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"https://www.instagram.com/metru.dev", true},
		{"https://instagram.com/metru.dev/", true},
		{"https://instagram.com/p/abc", false},
		{"https://instagram.com/reel/abc", false},
		{"https://instagram.com/explore", false},
		{"https://instagram.com/", false},
		{"https://example.com/metru.dev", false},
	}
	for _, c := range cases {
		u, _ := url.Parse(c.raw)
		if got := isProfileURL(u); got != c.want {
			t.Errorf("isProfileURL(%q) = %v, want %v", c.raw, got, c.want)
		}
	}
}

func TestShortcode(t *testing.T) {
	// 3 is "D" in the shortcode alphabet.
	if got := shortcode("3"); got != "D" {
		t.Errorf("shortcode(3) = %q, want D", got)
	}
	if got := shortcode("0"); got != "" {
		t.Errorf("shortcode(0) = %q, want empty", got)
	}
	if got := shortcode("x"); got != "" {
		t.Errorf("invalid should be empty, got %q", got)
	}
}

func TestMediaTime(t *testing.T) {
	// Media id 2100351958167220547 decodes via (id>>23)+epoch.
	got := mediaTime("2100351958167220547")
	if got.IsZero() {
		t.Fatal("expected a time")
	}
	if !mediaTime("bad").IsZero() {
		t.Error("invalid id should give zero time")
	}
}

func TestDisplayName(t *testing.T) {
	body := []byte(`<html><head><title>Wyatt Cheng (@wc) • Instagram photos and videos</title></head></html>`)
	if got := displayName(body, "wc"); got != "Wyatt Cheng" {
		t.Errorf("displayName = %q", got)
	}
	body2 := []byte(`{"full_name":"Wyatt Cheng"}`)
	if got := displayName(body2, "wc"); got != "Wyatt Cheng" {
		t.Errorf("displayName from full_name = %q", got)
	}
}

func TestFetchProfile(t *testing.T) {
	body := `{"__typename":"XIGPolarisVideoMedia","pk":"2100351958167220547","product_type":"clips","media_type":2,"caption":{"text":"my caption"}}`
	h := hostFunc(func(_ context.Context, req pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error) {
		return pluginapi.HTTPResponse{Status: 200, Body: []byte(body)}, nil
	})
	res, err := Plugin{}.Fetch(context.Background(), pluginapi.FetchRequest{URL: "https://www.instagram.com/metru.dev"}, h)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(res.Items))
	}
	it := res.Items[0]
	if it.GUID != "instagram:2100351958167220547" {
		t.Errorf("guid = %q", it.GUID)
	}
	if it.Title != "my caption" {
		t.Errorf("title = %q", it.Title)
	}
	// A reel embeds its player, so the image stays the card thumbnail and the
	// body carries the caption alone.
	if strings.Contains(it.Summary, "<img") {
		t.Errorf("reel summary should not repeat the image, got %q", it.Summary)
	}
	if !strings.Contains(it.Summary, "my caption") {
		t.Errorf("summary should carry the caption, got %q", it.Summary)
	}
	if !contains(it.Categories, pluginapi.CategoryTypeVideo) {
		t.Errorf("categories = %v, want type:video", it.Categories)
	}
	if !hasPrefix(it.Link, "https://www.instagram.com/reel/") {
		t.Errorf("clip link = %q", it.Link)
	}
	if it.ImageURL == "" {
		t.Error("image should be the stable media endpoint")
	}
}

func TestFetchNonReelVideo(t *testing.T) {
	body := `{"__typename":"XIGPolarisVideoMedia","pk":"2100351958167220547","product_type":"feed","media_type":2,"caption":{"text":"a video"}}`
	h := hostFunc(func(_ context.Context, req pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error) {
		return pluginapi.HTTPResponse{Status: 200, Body: []byte(body)}, nil
	})
	res, err := Plugin{}.Fetch(context.Background(), pluginapi.FetchRequest{URL: "https://www.instagram.com/metru.dev"}, h)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	it := res.Items[0]
	if !hasPrefix(it.Link, "https://www.instagram.com/p/") {
		t.Errorf("non-reel video link = %q", it.Link)
	}
	if strings.Contains(it.Summary, "<img") {
		t.Errorf("video summary should not repeat the image, got %q", it.Summary)
	}
	if !contains(it.Categories, pluginapi.CategoryTypeVideo) {
		t.Errorf("categories = %v, want type:video", it.Categories)
	}
}

func TestFetchImagePost(t *testing.T) {
	body := `{"__typename":"XIGPolarisImageMedia","pk":"2100351958167220547","product_type":"feed","media_type":1,"caption":{"text":"a photo"}}`
	h := hostFunc(func(_ context.Context, req pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error) {
		return pluginapi.HTTPResponse{Status: 200, Body: []byte(body)}, nil
	})
	res, err := Plugin{}.Fetch(context.Background(), pluginapi.FetchRequest{URL: "https://www.instagram.com/metru.dev"}, h)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	it := res.Items[0]
	if !hasPrefix(it.Link, "https://www.instagram.com/p/") {
		t.Errorf("image link = %q", it.Link)
	}
	if !strings.Contains(it.Summary, "<img") {
		t.Errorf("image summary should carry the image, got %q", it.Summary)
	}
	if contains(it.Categories, pluginapi.CategoryTypeVideo) {
		t.Errorf("image post should not be type:video, got %v", it.Categories)
	}
}

func TestMediaCapabilities(t *testing.T) {
	cases := []struct {
		raw   string
		media bool
		feed  bool
	}{
		{"https://www.instagram.com/reel/DgKo5-lzEXW/", true, false},
		{"https://instagram.com/reels/DgKo5-lzEXW/", true, false},
		{"https://www.instagram.com/p/DgdB5BjNPp0/", true, false},
		{"https://www.instagram.com/tv/abcDEF/", true, false},
		{"https://www.instagram.com/metru.dev", false, true},
		{"https://example.com/reel/DgKo5-lzEXW/", false, false},
	}
	for _, c := range cases {
		u, _ := url.Parse(c.raw)
		if got := (Plugin{}).Match(u, pluginapi.CapRender); got != c.media {
			t.Errorf("Match(%q, CapRender) = %v, want %v", c.raw, got, c.media)
		}
		if got := (Plugin{}).Match(u, pluginapi.CapDecorate); got != c.media {
			t.Errorf("Match(%q, CapDecorate) = %v, want %v", c.raw, got, c.media)
		}
		if got := (Plugin{}).Match(u, pluginapi.CapFetch); got != c.feed {
			t.Errorf("Match(%q, CapFetch) = %v, want %v", c.raw, got, c.feed)
		}
	}
}

func TestRenderEmbedsVideos(t *testing.T) {
	cases := []struct {
		name string
		req  pluginapi.RenderRequest
		want string
	}{
		{
			name: "reel",
			req:  pluginapi.RenderRequest{Link: "https://www.instagram.com/reel/DgKo5-lzEXW/"},
			want: "https://www.instagram.com/reel/DgKo5-lzEXW/embed/",
		},
		{
			name: "plural reels",
			req:  pluginapi.RenderRequest{Link: "https://www.instagram.com/reels/DgKo5-lzEXW/"},
			want: "https://www.instagram.com/reel/DgKo5-lzEXW/embed/",
		},
		{
			name: "tv",
			req:  pluginapi.RenderRequest{Link: "https://www.instagram.com/tv/abcDEF/"},
			want: "https://www.instagram.com/tv/abcDEF/embed/",
		},
		{
			name: "post video by kind",
			req:  pluginapi.RenderRequest{Link: "https://www.instagram.com/p/DgdB5BjNPp0/", Kind: pluginapi.KindVideo},
			want: "https://www.instagram.com/p/DgdB5BjNPp0/embed/",
		},
		{
			name: "post video by category",
			req:  pluginapi.RenderRequest{Link: "https://www.instagram.com/p/DgdB5BjNPp0/", Categories: []string{pluginapi.CategoryTypeVideo}},
			want: "https://www.instagram.com/p/DgdB5BjNPp0/embed/",
		},
		{
			name: "plain photo",
			req:  pluginapi.RenderRequest{Link: "https://www.instagram.com/p/DgdB5BjNPp0/"},
			want: "",
		},
		{
			name: "profile",
			req:  pluginapi.RenderRequest{Link: "https://www.instagram.com/metru.dev"},
			want: "",
		},
	}
	for _, c := range cases {
		m, err := (Plugin{}).Render(context.Background(), c.req, nil)
		if err != nil {
			t.Fatalf("%s: Render: %v", c.name, err)
		}
		if m.EmbedSrc != c.want {
			t.Errorf("%s: EmbedSrc = %q, want %q", c.name, m.EmbedSrc, c.want)
		}
	}
}

func TestDecorateClassifiesVideos(t *testing.T) {
	req := pluginapi.DecorateRequest{Items: []pluginapi.Item{
		{Link: "https://www.instagram.com/reel/DgKo5-lzEXW/"},
		{Link: "https://www.instagram.com/p/DgdB5BjNPp0/", Categories: []string{pluginapi.CategoryTypeVideo}},
		{Link: "https://www.instagram.com/p/DgIxT9JG6no/"},
		{Link: "https://www.instagram.com/metru.dev"},
	}}
	decs, err := (Plugin{}).Decorate(context.Background(), req)
	if err != nil {
		t.Fatalf("Decorate: %v", err)
	}
	got := map[int]pluginapi.ItemKind{}
	for _, d := range decs {
		got[d.Index] = d.Kind
	}
	if got[0] != pluginapi.KindVideo || got[1] != pluginapi.KindVideo {
		t.Errorf("video decorations = %v, want 0 and 1 as KindVideo", got)
	}
	if _, ok := got[2]; ok {
		t.Errorf("plain photo should not be decorated, got %v", got[2])
	}
	if _, ok := got[3]; ok {
		t.Errorf("profile should not be decorated")
	}
}

func TestSummaryHTMLEscapesCaption(t *testing.T) {
	got := summaryHTML("https://example.com/i.jpg", "a <b> & c")
	if !strings.Contains(got, `src="https://example.com/i.jpg"`) {
		t.Errorf("summary should hold the image: %q", got)
	}
	if !strings.Contains(got, "a &lt;b&gt; &amp; c") || strings.Contains(got, "<b>") {
		t.Errorf("caption should be escaped: %q", got)
	}
	if noImg := summaryHTML("", "just text"); noImg != "<p>just text</p>" {
		t.Errorf("summary without an image = %q", noImg)
	}
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func TestIconCapability(t *testing.T) {
	u, _ := url.Parse("https://www.instagram.com/someone")
	if !(Plugin{}).Match(u, pluginapi.CapIcon) {
		t.Fatal("Instagram host should match CapIcon")
	}
	mime, data := (Plugin{}).Icon(u.String())
	if mime != "image/svg+xml" || len(data) == 0 {
		t.Fatalf("icon = %q, %d bytes", mime, len(data))
	}
}
