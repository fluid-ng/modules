// SPDX-License-Identifier: AGPL-3.0-or-later

// Package office connects the front to ONLYOFFICE Document Server, following its public API. It
// holds no state and knows nothing about Zimbra: the web package passes it files and tokens. It is
// a package of its own so that it can move to a separate service if other clients need it.
//
// Three parties take part. The browser opens the editor with a configuration signed here. Document
// Server fetches the file from the front, and later calls the front back with the edited file.
// Those two calls come with no session, so their addresses carry a sealed access.
package office

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	// scriptPath is where Document Server publishes its browser API.
	scriptPath = "/web-apps/apps/api/documents/api.js"
	// configLifetime only limits how long a signed configuration can start an editor.
	configLifetime = 24 * time.Hour
	// accessLifetime is how long a file can stay open. Past it, Document Server's call back fails,
	// and the session token inside would have expired anyway.
	accessLifetime = 7 * 24 * time.Hour
)

// Config tells the front how to reach Document Server, and how it can be reached.
type Config struct {
	PublicURL string // Document Server, as browsers reach it
	FrontURL  string // the front's prefix, as Document Server reaches it
	Secret    []byte // the JWT secret shared with Document Server
	SealKey   []byte // encrypts session tokens: Document Server must never hold it
}

// Office prepares editing sessions.
type Office struct {
	public *url.URL
	front  string
	secret []byte
	seal   [32]byte
	keys   [32]byte // names documents for Document Server (Key, PreviewKey)
}

// MinSecret is the shortest secret accepted. HS256 needs at least this much to mean anything.
const MinSecret = 32

// New checks the configuration.
func New(c Config) (*Office, error) {
	public, err := url.Parse(strings.TrimRight(c.PublicURL, "/"))
	if err != nil || public.Host == "" || (public.Scheme != "https" && public.Scheme != "http") {
		return nil, fmt.Errorf("office: unreadable Document Server address: %q", c.PublicURL)
	}
	front, err := url.Parse(strings.TrimRight(c.FrontURL, "/"))
	if err != nil || front.Host == "" || (front.Scheme != "https" && front.Scheme != "http") {
		return nil, fmt.Errorf("office: unreadable front address: %q", c.FrontURL)
	}
	if len(c.Secret) < MinSecret {
		return nil, fmt.Errorf("office: secret too short: %d bytes, %d expected at least", len(c.Secret), MinSecret)
	}
	if len(c.SealKey) < MinSecret {
		return nil, fmt.Errorf("office: sealing key too short: %d bytes, %d expected at least", len(c.SealKey), MinSecret)
	}
	if bytes.Equal(c.SealKey, c.Secret) {
		return nil, errors.New("office: the sealing key must differ from the Document Server secret")
	}
	return &Office{public: public, front: front.String(), secret: c.Secret,
		seal: sha256.Sum256(append([]byte("front office access\x00"), c.SealKey...)),
		keys: sha256.Sum256(append([]byte("front office key\x00"), c.SealKey...))}, nil
}

// File is the file being opened.
type File struct {
	ID      string // how the opening account reaches it
	UUID    string // what identifies it for everyone
	Name    string
	Version int // the one Document Server reads
	// Base is the version the key names: that of an editing session still open, when a save made
	// while open (status 6) gave the latest version; Version when 0.
	Base int
}

// base is the version the key names.
func (f File) base() int { return cmp.Or(f.Base, f.Version) }

// Key names a file's version for Document Server. Everyone on the same version shares it, which is
// what makes them edit together, and a saved version gets a new one, save the ones made while the
// session is still open (Base). It rests on the UUID: item numbers are per mailbox, and two
// accounts sharing a key would open the same document. It is a MAC under the front's key
// (-office-cle): only the front can name a document, or its cache entry.
func (o *Office) Key(f File) string {
	return o.name("fichier", f.UUID, strconv.Itoa(f.base()))
}

// PreviewKey names an attachment's content for Document Server's cache: a message does not change,
// and the account is in it, since item numbers are per mailbox.
func (o *Office) PreviewKey(account, msg, part, size string) string {
	return o.name("aperçu", account, msg, part, size)
}

// SealNote is the MAC of a session's note on a file (file: its UUID): a note written otherwise than
// by the front, by anyone who may write on the file, names no session.
func (o *Office) SealNote(file string, base, forced int) string {
	return o.name("note", file, strconv.Itoa(base), strconv.Itoa(forced))
}

func (o *Office) name(parts ...string) string {
	m := hmac.New(sha256.New, o.keys[:])
	m.Write([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// documentTypes maps extensions to the editor that opens them.
var documentTypes = map[string]string{
	"doc": "word", "docx": "word", "docm": "word", "dot": "word", "dotx": "word", "dotm": "word", "odt": "word", "fodt": "word", "ott": "word", "rtf": "word", "txt": "word",
	"xls": "cell", "xlsx": "cell", "xlsm": "cell", "xlt": "cell", "xltx": "cell", "xltm": "cell", "ods": "cell", "fods": "cell", "ots": "cell", "csv": "cell",
	"pps": "slide", "ppsx": "slide", "ppsm": "slide", "ppt": "slide", "pptx": "slide", "pptm": "slide", "pot": "slide", "potx": "slide", "potm": "slide", "odp": "slide", "fodp": "slide", "otp": "slide",
}

func fileType(name string) string { return strings.ToLower(strings.TrimPrefix(path.Ext(name), ".")) }

type documentConfig struct {
	FileType    string          `json:"fileType"`
	Key         string          `json:"key"`
	Title       string          `json:"title"`
	URL         string          `json:"url"`
	Permissions map[string]bool `json:"permissions"`
}

type userConfig struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type editorConfig struct {
	CallbackURL string     `json:"callbackUrl"`
	Lang        string     `json:"lang"`
	Mode        string     `json:"mode"`
	User        userConfig `json:"user"`
}

type config struct {
	Document     documentConfig `json:"document"`
	DocumentType string         `json:"documentType"`
	EditorConfig editorConfig   `json:"editorConfig"`
	ExpiresAt    int64          `json:"exp"`
	Token        string         `json:"token,omitempty"`
}

// Page prepares a file for the editor. The configuration is signed whole: Document Server refuses
// one that a browser has changed. sessionToken is what Document Server's calls will act with.
func (o *Office) Page(f File, user string, editable bool, sessionToken string, now time.Time) (*mail.EditorPage, error) {
	kind, ok := documentTypes[fileType(f.Name)]
	if !ok {
		return nil, fmt.Errorf("office: unsupported format: %q", f.Name)
	}
	key := o.Key(f)
	sealed, err := o.sealAccess(Access{SessionToken: sessionToken, FileID: f.ID, Version: f.Version, Base: f.base(), Key: key,
		Expires: now.Add(accessLifetime).Unix()})
	if err != nil {
		return nil, err
	}
	mode := "view"
	if editable {
		mode = "edit"
	}
	c := config{
		Document: documentConfig{FileType: fileType(f.Name), Key: key, Title: f.Name, URL: o.front + contentPath + sealed,
			Permissions: map[string]bool{"edit": editable, "download": true, "print": true}},
		DocumentType: kind,
		EditorConfig: editorConfig{CallbackURL: o.front + "/office/callback/" + sealed, Lang: "fr", Mode: mode, User: userConfig{ID: user, Name: user}},
		ExpiresAt:    now.Add(configLifetime).Unix(),
	}
	if c.Token, err = sign(o.secret, c); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return &mail.EditorPage{ScriptURL: o.public.String() + scriptPath, Config: raw}, nil
}

// Callback statuses, from the Document Server API.
const (
	StatusEditing    = 1
	StatusReady      = 2 // every editor closed: save url
	StatusSaveError  = 3
	StatusClosed     = 4 // closed without changes
	StatusForceSave  = 6 // saved while still open: save url
	StatusForceError = 7
)

// Callback is what Document Server reports about an open document.
type Callback struct {
	Key    string `json:"key"`
	Status int    `json:"status"`
	URL    string `json:"url"`
}

// MustSave says if the callback carries a version to keep.
func (c Callback) MustSave() bool { return c.Status == StatusReady || c.Status == StatusForceSave }

// ErrRefused is any call that does not prove it comes from Document Server.
var ErrRefused = errors.New("office: call refused")

// ReadCallback checks a call back. The API allows the token in the body, or in a header where the
// report sits under « payload ».
func (o *Office) ReadCallback(body []byte, authorization string, now time.Time) (Callback, error) {
	var inBody struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &inBody); err != nil {
		return Callback{}, ErrRefused
	}
	var c Callback
	if inBody.Token != "" {
		if err := verify(o.secret, inBody.Token, now, &c); err != nil {
			return Callback{}, ErrRefused
		}
		return c, nil
	}
	var inHeader struct {
		Payload Callback `json:"payload"`
	}
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok || verify(o.secret, token, now, &inHeader) != nil {
		return Callback{}, ErrRefused
	}
	return inHeader.Payload, nil
}

// contentPath is where Document Server fetches a file, below the front's prefix.
const contentPath = "/office/content/"

// CheckRequest verifies the token Document Server sends when it fetches a file, and that it was
// made for that very address: a token read in a log or on the way opens no other file than the
// one it names. sealed is the address's last segment, as the front received it. Document Server
// signs the address it fetches under « payload » (fillJwtForRequest); a token that names it at
// the top level is read too.
func (o *Office) CheckRequest(authorization, sealed string, now time.Time) error {
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	var claims struct {
		URL     string `json:"url"`
		Payload struct {
			URL string `json:"url"`
		} `json:"payload"`
	}
	if !ok || sealed == "" || verify(o.secret, token, now, &claims) != nil {
		return ErrRefused
	}
	address := claims.Payload.URL
	if address == "" {
		address = claims.URL
	}
	if !o.isContent(address, sealed) {
		return ErrRefused
	}
	return nil
}

// isContent says whether address is the one Page or ConvertAttachment gave for sealed. The
// scheme and host are compared without case, as an HTTP client may write them otherwise.
func (o *Office) isContent(address, sealed string) bool {
	u, err := url.Parse(address)
	front, errFront := url.Parse(o.front)
	if err != nil || errFront != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return strings.EqualFold(u.Scheme, front.Scheme) && strings.EqualFold(u.Host, front.Host) &&
		u.Path == front.Path+contentPath+sealed
}

// cacheFiles is where Document Server keeps what it hands out, under its prefix: what it saved or
// converted.
const cacheFiles = "/cache/files/"

// DownloadAddress is where the front fetches a result that Document Server names, in a call back or
// a conversion. Only the address's path and query are kept: the path under Document Server's own
// cache (its prefix, then /cache/files/), and the query that Document Server signs (md5 and
// expires, over the path from /cache/files/). They are put back on -office. The scheme, host and
// port written by Document Server are those its browser saw (a public alias, X-Forwarded-Proto):
// the front never reaches them, and a stolen secret cannot turn it into a way into the network. A
// path with dot segments, plain or escaped, or an escaped separator is refused: it could climb out
// of the cache.
func (o *Office) DownloadAddress(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil {
		return "", ErrRefused
	}
	escaped := strings.ToLower(u.EscapedPath()) // an escaped backslash is one in u.Path
	if path.Clean(u.Path) != u.Path || strings.Contains(escaped, "%2f") || strings.Contains(u.Path, "\\") ||
		!strings.HasPrefix(u.Path, strings.TrimRight(o.public.Path, "/")+cacheFiles) {
		return "", ErrRefused
	}
	return (&url.URL{Scheme: o.public.Scheme, Host: o.public.Host, Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery}).String(), nil
}

// RenameCommand prepares the call that has Document Server show a document under a new title, to everyone who has it open: the
// command service's « meta », signed with the shared secret as every call to it.
func (o *Office) RenameCommand(key, title string) (endpoint string, body []byte, err error) {
	type meta struct {
		Title string `json:"title"`
	}
	type command struct {
		C     string `json:"c"`
		Key   string `json:"key"`
		Meta  meta   `json:"meta"`
		Token string `json:"token,omitempty"`
	}
	c := command{C: "meta", Key: key, Meta: meta{Title: title}}
	if c.Token, err = sign(o.secret, c); err != nil {
		return "", nil, err
	}
	body, err = json.Marshal(c)
	return o.public.String() + "/coauthoring/CommandService.ashx", body, err
}

// NamesDocumentServer says whether an address is on Document Server's own host, as its browsers reach it: what a browser says
// of an address it was given is no more than that, and the front fetches only from Document Server whatever the address says.
func (o *Office) NamesDocumentServer(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Hostname() != "" && strings.EqualFold(u.Hostname(), o.public.Hostname())
}

// convertLifetime is how long Document Server may fetch what it converts: one preview.
const convertLifetime = 10 * time.Minute

// Convertible says whether Document Server can make a PDF preview of a file of that name.
func Convertible(name string) bool {
	_, ok := documentTypes[fileType(name)]
	return ok
}

type convertRequest struct {
	Async      bool   `json:"async"`
	FileType   string `json:"filetype"`
	Key        string `json:"key"`
	OutputType string `json:"outputtype"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	ExpiresAt  int64  `json:"exp"` // the token's term, that of the access it names
	Token      string `json:"token,omitempty"`
}

// ConvertAttachment prepares the call that asks Document Server for a PDF of an attachment, which
// it fetches from the front with the session token sealed in the address. key names the content:
// Document Server answers a key it has already converted from its cache.
func (o *Office) ConvertAttachment(msg, part, name, key, sessionToken string, now time.Time) (endpoint string, body []byte, err error) {
	if !Convertible(name) {
		return "", nil, fmt.Errorf("office: unsupported format: %q", name)
	}
	sealed, err := o.sealAccess(Access{SessionToken: sessionToken, Msg: msg, Part: part, Key: key, Expires: now.Add(convertLifetime).Unix()})
	if err != nil {
		return "", nil, err
	}
	c := convertRequest{FileType: fileType(name), Key: key, OutputType: "pdf", Title: name, URL: o.front + contentPath + sealed,
		ExpiresAt: now.Add(convertLifetime).Unix()}
	if c.Token, err = sign(o.secret, c); err != nil {
		return "", nil, err
	}
	body, err = json.Marshal(c)
	return o.public.String() + "/ConvertService.ashx", body, err
}

// ErrPending: Document Server is still converting; the same call, a moment later, gets further.
var ErrPending = errors.New("office: conversion in progress")

// ReadConversion reads Document Server's answer: the address of the PDF once it is ready, checked
// like any address the front fetches from Document Server.
func (o *Office) ReadConversion(body []byte) (string, error) {
	var r struct {
		EndConvert bool   `json:"endConvert"`
		FileURL    string `json:"fileUrl"`
		Error      int    `json:"error"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("office: unreadable conversion response: %w", err)
	}
	if r.Error != 0 {
		return "", fmt.Errorf("office: conversion refused, code %d", r.Error)
	}
	if !r.EndConvert || r.FileURL == "" {
		return "", ErrPending
	}
	return o.DownloadAddress(r.FileURL)
}
