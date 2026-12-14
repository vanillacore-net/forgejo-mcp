// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// One cache per server profile. A failed login cannot trigger a request storm.
type webCache struct {
	sync.Mutex
	cookies map[string]string
	retry   time.Time
}

func (f *forge) login(ctx context.Context, user string) error {
	c := f.cache
	c.Lock()
	defer c.Unlock()
	if c.cookies != nil {
		f.cookies = c.cookies
		if f.verify(ctx, user) == nil {
			return nil
		}
		c.cookies = nil
	}
	if time.Now().Before(c.retry) {
		return errors.New("web login cooling down")
	}
	c.retry = time.Now().Add(time.Minute)
	pass, e := os.ReadFile(f.PasswordFile)
	if e != nil {
		return errors.New("cannot load service account password")
	}
	jar, _ := cookiejar.New(nil)
	cl := *client
	cl.Jar = jar
	u, _ := url.Parse(f.Origin + "/user/login")
	get, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	res, e := cl.Do(get)
	if e != nil {
		return errors.New("cannot reach login page")
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return statusError(res.StatusCode)
	}
	form := url.Values{"user_name": {user}, "password": {strings.TrimRight(string(pass), "\r\n")}}
	for _, cookie := range jar.Cookies(u) {
		if cookie.Name == "_csrf" {
			form.Set("_csrf", cookie.Value)
		}
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", u.String(), strings.NewReader(form.Encode()))
	req.Header.Set("Origin", f.Origin)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, e = cl.Do(req)
	if e != nil {
		return errors.New("login transport failed")
	}
	res.Body.Close()
	if res.StatusCode != 302 && res.StatusCode != 303 || strings.Contains(res.Header.Get("Location"), "two_factor") {
		return errors.New("web login incomplete; provide a session file for MFA")
	}
	f.cookies = map[string]string{}
	u.Path = "/"
	for _, cookie := range jar.Cookies(u) {
		f.cookies[cookie.Name] = cookie.Value
	}
	if e = f.verify(ctx, user); e != nil {
		return e
	}
	c.cookies = f.cookies
	c.retry = time.Time{}
	return nil
}
