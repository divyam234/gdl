package engine

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// LoadCookiesFile loads a Netscape/Mozilla cookies.txt file into an http.CookieJar.
func LoadCookiesFile(path string) (http.CookieJar, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return jar, nil
	}
	path = ExpandPath(path)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	byHost := make(map[string][]*http.Cookie)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || (strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "#HttpOnly_")) {
			continue
		}
		httpOnly := false
		if strings.HasPrefix(line, "#HttpOnly_") {
			httpOnly = true
			line = strings.TrimPrefix(line, "#HttpOnly_")
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 7 {
			continue
		}
		domain := fields[0]
		cookiePath := fields[2]
		secure := strings.EqualFold(fields[3], "TRUE")
		expSec, _ := strconv.ParseInt(fields[4], 10, 64)
		name := fields[5]
		val := fields[6]

		c := &http.Cookie{
			Name:     name,
			Value:    val,
			Domain:   domain,
			Path:     cookiePath,
			Secure:   secure,
			HttpOnly: httpOnly,
		}
		if expSec > 0 {
			c.Expires = time.Unix(expSec, 0)
		}
		host := strings.TrimPrefix(domain, ".")
		scheme := "http"
		if secure {
			scheme = "https"
		}
		key := scheme + "://" + host
		byHost[key] = append(byHost[key], c)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	for rawURL, cookies := range byHost {
		u, err := url.Parse(rawURL)
		if err == nil {
			jar.SetCookies(u, cookies)
		}
	}
	return jar, nil
}

// NetrcEntry represents one machine entry in a .netrc file.
type NetrcEntry struct {
	Machine  string
	Login    string
	Password string
}

// Netrc holds parsed .netrc credentials.
type Netrc struct {
	entries []NetrcEntry
	def     *NetrcEntry
}

// LoadNetrc parses a .netrc file (defaults to ~/.netrc if path is empty).
func LoadNetrc(path string) (*Netrc, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return &Netrc{}, nil
		}
		path = filepath.Join(home, ".netrc")
	} else {
		path = ExpandPath(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Netrc{}, nil
		}
		return nil, err
	}

	n := &Netrc{}
	tokens := strings.Fields(string(data))
	var cur *NetrcEntry
	isDefault := false

	flush := func() {
		if cur == nil {
			return
		}
		if isDefault {
			cp := *cur
			n.def = &cp
		} else if cur.Machine != "" {
			n.entries = append(n.entries, *cur)
		}
		cur = nil
		isDefault = false
	}

	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if strings.HasPrefix(tok, "#") {
			continue
		}
		switch tok {
		case "machine":
			flush()
			if i+1 < len(tokens) {
				i++
				cur = &NetrcEntry{Machine: tokens[i]}
			}
		case "default":
			flush()
			isDefault = true
			cur = &NetrcEntry{}
		case "login":
			if cur != nil && i+1 < len(tokens) {
				i++
				cur.Login = tokens[i]
			}
		case "password":
			if cur != nil && i+1 < len(tokens) {
				i++
				cur.Password = tokens[i]
			}
		case "account", "macdef":
			if i+1 < len(tokens) {
				i++
			}
		}
	}
	flush()
	return n, nil
}

// Lookup returns (login, password, ok) for host.
func (n *Netrc) Lookup(host string) (string, string, bool) {
	if n == nil {
		return "", "", false
	}
	for _, e := range n.entries {
		if strings.EqualFold(e.Machine, host) {
			return e.Login, e.Password, true
		}
	}
	if n.def != nil && n.def.Login != "" {
		return n.def.Login, n.def.Password, true
	}
	return "", "", false
}

// SaveCookiesFile writes cookies for the given URLs in Netscape format.
func SaveCookiesFile(path string, jar http.CookieJar, urls []string) error {
	if path == "" || jar == nil {
		return nil
	}
	path = ExpandPath(path)
	var sb strings.Builder
	sb.WriteString("# Netscape HTTP Cookie File\n")
	seen := make(map[string]bool)
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		for _, c := range jar.Cookies(u) {
			key := u.Hostname() + "|" + c.Name
			if seen[key] {
				continue
			}
			seen[key] = true
			domain := c.Domain
			if domain == "" {
				domain = u.Hostname()
			}
			p := c.Path
			if p == "" {
				p = "/"
			}
			sec := "FALSE"
			if c.Secure {
				sec = "TRUE"
			}
			var exp int64
			if !c.Expires.IsZero() {
				exp = c.Expires.Unix()
			}
			fmt.Fprintf(&sb, "%s\tTRUE\t%s\t%s\t%d\t%s\t%s\n", domain, p, sec, exp, c.Name, c.Value)
		}
	}
	return os.WriteFile(path, []byte(sb.String()), 0o600)
}
