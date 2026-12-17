// SPDX-License-Identifier: AGPL-3.0-or-later

package office

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// clockTolerance matches Document Server's own verifyOptions.
const clockTolerance = 60 * time.Second

// jwtHeader is the only header signed or accepted: HS256, so a token cannot choose « none ».
const jwtHeader = `{"alg":"HS256","typ":"JWT"}`

var encoding = base64.RawURLEncoding

func signature(secret []byte, signed string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(signed))
	return m.Sum(nil)
}

// sign makes a compact JWT.
func sign(secret []byte, claims any) (string, error) {
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signed := encoding.EncodeToString([]byte(jwtHeader)) + "." + encoding.EncodeToString(body)
	return signed + "." + encoding.EncodeToString(signature(secret, signed)), nil
}

// verify checks a JWT signed with HS256 and decodes its claims.
func verify(secret []byte, token string, now time.Time, out any) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("jwt: invalid form")
	}
	rawHeader, err := encoding.DecodeString(parts[0])
	if err != nil {
		return err
	}
	var header struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(rawHeader, &header); err != nil {
		return err
	}
	if header.Alg != "HS256" {
		return errors.New("jwt: algorithm refused")
	}
	got, err := encoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	if !hmac.Equal(got, signature(secret, parts[0]+"."+parts[1])) {
		return errors.New("jwt: invalid signature")
	}
	body, err := encoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	var times struct {
		Expires *int64 `json:"exp"`
	}
	if err := json.Unmarshal(body, &times); err != nil {
		return err
	}
	if times.Expires != nil && now.After(time.Unix(*times.Expires, 0).Add(clockTolerance)) {
		return errors.New("jwt: expired")
	}
	return json.Unmarshal(body, out)
}
