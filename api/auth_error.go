package api

import (
	"encoding/json"
	"errors"
	"net/http"
)

// ErrNotLoggedIn is preserved through sync's wrapped errors. Network failures
// and permission denials must not be interpreted as a revoked login session.
var ErrNotLoggedIn = errors.New("NOTLOGIN")

func authenticationError(status int, body []byte) error {
	if status == http.StatusUnauthorized {
		return ErrNotLoggedIn
	}
	var result struct {
		Ok  *bool
		Msg string
	}
	if json.Unmarshal(body, &result) == nil && result.Ok != nil && !*result.Ok && result.Msg == "NOTLOGIN" {
		return ErrNotLoggedIn
	}
	return nil
}
