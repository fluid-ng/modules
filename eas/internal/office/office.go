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
}

// MinSecret is the shortest secret accepted. HS256 needs at least this much to mean anything.
const MinSecret = 32

// New checks the configuration.
func New(c Config) (*Office, error) {
	public, err := url.Parse(strings.TrimRight(c.PublicURL, "/"))
	if err != nil || public.Host == "" || (public.Scheme != "https" && public.Scheme != "http") {
		return nil, fmt.Errorf("office : adresse de Document Server illisible : %q", c.PublicURL)
	}
	front, err := url.Parse(strings.TrimRight(c.FrontURL, "/"))
	if err != nil || front.Host == "" || (front.Scheme != "https" && front.Scheme != "http") {
		return nil, fmt.Errorf("office : adresse du front illisible : %q", c.FrontURL)
	}
	if len(c.Secret) < MinSecret {
		return nil, fmt.Errorf("office : secret trop court : %d octets, %d attendus au moins", len(c.Secret), MinSecret)
	}
	if len(c.SealKey) < MinSecret {
		return nil, fmt.Errorf("office : clé de scellement trop courte : %d octets, %d attendus au moins", len(c.SealKey), MinSecret)
	}
	if bytes.Equal(c.SealKey, c.Secret) {
		return nil, errors.New("office : la clé de scellement doit différer du secret de Document Server")
	}
	return &Office{public: public, front: front.String(), secret: c.Secret,
		seal: sha256.Sum256(append([]byte("front office access\x00"), c.SealKey...))}, nil
}

// File is the file being opened.
type File struct {
	ID      string // how the opening account reaches it
	UUID    string // what identifies it for everyone
	Name    string
	Version int
}

// Key names a file's version for Document Server. Everyone on the same version shares it, which is
// what makes them edit together, and a saved version gets a new one. It rests on the UUID: item
// numbers are per mailbox, and two accounts sharing a key would open the same document.
func (f File) Key() string {
	sum := sha256.Sum256([]byte(f.UUID + "\x00" + strconv.Itoa(f.Version)))
	return hex.EncodeToString(sum[:16])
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
		return nil, fmt.Errorf("office : format non pris en charge : %q", f.Name)
	}
	sealed, err := o.sealAccess(Access{SessionToken: sessionToken, FileID: f.ID, Version: f.Version, Key: f.Key(), Expires: now.Add(accessLifetime).Unix()})
	if err != nil {
		return nil, err
	}
	mode := "view"
	if editable {
		mode = "edit"
	}
	c := config{
		Document: documentConfig{FileType: fileType(f.Name), Key: f.Key(), Title: f.Name, URL: o.front + "/office/content/" + sealed,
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
var ErrRefused = errors.New("office : appel refusé")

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

// CheckRequest verifies the token Document Server sends when it fetches a file.
func (o *Office) CheckRequest(authorization string, now time.Time) error {
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	var claims struct{}
	if !ok || verify(o.secret, token, now, &claims) != nil {
		return ErrRefused
	}
	return nil
}

// CheckDownload refuses to fetch a result from anywhere but Document Server. The address comes in
// a signed report, but a stolen secret must not turn the front into a way into the network.
func (o *Office) CheckDownload(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != o.public.Scheme || u.Host != o.public.Host {
		return ErrRefused
	}
	return nil
}
