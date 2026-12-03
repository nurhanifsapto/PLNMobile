package main

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

// Stored only inside the encrypted account vault. Each PLN request gets a jar
// for exactly one account and origin; Allo and other providers never use it.
type plnCookie struct {
	Origin string      `json:"origin"`
	Cookie http.Cookie `json:"cookie"`
}

type plnCookieJar struct {
	jar     *cookiejar.Jar
	origin  string
	saved   []plnCookie
	changed bool
}

func newPLNCookieJar(u *url.URL, saved []plnCookie) *plnCookieJar {
	jar, _ := cookiejar.New(nil)
	j := &plnCookieJar{jar: jar, origin: u.Scheme + "://" + u.Host}
	for _, item := range saved {
		if item.Origin != j.origin || (!item.Cookie.Expires.IsZero() && !item.Cookie.Expires.After(time.Now())) {
			continue
		}
		c := item.Cookie
		jar.SetCookies(u, []*http.Cookie{&c})
		j.saved = append(j.saved, item)
	}
	return j
}

func (j *plnCookieJar) Cookies(u *url.URL) []*http.Cookie {
	if u.Scheme+"://"+u.Host != j.origin {
		return nil
	}
	return j.jar.Cookies(u)
}

func (j *plnCookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	if u.Scheme+"://"+u.Host != j.origin {
		return
	}
	for _, raw := range cookies {
		c := *raw
		if c.Valid() != nil || len(c.Name)+len(c.Value) > 4096 {
			continue
		}
		domain := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		host := strings.ToLower(u.Hostname())
		if domain != "" && domain != host && !(strings.Contains(domain, ".") && strings.HasSuffix(host, "."+domain)) {
			continue
		}
		// Pin accepted cookies to this exact origin, including parent-domain cookies.
		c.Domain = ""
		if !strings.HasPrefix(c.Path, "/") {
			c.Path = "/"
			if i := strings.LastIndex(u.Path, "/"); i > 0 {
				c.Path = u.Path[:i]
			}
		}
		if c.MaxAge > 0 {
			c.Expires = time.Now().Add(time.Duration(c.MaxAge) * time.Second)
			c.MaxAge = 0
		}
		j.jar.SetCookies(u, []*http.Cookie{&c})
		kept := j.saved[:0]
		for _, old := range j.saved {
			if old.Cookie.Name != c.Name || old.Cookie.Path != c.Path {
				kept = append(kept, old)
			}
		}
		j.saved = kept
		if c.MaxAge >= 0 && (c.Expires.IsZero() || c.Expires.After(time.Now())) && len(j.saved) < 64 {
			j.saved = append(j.saved, plnCookie{Origin: j.origin, Cookie: c})
		}
		j.changed = true
	}
}
