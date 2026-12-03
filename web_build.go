package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"sync"
)

var (
	uiBuildOnce sync.Once
	uiBuildID   string
)

// uiBuild fingerprints the embedded web assets so a running instance can be
// matched against a source tree without any build-time flags: a deployment
// serving stale files reports a different id than `pln-web uibuild` locally.
func uiBuild() string {
	uiBuildOnce.Do(func() {
		uiBuildID = "unknown"
		sub, err := fs.Sub(webFiles, "web")
		if err != nil {
			return
		}
		h := sha256.New()
		// WalkDir visits entries in lexical order, so the digest is stable.
		err = fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			f, err := sub.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			if _, err := io.WriteString(h, path+"\n"); err != nil {
				return err
			}
			_, err = io.Copy(h, f)
			return err
		})
		if err != nil {
			return
		}
		uiBuildID = hex.EncodeToString(h.Sum(nil))[:12]
	})
	return uiBuildID
}
