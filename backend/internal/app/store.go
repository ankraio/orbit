package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	bolt "go.etcd.io/bbolt"
	"os"
	"path/filepath"
	"time"
)

type Customer struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OrgID     string `json:"orgId"`
	ClusterID string `json:"clusterId"`
	Status    string `json:"status"`
}
type Agent struct {
	ID           string `json:"id"`
	CustomerID   string `json:"customerId"`
	Name         string `json:"name"`
	Character    string `json:"character"`
	Mission      string `json:"mission"`
	ProfileID    string `json:"profileId"`
	Version      int    `json:"version"`
	Status       string `json:"status"`
	Error        string `json:"error,omitempty"`
	RuntimeURL   string `json:"runtimeUrl,omitempty"`
	RuntimeToken string `json:"runtimeToken,omitempty"`
	DraftID      string `json:"draftId,omitempty"`
	// OwnerID is the account that created the agent; agents created by an administrator have none.
	OwnerID string `json:"ownerId,omitempty"`
	// MemberOwned tells the browser an account owns the agent, which keeps Code closed for it; only Public sets it.
	MemberOwned bool      `json:"memberOwned,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

func (a Agent) Public() Agent {
	a.MemberOwned = a.OwnerID != ""
	a.RuntimeURL, a.RuntimeToken, a.OwnerID = "", "", ""
	return a
}

type Message struct {
	Role    string    `json:"role"`
	Content string    `json:"content"`
	At      time.Time `json:"at"`
	// Steps are the tools the agent used for this reply, in order, as its computer recorded them.
	Steps []Step `json:"steps,omitempty"`
}

// Step is one tool call the agent made: what it did in a sentence, and whether the computer kept a screenshot.
type Step struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	Tool       string    `json:"tool"`
	Summary    string    `json:"summary"`
	Status     string    `json:"status,omitempty"`
	DurationMS int       `json:"durationMs,omitempty"`
	Shot       bool      `json:"shot,omitempty"`
}
type Share struct {
	ID      string    `json:"id"`
	AgentID string    `json:"agentId"`
	Role    string    `json:"role"`
	Hash    string    `json:"hash,omitempty"`
	Expires time.Time `json:"expires"`
	Revoked bool      `json:"revoked"`
}
type Store struct{ db *bolt.DB }

func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, e := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if e != nil {
		return nil, e
	}
	s := &Store{db}
	e = db.Update(func(tx *bolt.Tx) error {
		for _, b := range []string{"customers", "agents", "messages", "shares", "archives", "accounts"} {
			if _, e := tx.CreateBucketIfNotExists([]byte(b)); e != nil {
				return e
			}
		}
		return nil
	})
	return s, e
}
func (s *Store) Close() error { return s.db.Close() }
func (s *Store) Put(bucket, id string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte(bucket)).Put([]byte(id), b) })
}
func (s *Store) Get(bucket, id string, v any) error {
	return s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucket)).Get([]byte(id))
		if b == nil {
			return errors.New("not found")
		}
		return json.Unmarshal(b, v)
	})
}
func list[T any](s *Store, bucket string) []T {
	out := []T{}
	_ = s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(bucket)).ForEach(func(k, v []byte) error {
			var item T
			if e := json.Unmarshal(v, &item); e != nil {
				return e
			}
			out = append(out, item)
			return nil
		})
	})
	return out
}
func (s *Store) Append(id string, m Message) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("messages"))
		ms := []Message{}
		if raw := b.Get([]byte(id)); raw != nil {
			if e := json.Unmarshal(raw, &ms); e != nil {
				return e
			}
		}
		ms = append(ms, m)
		v, e := json.Marshal(ms)
		if e != nil {
			return e
		}
		return b.Put([]byte(id), v)
	})
}

// ArchiveMessages moves an agent's conversation aside so the next task starts a new one; nothing is deleted.
func (s *Store) ArchiveMessages(id string, at time.Time) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		messages := tx.Bucket([]byte("messages"))
		raw := messages.Get([]byte(id))
		if raw == nil {
			return nil
		}
		if e := tx.Bucket([]byte("archives")).Put([]byte(id+"/"+at.UTC().Format(time.RFC3339Nano)), raw); e != nil {
			return e
		}
		return messages.Delete([]byte(id))
	})
}
func token() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func hash(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
