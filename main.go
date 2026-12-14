// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type profile struct {
	Origin       string `json:"origin"`
	TokenFile    string `json:"token_file"`
	SessionFile  string `json:"session_file,omitempty"`
	PasswordFile string `json:"password_file,omitempty"`
	cache        *webCache
	Repos        []string `json:"repos"`
	Write        bool     `json:"write,omitempty"`
	KeyHash      string   `json:"key_sha256,omitempty"`
}

func (p profile) valid() bool {
	u, e := url.Parse(p.Origin)
	return (p.PasswordFile == "" || p.SessionFile == "") && e == nil && u.Scheme == "https" && u.User == nil && u.Hostname() != "" && p.Origin == "https://"+u.Host && p.TokenFile != "" && len(p.Repos) > 0
}
func (p profile) allows(repo string) bool {
	if !repoPattern.MatchString(repo) {
		return false
	}
	for _, s := range p.Repos {
		if s == "*" || strings.EqualFold(s, repo) {
			return true
		}
	}
	return false
}
func digest(s string) string { d := sha256.Sum256([]byte(s)); return hex.EncodeToString(d[:]) }
func handler(profiles []profile) (http.Handler, error) {
	servers := map[string]*mcp.Server{}
	for _, p := range profiles {
		k, e := hex.DecodeString(p.KeyHash)
		if !p.valid() || e != nil || len(k) != 32 || servers[p.KeyHash] != nil || strings.ToLower(p.KeyHash) != p.KeyHash {
			return nil, errors.New("invalid profile or duplicate key")
		}
		servers[p.KeyHash] = server(p)
	}
	stream := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return servers[digest(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))]
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser origins not permitted", 403)
			return
		}
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(key) < 32 || servers[digest(key)] == nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		stream.ServeHTTP(w, r)
	}), nil
}
func main() {
	cfg := flag.String("config", "", "JSON profile array")
	addr := flag.String("listen", "", "HTTPS address; default stdio")
	cert := flag.String("cert", "", "TLS certificate")
	key := flag.String("key", "", "TLS private key")
	flag.Parse()
	f, e := os.Open(*cfg)
	if e != nil {
		log.Fatal("cannot open config")
	}
	defer f.Close()
	var profiles []profile
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if dec.Decode(&profiles) != nil || len(profiles) == 0 {
		log.Fatal("invalid config")
	}
	if *addr == "" {
		if len(profiles) != 1 || !profiles[0].valid() {
			log.Fatal("stdio requires one valid profile")
		}
		if server(profiles[0]).Run(context.Background(), &mcp.StdioTransport{}) != nil {
			log.Fatal("stdio stopped")
		}
		return
	}
	h, e := handler(profiles)
	if e != nil {
		log.Fatal(e)
	}
	s := http.Server{Addr: *addr, Handler: h, ReadTimeout: 15 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 60 * time.Second}
	log.Fatal(s.ListenAndServeTLS(*cert, *key))
}
