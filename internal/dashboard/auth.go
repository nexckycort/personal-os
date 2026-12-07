package dashboard

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Lifetimes. Login tokens and pairing codes are single-use and short-lived;
// sessions expire after an absolute lifetime and an idle timeout.
const (
	LoginTokenTTL     = 60 * time.Second
	PairingCodeTTL    = 5 * time.Minute
	SessionTTL        = 12 * time.Hour
	SessionIdle       = 2 * time.Hour
	RemoteSessionTTL  = 7 * 24 * time.Hour
	maxPairingAttempt = 5
)

// SessionInfo is returned by GET /api/session.
type SessionInfo struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind" jsonschema:"local or remote"`
	DeviceID  string    `json:"device_id,omitempty"`
	CSRFToken string    `json:"csrf_token" jsonschema:"send as X-CSRF-Token on unsafe requests; keep in memory only"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Session is a web session. Only the SHA-256 of the cookie value is stored.
type Session struct {
	ID        string    `json:"id"` // public identifier (used as on-behalf-of subject)
	Remote    bool      `json:"remote"`
	DeviceID  string    `json:"device_id,omitempty"`
	CSRF      string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	LastSeen  time.Time `json:"last_seen"`
	RemoteIP  string    `json:"remote_ip"`
	UserAgent string    `json:"user_agent"`
}

// Device is a paired remote device. The token hash is persisted so that
// revocation survives restarts.
type Device struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
	Revoked   bool      `json:"revoked"`
}

type pairing struct {
	hash     string
	expires  time.Time
	attempts int
}

// Auth holds sessions, one-time login tokens, pairing codes and devices.
type Auth struct {
	mu          sync.Mutex
	sessions    map[string]*Session // key: sha256(cookie)
	tokens      map[string]time.Time
	pairings    []*pairing
	devices     map[string]*Device
	devicesFile string
	now         func() time.Time
}

// NewAuth returns an empty store. devicesFile ("" disables persistence)
// stores paired devices (no secrets: device sessions live in memory).
func NewAuth(devicesFile string) *Auth {
	a := &Auth{
		sessions: map[string]*Session{}, tokens: map[string]time.Time{},
		devices: map[string]*Device{}, devicesFile: devicesFile, now: time.Now,
	}
	a.loadDevices()
	return a
}

func randToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.TrimRight(base32.StdEncoding.EncodeToString(b), "=")
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// NewLoginToken creates a single-use login token valid for LoginTokenTTL.
func (a *Auth) NewLoginToken() string {
	t := randToken(32)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gcLocked()
	a.tokens[hash(t)] = a.now().Add(LoginTokenTTL)
	return t
}

var (
	errInvalidToken = errors.New("invalid or expired token")
	errNoSession    = errors.New("no valid session")
)

// ConsumeLoginToken validates and burns a login token, creating a session.
// It returns the cookie value (secret) and the session.
func (a *Auth) ConsumeLoginToken(token string, remote bool, ip, ua string) (string, *Session, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := hash(token)
	exp, ok := a.tokens[h]
	if !ok {
		return "", nil, errInvalidToken
	}
	delete(a.tokens, h) // single use, even if expired
	if a.now().After(exp) {
		return "", nil, errInvalidToken
	}
	ttl := SessionTTL
	return a.newSessionLocked(remote, "", ip, ua, ttl)
}

func (a *Auth) newSessionLocked(remote bool, deviceID, ip, ua string, ttl time.Duration) (string, *Session, error) {
	cookie := randToken(32)
	now := a.now()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	s := &Session{
		ID: strings.ToLower(randToken(10)), Remote: remote, DeviceID: deviceID, CSRF: randToken(20),
		CreatedAt: now, ExpiresAt: now.Add(ttl), LastSeen: now, RemoteIP: ip, UserAgent: ua,
	}
	a.sessions[hash(cookie)] = s
	return cookie, s, nil
}

// Lookup returns the session for a cookie value and refreshes LastSeen.
func (a *Auth) Lookup(cookie string) (*Session, error) {
	if cookie == "" {
		return nil, errNoSession
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[hash(cookie)]
	if !ok {
		return nil, errNoSession
	}
	now := a.now()
	idle := SessionIdle
	if s.DeviceID != "" {
		idle = RemoteSessionTTL
	}
	if now.After(s.ExpiresAt) || now.Sub(s.LastSeen) > idle {
		delete(a.sessions, hash(cookie))
		return nil, errNoSession
	}
	if s.DeviceID != "" {
		d, ok := a.devices[s.DeviceID]
		if !ok || d.Revoked {
			delete(a.sessions, hash(cookie))
			return nil, errNoSession
		}
		d.LastSeen = now
	}
	s.LastSeen = now
	cp := *s
	return &cp, nil
}

// CheckCSRF compares the header token with the session's in constant time.
func CheckCSRF(s *Session, header string) bool {
	return header != "" && subtle.ConstantTimeCompare([]byte(s.CSRF), []byte(header)) == 1
}

// Logout deletes the session of a cookie.
func (a *Auth) Logout(cookie string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, hash(cookie))
}

// Sessions lists active sessions.
func (a *Auth) Sessions() []Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gcLocked()
	out := make([]Session, 0, len(a.sessions))
	for _, s := range a.sessions {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// Revoke removes a session by public ID, or revokes a device (and all its
// sessions) by device ID. It reports whether anything matched.
func (a *Auth) Revoke(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	found := false
	if d, ok := a.devices[id]; ok && !d.Revoked {
		d.Revoked = true
		found = true
		a.saveDevicesLocked()
	}
	for k, s := range a.sessions {
		if s.ID == id || s.DeviceID == id {
			delete(a.sessions, k)
			found = true
		}
	}
	return found
}

// NewPairingCode creates a single-use pairing code (8 base32 chars,
// displayed as XXXX-XXXX) valid for PairingCodeTTL.
func (a *Auth) NewPairingCode() string {
	code := randToken(5)[:8]
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gcLocked()
	a.pairings = append(a.pairings, &pairing{hash: hash(code), expires: a.now().Add(PairingCodeTTL)})
	return code[:4] + "-" + code[4:]
}

// Pair redeems a pairing code for a new remote device and session. Each
// outstanding code tolerates maxPairingAttempt wrong guesses in total before
// all pending codes are invalidated.
func (a *Auth) Pair(code, name, ip, ua string) (string, *Session, *Device, error) {
	code = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gcLocked()
	h := hash(code)
	for i, p := range a.pairings {
		if subtle.ConstantTimeCompare([]byte(p.hash), []byte(h)) == 1 {
			a.pairings = append(a.pairings[:i], a.pairings[i+1:]...)
			name = strings.TrimSpace(name)
			if name == "" || len(name) > 64 {
				name = "device"
			}
			d := &Device{ID: "dev_" + strings.ToLower(randToken(8)), Name: name, CreatedAt: a.now(), LastSeen: a.now()}
			a.devices[d.ID] = d
			a.saveDevicesLocked()
			cookie, s, err := a.newSessionLocked(true, d.ID, ip, ua, RemoteSessionTTL)
			return cookie, s, d, err
		}
	}
	for _, p := range a.pairings {
		p.attempts++
	}
	kept := a.pairings[:0]
	for _, p := range a.pairings {
		if p.attempts < maxPairingAttempt {
			kept = append(kept, p)
		}
	}
	a.pairings = kept
	return "", nil, nil, errInvalidToken
}

// Devices lists paired devices.
func (a *Auth) Devices() []Device {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Device, 0, len(a.devices))
	for _, d := range a.devices {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (a *Auth) gcLocked() {
	now := a.now()
	for k, exp := range a.tokens {
		if now.After(exp) {
			delete(a.tokens, k)
		}
	}
	for k, s := range a.sessions {
		if now.After(s.ExpiresAt) {
			delete(a.sessions, k)
		}
	}
	kept := a.pairings[:0]
	for _, p := range a.pairings {
		if now.Before(p.expires) {
			kept = append(kept, p)
		}
	}
	a.pairings = kept
}

func (a *Auth) loadDevices() {
	if a.devicesFile == "" {
		return
	}
	b, err := os.ReadFile(a.devicesFile)
	if err != nil {
		return
	}
	var ds []*Device
	if json.Unmarshal(b, &ds) == nil {
		for _, d := range ds {
			a.devices[d.ID] = d
		}
	}
}

func (a *Auth) saveDevicesLocked() {
	if a.devicesFile == "" {
		return
	}
	ds := make([]*Device, 0, len(a.devices))
	for _, d := range a.devices {
		ds = append(ds, d)
	}
	b, _ := json.MarshalIndent(ds, "", "  ")
	_ = os.MkdirAll(filepath.Dir(a.devicesFile), 0o700)
	tmp := a.devicesFile + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, a.devicesFile)
	}
}

// limiter is a small fixed-window rate limiter keyed by client address.
type limiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string]*window
	now    func() time.Time
}

type window struct {
	start time.Time
	n     int
}

func newLimiter(limit int, per time.Duration) *limiter {
	return &limiter{limit: limit, window: per, hits: map[string]*window{}, now: time.Now}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.hits) > 4096 {
		for k, w := range l.hits {
			if now.Sub(w.start) > l.window {
				delete(l.hits, k)
			}
		}
	}
	w, ok := l.hits[key]
	if !ok || now.Sub(w.start) > l.window {
		l.hits[key] = &window{start: now, n: 1}
		return true
	}
	w.n++
	return w.n <= l.limit
}
