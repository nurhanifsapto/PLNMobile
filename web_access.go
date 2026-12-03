package main

import (
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
)

// assetRef matches the static files a page pulls in: src="/app.js", href="/style.css".
var assetRef = regexp.MustCompile(`(?:src|href)="(/[^"]*)"`)

var (
	publicWebOnce  sync.Once
	publicWebPaths map[string]bool
)

// publicWeb lists what an anonymous browser may fetch: the login screen and
// exactly the assets it needs to render and submit. The set is derived from
// index.html itself, so a script added there later cannot lock out login, and
// every other page stays behind the session.
func publicWeb() map[string]bool {
	publicWebOnce.Do(func() {
		publicWebPaths = map[string]bool{"/": true, "/index.html": true}
		raw, err := webFiles.ReadFile("web/index.html")
		if err != nil {
			return
		}
		for _, match := range assetRef.FindAllStringSubmatch(string(raw), -1) {
			ref := match[1]
			if i := strings.IndexAny(ref, "?#"); i >= 0 {
				ref = ref[:i]
			}
			if ref == "" || strings.HasSuffix(ref, ".html") {
				continue
			}
			// Only real files in the bundle; API links and anchors are not assets.
			if info, err := fs.Stat(webFiles, "web"+ref); err != nil || info.IsDir() {
				continue
			}
			publicWebPaths[ref] = true
		}
	})
	return publicWebPaths
}

// webAccessAllowed reports whether this request may read a static file.
func (a *App) webAccessAllowed(r *http.Request) bool {
	clean := path.Clean(r.URL.Path)
	if clean == "." {
		clean = "/"
	}
	if r.URL.Path == "/" || publicWeb()[clean] {
		return true
	}
	cookie, err := r.Cookie("pln_session")
	if err != nil || cookie.Value == "" {
		return false
	}
	return a.engine.store.read().Sessions[digest(cookie.Value)].Expires >= now()
}

// denyWebAccess sends a browser to the login screen and anything else away empty.
func denyWebAccess(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	http.Error(w, "login dashboard diperlukan", http.StatusUnauthorized)
}
