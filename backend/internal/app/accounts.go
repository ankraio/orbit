package app

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

// Anyone can create an Orbit account with a username and password (unless ORBIT_SIGNUP=off). An account session is a
// member: it sees and operates only the agents it created, up to ORBIT_MEMBER_AGENT_LIMIT of them. The workspace
// password, and Sign in with Ankra where it is configured, still grant the administrator session.

const (
	roleAdmin  = "admin"
	roleMember = "member"
	// membersCustomerID is the customer space every member's agents belong to, so administrators find them together.
	membersCustomerID     = "members"
	minimumPasswordLength = 10
	maximumPasswordBytes  = 72
	incorrectCredentials  = "Incorrect username or password"
	sessionLifetime       = 12 * time.Hour
	tooManyAttempts       = "Too many attempts. Please try again later"
)

// Account is one person who signed up. The bucket is keyed by the lower-case username, which makes usernames unique
// regardless of case.
type Account struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"passwordHash"`
	CreatedAt    time.Time `json:"createdAt"`
}

var (
	validUsername         = regexp.MustCompile(`^[a-z0-9._-]{3,32}$`)
	errUsernameTaken      = errors.New("the username is taken")
	errAgentLimitReached  = errors.New("the account has reached its agent limit")
	passwordHashCost      = bcrypt.DefaultCost
	timingEqualizerHash   = sync.OnceValue(func() []byte { return mustHashPassword(token()) })
	errPasswordNotChecked = errors.New("no account to check the password against")
)

func mustHashPassword(password string) []byte {
	passwordHash, hashError := bcrypt.GenerateFromPassword([]byte(password), passwordHashCost)
	if hashError != nil {
		panic(hashError)
	}
	return passwordHash
}

func normalizeUsername(username string) string { return strings.ToLower(strings.TrimSpace(username)) }

// rateLimiter allows limit attempts per key in a sliding window. The caller holds Server.mu.
type rateLimiter struct {
	limit    int
	window   time.Duration
	attempts map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{limit: limit, window: window, attempts: map[string][]time.Time{}}
}

func (limiter *rateLimiter) allow(key string, now time.Time) bool {
	for existingKey, times := range limiter.attempts {
		if len(times) == 0 || now.Sub(times[len(times)-1]) >= limiter.window {
			delete(limiter.attempts, existingKey)
		}
	}
	recent := []time.Time{}
	for _, attempt := range limiter.attempts[key] {
		if now.Sub(attempt) < limiter.window {
			recent = append(recent, attempt)
		}
	}
	if len(recent) >= limiter.limit {
		limiter.attempts[key] = recent
		return false
	}
	limiter.attempts[key] = append(recent, now)
	return true
}

// attemptLimits bound sign-in and sign-up per client address and, for sign-in, per username, so one client cannot
// lock everyone else out; the global limits are a backstop well above normal use.
type attemptLimits struct {
	loginGlobal, loginPerClient, loginPerUsername, signupGlobal, signupPerClient *rateLimiter
}

func newAttemptLimits() attemptLimits {
	return attemptLimits{
		loginGlobal:      newRateLimiter(300, time.Minute),
		loginPerClient:   newRateLimiter(20, time.Minute),
		loginPerUsername: newRateLimiter(10, time.Minute),
		signupGlobal:     newRateLimiter(300, time.Minute),
		signupPerClient:  newRateLimiter(20, time.Hour),
	}
}

type limitedKey struct {
	limiter *rateLimiter
	key     string
}

// allowAttempt counts the attempt against every limit and refuses it when any is spent.
func (s *Server) allowAttempt(keys ...limitedKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, limited := range keys {
		if !limited.limiter.allow(limited.key, now) {
			return false
		}
	}
	return true
}

// clientAddress is the address rate limits count against: the connection's peer, or, when that peer is a trusted proxy,
// the nearest X-Forwarded-For hop that is not one. IPv6 clients count per /64, the block one host usually holds.
func (s *Server) clientAddress(r *http.Request) string {
	peer, parseError := netip.ParseAddrPort(r.RemoteAddr)
	if parseError != nil {
		return r.RemoteAddr
	}
	address := peer.Addr().Unmap()
	if s.trustedProxy(address) {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for index := len(hops) - 1; index >= 0; index-- {
			hop, hopError := netip.ParseAddr(strings.TrimSpace(hops[index]))
			if hopError != nil {
				break
			}
			address = hop.Unmap()
			if !s.trustedProxy(address) {
				break
			}
		}
	}
	if address.Is6() {
		if block, blockError := address.Prefix(64); blockError == nil {
			return block.String()
		}
	}
	return address.String()
}

func (s *Server) trustedProxy(address netip.Addr) bool {
	for _, prefix := range s.cfg.TrustedProxies {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var submitted credentials
	if !body(w, r, &submitted) {
		return
	}
	username := normalizeUsername(submitted.Username)
	if !s.allowAttempt(limitedKey{s.limits.loginGlobal, ""}, limitedKey{s.limits.loginPerClient, s.clientAddress(r)}, limitedKey{s.limits.loginPerUsername, username}) {
		fail(w, 429, tooManyAttempts)
		return
	}
	if username == "" {
		if subtle.ConstantTimeCompare([]byte(hash(submitted.Password)), []byte(hash(s.cfg.Password))) != 1 {
			fail(w, 401, incorrectCredentials)
			return
		}
		s.startAdminSession(w, "")
		write(w, 200, map[string]bool{"ok": true})
		return
	}
	account, checkError := s.checkAccountPassword(username, submitted.Password)
	if checkError != nil {
		fail(w, 401, incorrectCredentials)
		return
	}
	s.startSession(w, session{Role: roleMember, AccountID: account.ID, Username: account.Username})
	write(w, 200, map[string]any{"ok": true, "username": account.Username})
}

// checkAccountPassword compares against a stand-in hash when the username is unknown, so a response's timing does not
// say whether an account exists.
func (s *Server) checkAccountPassword(username, password string) (Account, error) {
	var account Account
	if s.store.Get("accounts", username, &account) != nil {
		_ = bcrypt.CompareHashAndPassword(timingEqualizerHash(), []byte(password))
		return Account{}, errPasswordNotChecked
	}
	return account, bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(password))
}

func (s *Server) signup(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.SignupEnabled {
		fail(w, 403, "Sign-up is closed on this workspace")
		return
	}
	if !s.allowAttempt(limitedKey{s.limits.signupGlobal, ""}, limitedKey{s.limits.signupPerClient, s.clientAddress(r)}) {
		fail(w, 429, tooManyAttempts)
		return
	}
	var submitted credentials
	if !body(w, r, &submitted) {
		return
	}
	username := normalizeUsername(submitted.Username)
	if !validUsername.MatchString(username) {
		fail(w, 400, "Use a username of 3 to 32 letters, digits, dots, dashes or underscores")
		return
	}
	if utf8.RuneCountInString(submitted.Password) < minimumPasswordLength || len(submitted.Password) > maximumPasswordBytes {
		fail(w, 400, "Use a password of at least 10 characters (and at most 72 bytes)")
		return
	}
	passwordHash, hashError := bcrypt.GenerateFromPassword([]byte(submitted.Password), passwordHashCost)
	if hashError != nil {
		fail(w, 500, "Could not create the account")
		return
	}
	account := Account{ID: token()[:16], Username: username, PasswordHash: string(passwordHash), CreatedAt: time.Now().UTC()}
	if createError := s.store.CreateAccount(account); errors.Is(createError, errUsernameTaken) {
		fail(w, 409, "That username is taken")
		return
	} else if createError != nil {
		fail(w, 500, "Could not create the account")
		return
	}
	s.startSession(w, session{Role: roleMember, AccountID: account.ID, Username: account.Username})
	write(w, 201, map[string]string{"username": account.Username})
}

// startAdminSession issues the administrator session that both the workspace password and Sign in with Ankra grant.
func (s *Server) startAdminSession(w http.ResponseWriter, email string) {
	s.startSession(w, session{Role: roleAdmin, Email: email})
}

func (s *Server) startSession(w http.ResponseWriter, started session) {
	raw, now := token(), time.Now()
	started.Expires = now.Add(sessionLifetime)
	s.mu.Lock()
	for key, existing := range s.sessions {
		if now.After(existing.Expires) {
			delete(s.sessions, key)
		}
	}
	s.sessions[hash(raw)] = started
	s.mu.Unlock()
	s.cookie(w, "orbit_session", raw, int(sessionLifetime.Seconds()))
}

// reaches reports whether the identity may see the agent: administrators see every agent, members the agents they
// created, and an invitation the one agent it was issued for.
func (id identity) reaches(agent Agent) bool {
	switch id.Role {
	case "":
		return false
	case roleAdmin:
		return true
	case roleMember:
		return id.AccountID != "" && agent.OwnerID == id.AccountID
	default:
		return id.AgentID != "" && id.AgentID == agent.ID
	}
}

// operates reports whether the identity may act on an agent it reaches, rather than only watch it.
func (id identity) operates() bool {
	return id.Role == roleAdmin || id.Role == roleMember || id.Role == "control"
}

// manages reports whether the identity may create agents, start their computers and invite people to them.
func (id identity) manages() bool { return id.Role == roleAdmin || id.Role == roleMember }

func (s *Server) manager(w http.ResponseWriter, r *http.Request) (identity, bool) {
	id := s.identify(r)
	if !id.manages() {
		fail(w, 401, "Sign in to continue")
		return id, false
	}
	return id, true
}

// CreateAccount stores a new account, refusing a username that is already taken.
func (s *Store) CreateAccount(account Account) error {
	encoded, encodeError := json.Marshal(account)
	if encodeError != nil {
		return encodeError
	}
	return s.db.Update(func(transaction *bolt.Tx) error {
		accounts := transaction.Bucket([]byte("accounts"))
		if accounts.Get([]byte(account.Username)) != nil {
			return errUsernameTaken
		}
		return accounts.Put([]byte(account.Username), encoded)
	})
}

// CreateOwnedAgent stores a member's new agent unless the member already owns limit agents. Counting and storing in
// one transaction keeps two simultaneous requests from both passing the limit.
func (s *Store) CreateOwnedAgent(agent Agent, limit int) error {
	encoded, encodeError := json.Marshal(agent)
	if encodeError != nil {
		return encodeError
	}
	return s.db.Update(func(transaction *bolt.Tx) error {
		agents := transaction.Bucket([]byte("agents"))
		owned := 0
		countError := agents.ForEach(func(key, value []byte) error {
			var existing Agent
			if decodeError := json.Unmarshal(value, &existing); decodeError != nil {
				return decodeError
			}
			if existing.OwnerID == agent.OwnerID {
				owned++
			}
			return nil
		})
		if countError != nil {
			return countError
		}
		if owned >= limit {
			return errAgentLimitReached
		}
		customers := transaction.Bucket([]byte("customers"))
		if customers.Get([]byte(membersCustomerID)) == nil {
			space, spaceError := json.Marshal(Customer{ID: membersCustomerID, Name: "Orbit members", Status: "local"})
			if spaceError != nil {
				return spaceError
			}
			if putError := customers.Put([]byte(membersCustomerID), space); putError != nil {
				return putError
			}
		}
		return agents.Put([]byte(agent.ID), encoded)
	})
}
