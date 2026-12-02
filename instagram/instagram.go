// Package instagram is the plugin for Instagram profile feeds.
// Instagram has no public feed; the profile page serves its recent-post grid
// only to crawler user-agents, embedded in the web client's Relay payload.
// Treat it as best-effort.
package instagram

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/metruzanca/nanoflux/pluginapi"
)

// Name is the plugin's stable identifier.
const Name = "instagram"

// readme is the plugin's Markdown documentation, shown in the app's docs modal.
//
//go:embed readme.md
var readme string

// userAgent is the crawler identity Instagram serves the logged-out post grid
// to. A normal browser user-agent gets a login wall with no posts. It is
// declared via Meta so the host sends it for this plugin's mediated requests.
const userAgent = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"

// instagramEpoch is the millisecond epoch Instagram's media ids are offset from.
const instagramEpoch = 1314220021721

// shortcodeAlphabet is Instagram's URL-safe base64 variant.
const shortcodeAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// hosts lists hosts treated as Instagram profile pages. A var so tests can
// inject a mock host.
var hosts = []string{"instagram.com", "www.instagram.com", "m.instagram.com"}

var (
	fullNameRe       = regexp.MustCompile(`"full_name":"((?:[^"\\]|\\.)*)"`)
	titleRe          = regexp.MustCompile(`<title>([^<]*)</title>`)
	titleSuffixRe    = regexp.MustCompile(`\s*\(\s*@[^)]*\)\s*[•·]\s*Instagram.*$`)
	nodeMarker       = []byte(`{"__typename":"XIGPolaris`)
	reservedSegments = map[string]bool{
		"p": true, "reel": true, "reels": true, "tv": true, "stories": true,
		"explore": true, "accounts": true, "direct": true, "about": true,
		"legal": true, "developer": true, "api": true, "graphql": true,
		"web": true, "challenge": true, "session": true, "emails": true,
		"oauth": true, "privacy": true, "terms": true, "help": true,
		"blog": true, "press": true, "jobs": true, "directory": true,
		"nametag": true, "location": true, "music": true, "topics": true,
		"invites": true, "ar": true, "creators": true, "settings": true,
		"notifications": true, "login": true, "signup": true, "logout": true,
	}
)

// Plugin is the Instagram Fetcher.
type Plugin struct{}

var (
	_ pluginapi.Fetcher      = Plugin{}
	_ pluginapi.IconProvider = Plugin{}
	_ pluginapi.Renderer     = Plugin{}
	_ pluginapi.Decoration   = Plugin{}
)

// Icon returns the built-in Instagram icon for an Instagram host.
func (Plugin) Icon(string) (string, []byte) {
	return "image/svg+xml", []byte(instagramIcon)
}

const instagramIcon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="#9aa3b2" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="2" width="20" height="20" rx="5" ry="5"/><path d="M16 11.37A4 4 0 1 1 12.63 8 4 4 0 0 1 16 11.37z"/><line x1="17.5" y1="6.5" x2="17.51" y2="6.5"/></svg>`

func (Plugin) Meta() pluginapi.Meta {
	return pluginapi.Meta{
		Name:       Name,
		APIVersion: pluginapi.APIVersion,
		UserAgent:  userAgent,
		Summary:    "Instagram profiles: best-effort fetch of the recent post grid",
	}
}

// Docs returns this plugin's Markdown documentation.
func (Plugin) Docs() string { return readme }

func (Plugin) Match(u *url.URL, cap pluginapi.Capability) bool {
	// Honour the capability: a plugin that ignores it would spuriously claim
	// every URL-matched capability the registry asks about.
	switch cap {
	case pluginapi.CapDiscover, pluginapi.CapFetch:
		return isProfileURL(u)
	case pluginapi.CapIcon:
		return u != nil && isHost(u.Hostname())
	case pluginapi.CapRender, pluginapi.CapDecorate:
		kind, _ := mediaLinkURL(u)
		return kind != ""
	default:
		return false
	}
}

// Discover: the profile URL is itself the feed URL.
func (Plugin) Discover(_ context.Context, pageURL string, _ pluginapi.Host) ([]pluginapi.Candidate, error) {
	u, err := url.Parse(pageURL)
	if err != nil || !isProfileURL(u) {
		return nil, pluginapi.ErrUnsupportedCapability
	}
	return []pluginapi.Candidate{{
		FeedURL: pageURL,
		Title:   handleFromURL(u),
		HomeURL: pageURL,
	}}, nil
}

// Fetch scrapes the profile page and extracts its embedded recent posts.
func (p Plugin) Fetch(ctx context.Context, req pluginapi.FetchRequest, h pluginapi.Host) (pluginapi.Result, error) {
	resp, err := h.Do(ctx, pluginapi.HTTPRequest{Method: "GET", URL: req.URL})
	if err != nil {
		return pluginapi.Result{}, err
	}
	if resp.RateLimited {
		return pluginapi.Result{}, &pluginapi.RateLimit{URL: req.URL, Status: resp.Status, RetryAfter: resp.RetryAfter}
	}
	if resp.Status >= 400 {
		return pluginapi.Result{}, &pluginapi.StatusError{Code: resp.Status, URL: req.URL}
	}

	u, _ := url.Parse(req.URL)
	handle := handleFromURL(u)
	posts := postsFromPage(resp.Body)
	if len(posts) == 0 {
		return pluginapi.Result{}, errors.New("no posts found on profile page")
	}
	return pluginapi.Result{
		Feed:  pluginapi.Feed{Title: displayName(resp.Body, handle), HomeURL: req.URL},
		Items: posts,
	}, nil
}

// Render resolves an Instagram media link to its embeddable player, so a reel
// or video post opens as played media instead of a still image. A /p/ link is
// embedded only when the item is known to be a video, since most /p/ links are
// photos that should keep their image view.
func (Plugin) Render(_ context.Context, req pluginapi.RenderRequest, _ pluginapi.Host) (pluginapi.Media, error) {
	kind, code := mediaLink(req.Link)
	if code == "" {
		return pluginapi.Media{}, nil
	}
	if kind == "p" && req.Kind != pluginapi.KindVideo && !hasCategory(req.Categories, pluginapi.CategoryTypeVideo) {
		return pluginapi.Media{}, nil
	}
	if kind == "reels" {
		kind = "reel"
	}
	return pluginapi.Media{EmbedSrc: "https://www.instagram.com/" + kind + "/" + code + "/embed/"}, nil
}

// Decorate classifies a video post as a video card, so its row shows the play
// badge even when the stored thumbnail looks like a photo. A reel or tv link
// always is a video; a /p/ link is one when fetch tagged the item type:video.
func (Plugin) Decorate(_ context.Context, req pluginapi.DecorateRequest) ([]pluginapi.Decorated, error) {
	out := make([]pluginapi.Decorated, 0, len(req.Items))
	for i, it := range req.Items {
		kind, _ := mediaLink(it.Link)
		if kind == "" {
			continue
		}
		if kind != "p" || hasCategory(it.Categories, pluginapi.CategoryTypeVideo) {
			out = append(out, pluginapi.Decorated{Index: i, Kind: pluginapi.KindVideo})
		}
	}
	return out, nil
}

func hasCategory(cats []string, want string) bool {
	for _, c := range cats {
		if c == want {
			return true
		}
	}
	return false
}

// mediaLink returns the post-type segment and shortcode of an Instagram media
// URL, or "" when the URL is not one. Supported segments are /p/, /reel/,
// /reels/ and /tv/.
func mediaLink(raw string) (kind, code string) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", ""
	}
	return mediaLinkURL(u)
}

func mediaLinkURL(u *url.URL) (kind, code string) {
	if u == nil || !isHost(u.Hostname()) {
		return "", ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 {
		return "", ""
	}
	kind = strings.ToLower(parts[0])
	switch kind {
	case "p", "reel", "reels", "tv":
	default:
		return "", ""
	}
	code = parts[1]
	if code == "" {
		return "", ""
	}
	for _, r := range code {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return "", ""
		}
	}
	return kind, code
}

func isHost(host string) bool {
	host = strings.ToLower(host)
	for _, h := range hosts {
		if host == h {
			return true
		}
	}
	return false
}

// isProfileURL reports whether u is an Instagram profile page
// (instagram.com/<handle>), not a post, story, explore, or other page.
func isProfileURL(u *url.URL) bool {
	if u == nil || !isHost(u.Hostname()) {
		return false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 1 || parts[0] == "" {
		return false
	}
	if reservedSegments[strings.ToLower(parts[0])] {
		return false
	}
	handle := strings.TrimPrefix(parts[0], "@")
	if handle == "" {
		return false
	}
	for _, r := range handle {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_') {
			return false
		}
	}
	return true
}

func handleFromURL(u *url.URL) string {
	return strings.TrimPrefix(strings.Trim(strings.Trim(u.Path, "/"), "/"), "@")
}

// node is the subset of a Polaris timeline media node the scraper uses.
type node struct {
	PK          string `json:"pk"`
	Typename    string `json:"__typename"`
	ProductType string `json:"product_type"`
	MediaType   int    `json:"media_type"`
	Caption     *struct {
		Text string `json:"text"`
	} `json:"caption"`
}

// isVideo reports whether the grid node is a video: a reel, or any other node
// Instagram marks as video media. A non-reel video keeps its /p/ permalink but
// still plays in the modal through the embed player.
func (n node) isVideo() bool {
	return n.ProductType == "clips" || n.MediaType == 2 || n.Typename == "XIGPolarisVideoMedia"
}

// postsFromPage extracts the media nodes embedded in the page's Relay prefetch
// payload, ordered as the grid shows them, deduped by id.
func postsFromPage(body []byte) []pluginapi.Item {
	seen := map[string]bool{}
	var items []pluginapi.Item
	for i := 0; i < len(body); {
		j := bytes.Index(body[i:], nodeMarker)
		if j < 0 {
			break
		}
		start := i + j
		end := scanJSONObject(body, start)
		if end < 0 {
			break
		}
		i = end + 1
		var n node
		if err := json.Unmarshal(body[start:end+1], &n); err != nil {
			continue
		}
		if n.PK == "" || seen[n.PK] {
			continue
		}
		seen[n.PK] = true
		items = append(items, itemFor(n))
	}
	return items
}

// scanJSONObject returns the index of the brace closing the JSON object starting
// at start, or -1. It tracks string state so braces in captions don't miscount.
func scanJSONObject(b []byte, start int) int {
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(b); i++ {
		c := b[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func itemFor(n node) pluginapi.Item {
	code := shortcode(n.PK)
	link := "https://www.instagram.com/p/" + code + "/"
	video := n.isVideo()
	if n.ProductType == "clips" {
		link = "https://www.instagram.com/reel/" + code + "/"
	}
	caption := ""
	if n.Caption != nil {
		caption = n.Caption.Text
	}
	it := pluginapi.Item{
		GUID:  "instagram:" + n.PK,
		Title: postTitle(caption),
		Link:  link,
	}
	if t := mediaTime(n.PK); !t.IsZero() {
		it.PublishedAt = t.UTC().Format("2006-01-02 15:04:05")
	}
	// The cdn thumbnail URLs are signed and expire, so store the stable media
	// endpoint instead; it redirects to a fresh signed URL on load.
	if code != "" {
		it.ImageURL = "https://www.instagram.com/p/" + code + "/media/?size=l"
	}
	if video {
		// The embed player is the modal's media, so the body is the caption
		// alone; the image stays the card thumbnail and the player poster.
		it.Summary = summaryHTML("", caption)
		it.Categories = []string{pluginapi.CategoryTypeVideo}
	} else {
		// The grid markup has no caption/thumbnail split, so the image also goes
		// into the body; without it the modal would show only the caption text.
		it.Summary = summaryHTML(it.ImageURL, caption)
	}
	return it
}

// summaryHTML renders an item's body: its image (when there is one) followed by
// the escaped caption, so the item modal shows the picture, not just hashtags.
func summaryHTML(imageURL, caption string) string {
	var b strings.Builder
	if imageURL != "" {
		b.WriteString(`<img src="`)
		b.WriteString(html.EscapeString(imageURL))
		b.WriteString(`" alt="">`)
	}
	if caption != "" {
		b.WriteString(`<p>`)
		b.WriteString(strings.ReplaceAll(html.EscapeString(caption), "\n", "<br>"))
		b.WriteString(`</p>`)
	}
	return b.String()
}

// shortcode encodes a media id into Instagram's URL shortcode. "" for an
// unparseable id.
func shortcode(pk string) string {
	n, err := strconv.ParseUint(pk, 10, 64)
	if err != nil || n == 0 {
		return ""
	}
	var b [11]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = shortcodeAlphabet[n&63]
		n >>= 6
	}
	return string(b[i:])
}

// mediaTime recovers a post's publish time from its media id, approximate to
// within about a minute (the date is exact).
func mediaTime(pk string) time.Time {
	n, err := strconv.ParseInt(pk, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.UnixMilli((n >> 23) + instagramEpoch).UTC()
}

func postTitle(text string) string {
	title := text
	if i := strings.IndexByte(title, '\n'); i >= 0 {
		title = title[:i]
	}
	title = strings.TrimSpace(title)
	if len([]rune(title)) > 100 {
		title = string([]rune(title)[:99]) + "…"
	}
	return title
}

// displayName extracts the profile's display name from the embedded user object
// ("full_name"), falling back to the page <title> with its suffix stripped, then
// the handle.
func displayName(body []byte, handle string) string {
	if m := fullNameRe.FindSubmatch(body); len(m) == 2 {
		if name := unescapeJSONString(string(m[1])); name != "" {
			return name
		}
	}
	if m := titleRe.FindSubmatch(body); len(m) == 2 {
		title := html.UnescapeString(string(m[1]))
		title = strings.TrimSpace(titleSuffixRe.ReplaceAllString(title, ""))
		if title != "" {
			return title
		}
	}
	return handle
}

func unescapeJSONString(s string) string {
	var out string
	if err := json.Unmarshal([]byte(`"`+s+`"`), &out); err != nil {
		return s
	}
	return out
}
