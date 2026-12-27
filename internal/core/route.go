package core

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var tokenPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)
var chatPattern = regexp.MustCompile(`(?:^|/)c/([a-zA-Z0-9-]{8,160})/?$`)

func Origin(value string) (string, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" {
		return "", errors.New("A normal HTTPS URL without credentials is required.")
	}
	h := strings.ToLower(u.Hostname())
	if strings.ContainsAny(h, "\\ \t\r\n") || strings.HasSuffix(h, ".") {
		return "", errors.New("Ambiguous URL host.")
	}
	port := u.Port()
	if port != "" && port != "443" {
		return "", errors.New("Only standard HTTPS origins are supported.")
	}
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	return "https://" + h, nil
}
func CanonicalURL(raw string) (route, display, origin string, err error) {
	if len(raw) > 4096 || !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", "", "", errors.New("URL is invalid or too long.")
	}
	origin, err = Origin(raw)
	if err != nil {
		return
	}
	u, e := url.Parse(raw)
	if e != nil {
		err = e
		return
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	low := strings.ToLower(path)
	if strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(path, "\\") {
		err = errors.New("Encoded path separators are not supported.")
		return
	}
	for _, p := range strings.Split(u.Path, "/") {
		if p == "." || p == ".." {
			err = errors.New("Dot-segment URLs are not supported.")
			return
		}
	}
	if origin == "https://chatgpt.com" {
		match := chatPattern.FindStringSubmatch(path)
		if match == nil {
			err = errors.New("Open a saved ChatGPT conversation (a URL containing /c/), not a new-chat or project landing page.")
			return
		}
		route = origin + "/c/" + match[1]
		display = route
		return
	}
	route = origin + path
	display = route
	// Preserve query/fragment routing distinctions without storing raw URL secrets.
	if u.RawQuery != "" || u.Fragment != "" {
		route += "|opaque:" + Hash(u.RawQuery+"\x00"+u.EscapedFragment())
		display += " [query/fragment fingerprinted]"
	}
	return
}
func ValidateContext(c Context, allowed []string) (Source, error) {
	if c.Incognito {
		return Source{}, errors.New("Private/InPrivate capture is disabled.")
	}
	if !tokenPattern.MatchString(c.Profile) || !tokenPattern.MatchString(c.Session) || c.Tab < 0 {
		return Source{}, errors.New("Invalid profile/session/tab identity.")
	}
	route, display, origin, err := CanonicalURL(c.URL)
	if err != nil {
		return Source{}, err
	}
	approved := false
	for _, a := range allowed {
		if a == origin {
			approved = true
		}
	}
	if !approved {
		return Source{}, fmt.Errorf("Origin %s is not allowed. Add that exact HTTPS origin in desktop Settings first.", origin)
	}
	title := strings.TrimSpace(c.Title)
	if len(title) > 160 {
		title = string([]rune(title)[:min(len([]rune(title)), 80)])
	}
	title = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, title)
	if title == "" {
		title = display
	}
	return Source{Key: Hash(c.Profile + "\x00" + route), Route: route, DisplayURL: display, Origin: origin, Profile: c.Profile, Title: title, OriginalSession: c.Session, OriginalTab: c.Tab, BoundSession: c.Session, BoundTab: c.Tab}, nil
}
func Bound(j Job, c Context) bool {
	return j.Source.Profile == c.Profile && j.Source.BoundSession == c.Session && j.Source.BoundTab == c.Tab
}
func ContextTarget(c Context, s Source) string {
	return Hash(s.Key + "\x00" + c.Session + fmt.Sprint("/", c.Tab))
}
func ValidateSettings(s Settings) error {
	if s.Slots < 3 || s.Slots > 5 || s.KeepDelivered < 1 || s.KeepDelivered > 20 || s.KeepDays < 1 || s.KeepDays > 90 || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 7200 || s.MaxParallel < 1 || s.MaxParallel > 5 {
		return errors.New("Settings limits: 3–5 slots, 1–20 delivered records, 1–90 days, 1–7200 seconds, 1–5 parallel commands.")
	}
	if len(s.AllowedOrigins) == 0 || len(s.AllowedOrigins) > 20 || s.Directories == nil {
		return errors.New("At least one and at most twenty HTTPS origins are required.")
	}
	seen := map[string]bool{}
	for _, a := range s.AllowedOrigins {
		o, err := Origin(a)
		if err != nil || o != a || seen[a] {
			return errors.New("Origins must be unique exact HTTPS origins, without paths, queries, ports or trailing slashes.")
		}
		seen[a] = true
	}
	if len(s.PowerShell) > 2048 || strings.ContainsRune(s.PowerShell, 0) {
		return errors.New("Invalid PowerShell executable path.")
	}
	if len(s.Directories) > MaxJobs*4 {
		return errors.New("Too many saved directory bindings; clean up saved settings.")
	}
	for _, v := range s.Directories {
		if len(v) > 4096 || strings.ContainsRune(v, 0) {
			return errors.New("Invalid saved directory.")
		}
	}
	if s.ExtensionID != "" {
		if len(s.ExtensionID) != 32 || strings.Trim(s.ExtensionID, "abcdefghijklmnop") != "" {
			return errors.New("Edge extension ID must be exactly 32 letters a–p.")
		}
	}
	if _, _, err := ParseHotkey(s.ShowHotkey); err != nil {
		return err
	}
	if _, _, err := ParseHotkey(s.StopHotkey); err != nil {
		return err
	}
	if strings.EqualFold(s.ShowHotkey, s.StopHotkey) {
		return errors.New("Show and STOP shortcuts must differ.")
	}
	return nil
}
func ParseHotkey(s string) (mod, key uint32, err error) {
	if s == "" {
		err = errors.New("A shortcut is required.")
		return
	}
	parts := strings.Split(strings.ToUpper(s), "+")
	seen := map[string]bool{}
	for _, p := range parts[:len(parts)-1] {
		if seen[p] {
			err = errors.New("Duplicate shortcut modifier.")
			return
		}
		seen[p] = true
		switch p {
		case "CTRL":
			mod |= 2
		case "ALT":
			mod |= 1
		case "SHIFT":
			mod |= 4
		default:
			err = errors.New("Use Ctrl, Alt and/or Shift modifiers.")
			return
		}
	}
	k := parts[len(parts)-1]
	if len(k) != 1 || !((k[0] >= 'A' && k[0] <= 'Z') || (k[0] >= '0' && k[0] <= '9')) {
		err = errors.New("Shortcut key must be a letter or number.")
		return
	}
	key = uint32(k[0])
	if mod&3 != 3 {
		err = errors.New("Desktop shortcuts must include Ctrl+Alt; normal Copy/Paste shortcuts are never intercepted.")
	}
	return
}
