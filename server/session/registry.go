package session

import (
	"fmt"
	"net"
	"sync"
	"time"
)

const (
	SessionExpiry   = 5 * time.Minute
	StatusPreparing = "PREPARING" // waiting for the sender's file details
	StatusWaiting   = "WAITING"   // a receiver may join
	StatusConnected = "CONNECTED"
)

// Session is one v1 transfer through the relay, found by its one-time code.
type Session struct {
	OTP          string
	SenderConn   net.Conn
	ReceiverConn net.Conn
	CreatedAt    time.Time
	ExpiresAt    time.Time
	Status       string // changed only under the registry's lock
	Filename     string
	Size         int64
	IsArchive    bool
	Joined       chan struct{} // closed when a receiver joins
	Done         chan struct{} // closed when the session ends, however it ends

	endOnce sync.Once
}

func (s *Session) end() {
	s.endOnce.Do(func() { close(s.Done) })
}

type Registry struct {
	mu       sync.RWMutex
	sessions map[string]*Session
}

func NewRegistry() *Registry {
	r := &Registry{
		sessions: make(map[string]*Session),
	}
	go r.cleanupLoop()
	return r
}

func (r *Registry) Create(otp string, sender net.Conn) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.sessions[otp]; exists {
		return nil, fmt.Errorf("session with OTP %s already exists", otp)
	}

	session := &Session{
		OTP:        otp,
		SenderConn: sender,
		CreatedAt:  time.Now(),
		ExpiresAt:  time.Now().Add(SessionExpiry),
		Status:     StatusPreparing,
		Joined:     make(chan struct{}),
		Done:       make(chan struct{}),
	}

	r.sessions[otp] = session
	fmt.Printf("[registry] session created (expires in 5 minutes)\n")
	return session, nil
}

// SetFile records what the sender will send, after which a receiver may join.
func (r *Registry) SetFile(otp, filename string, size int64, isArchive bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, exists := r.sessions[otp]
	if !exists || session.Status != StatusPreparing {
		return fmt.Errorf("session not preparing: %s", otp)
	}
	session.Filename = filename
	session.Size = size
	session.IsArchive = isArchive
	session.Status = StatusWaiting
	return nil
}

func (r *Registry) Get(otp string) (*Session, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	session, exists := r.sessions[otp]
	if !exists {
		return nil, false
	}

	if time.Now().After(session.ExpiresAt) {
		return nil, false
	}

	return session, true
}

func (r *Registry) JoinReceiver(otp string, receiver net.Conn) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, exists := r.sessions[otp]
	if !exists {
		return nil, fmt.Errorf("session not found")
	}

	if time.Now().After(session.ExpiresAt) {
		return nil, fmt.Errorf("session expired")
	}

	if session.Status != StatusWaiting {
		return nil, fmt.Errorf("session not available (status: %s)", session.Status)
	}

	session.ReceiverConn = receiver
	session.Status = StatusConnected
	close(session.Joined)
	fmt.Printf("[registry] receiver joined session\n")
	return session, nil
}

// Destroy ends a session, closing both connections and Done.
func (r *Registry) Destroy(otp string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, exists := r.sessions[otp]
	if !exists {
		return
	}
	r.endLocked(session)
	fmt.Printf("[registry] session destroyed\n")
}

func (r *Registry) endLocked(session *Session) {
	if session.SenderConn != nil {
		session.SenderConn.Close()
	}
	if session.ReceiverConn != nil {
		session.ReceiverConn.Close()
	}
	delete(r.sessions, session.OTP)
	session.end()
}

func (r *Registry) cleanupLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		r.mu.Lock()
		now := time.Now()
		for _, session := range r.sessions {
			if now.After(session.ExpiresAt) {
				r.endLocked(session)
				fmt.Printf("[registry] session expired and cleaned up\n")
			}
		}
		r.mu.Unlock()
	}
}
