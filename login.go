package main

import "errors"

// The Barry's login comes from one place: -email and -password on the command
// line, which default to BARRYS_EMAIL and BARRYS_PASSWORD in the environment.
//
// With neither, the public schedule still works, and so does anything that can
// log in off a token cached in ~/.config/barrys/token.json. The pair is
// complete or nothing: half of one is the same as none.

// loginSource is the email and password to log in with, if any.
type loginSource struct {
	email, password string
}

// configured reports whether a complete pair is set. A source that is not
// configured can still authenticate off the token cache.
func (s *loginSource) configured() bool {
	return s != nil && s.email != "" && s.password != ""
}

// cacheEmail is the email the token cache has to match, or "" to accept
// whatever login the cache holds.
func (s *loginSource) cacheEmail() string {
	if s == nil {
		return ""
	}
	return s.email
}

// errNoLogin is the error for an operation that needs a login and has none.
var errNoLogin = errors.New("not logged in: set BARRYS_EMAIL and BARRYS_PASSWORD in the environment (or pass -email and -password)")

// read returns the login, or errNoLogin when there is none.
func (s *loginSource) read() (email, password string, err error) {
	if !s.configured() {
		return "", "", errNoLogin
	}
	return s.email, s.password, nil
}
