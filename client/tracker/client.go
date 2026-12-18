package tracker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/zenmakek/parcel/client/identity"
	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/shared/hash"
	"github.com/zenmakek/parcel/shared/protocol"
)

// retry waits before reconnecting, doubling up to maxRetry.
var (
	firstRetry = time.Second
	maxRetry   = time.Minute
)

// State says whether this client is listed with the tracker. Until the
// first attempt ends, it is neither Online nor has an Err.
type State struct {
	Online  bool
	Address string // this client's address, as the tracker sees it
	Err     error  // why it is offline
}

// Client keeps this client registered with the tracker while Parcel runs,
// reconnecting whenever the connection drops, and keeps its files listed.
type Client struct {
	addr     string
	id       *identity.Identity
	port     int
	lan      []string
	incoming func(token, lookupID string)

	mu      sync.Mutex
	files   map[string]bool // lookup IDs to keep listed
	state   State
	changed chan struct{}
	done    chan struct{}
	stopped chan struct{}
	close   sync.Once
}

// Start connects to the tracker at addr in the background. port is where
// this client accepts peers. incoming, if not nil, is called on its own
// goroutine when a downloader asks for a relayed connection.
func Start(addr string, id *identity.Identity, port int, incoming func(token, lookupID string)) *Client {
	c := &Client{
		addr:     addr,
		id:       id,
		port:     port,
		lan:      LANIPs(),
		incoming: incoming,
		files:    make(map[string]bool),
		changed:  make(chan struct{}, 1),
		done:     make(chan struct{}),
		stopped:  make(chan struct{}),
	}
	go c.run()
	return c
}

// Announce lists this client as a source of lookupID, now and after
// every reconnect.
func (c *Client) Announce(lookupID string) {
	c.mu.Lock()
	c.files[lookupID] = true
	c.mu.Unlock()
	c.poke()
}

// Withdraw stops listing lookupID.
func (c *Client) Withdraw(lookupID string) {
	c.mu.Lock()
	delete(c.files, lookupID)
	c.mu.Unlock()
	c.poke()
}

func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Close ends the session, which unlists every file, and waits for it.
func (c *Client) Close() {
	c.close.Do(func() { close(c.done) })
	<-c.stopped
}

func (c *Client) poke() {
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

func (c *Client) setState(s State) {
	c.mu.Lock()
	c.state = s
	c.mu.Unlock()
}

func (c *Client) wanted() map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	want := make(map[string]bool, len(c.files))
	for id := range c.files {
		want[id] = true
	}
	return want
}

func (c *Client) run() {
	defer close(c.stopped)
	wait := firstRetry
	for {
		registered, err := c.session()
		if err != nil {
			logx.Printf("[tracker] offline: %v", err)
		}
		c.setState(State{Err: err})
		if registered {
			wait = firstRetry
		}
		select {
		case <-c.done:
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, maxRetry)
	}
}

// session registers and then keeps the tracker's list of this client's
// files up to date until the connection fails or Close is called.
func (c *Client) session() (registered bool, err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-c.done:
			cancel()
		case <-ctx.Done():
		}
	}()

	conn, err := dial(ctx, c.addr)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	context.AfterFunc(ctx, func() { conn.Close() })

	r := bufio.NewReader(conn)
	address, err := c.register(conn, r)
	if err != nil {
		return false, err
	}
	c.setState(State{Online: true, Address: address})
	logx.Printf("[tracker] online, peers see this client at %s", address)

	packets := make(chan *protocol.Packet)
	failed := make(chan error, 1)
	go func() {
		for {
			conn.SetReadDeadline(time.Now().Add(silenceLimit))
			p, err := readPacket(r)
			if err != nil {
				failed <- err
				return
			}
			select {
			case packets <- p:
			case <-ctx.Done():
				return
			}
		}
	}()

	listed := make(map[string]bool)
	var pending []string // each request awaiting a reply, oldest first
	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	c.poke()

	for {
		select {
		case <-c.changed:
			want := c.wanted()
			for id := range want {
				if !listed[id] {
					if err := send(conn, protocol.PacketAnnounce, protocol.AnnouncePayload{LookupID: id}); err != nil {
						return true, err
					}
					listed[id] = true
					pending = append(pending, "announce of "+hash.Short(id))
				}
			}
			for id := range listed {
				if !want[id] {
					if err := send(conn, protocol.PacketWithdraw, protocol.WithdrawPayload{LookupID: id}); err != nil {
						return true, err
					}
					delete(listed, id)
					pending = append(pending, "withdrawal of "+hash.Short(id))
				}
			}

		case <-ping.C:
			if err := send(conn, protocol.PacketPing, struct{}{}); err != nil {
				return true, err
			}
			pending = append(pending, "ping")

		case p := <-packets:
			if p.Type == protocol.PacketIncoming {
				c.handleIncoming(p)
				continue
			}
			isReply := p.Type == protocol.PacketAck || p.Type == protocol.PacketPong || p.Type == protocol.PacketError
			if !isReply || len(pending) == 0 {
				return true, fmt.Errorf("unexpected %s from tracker", p.Type)
			}
			if p.Type == protocol.PacketError {
				var e protocol.ErrorPayload
				protocol.DecodePayload(p.Payload, &e)
				logx.Printf("[tracker] %s refused: %s", pending[0], e.Message)
			}
			pending = pending[1:]

		case err := <-failed:
			if ctx.Err() != nil {
				return true, nil
			}
			return true, fmt.Errorf("%w: %v", ErrUnreachable, err)

		case <-ctx.Done():
			return true, nil
		}
	}
}

func (c *Client) register(conn net.Conn, r *bufio.Reader) (string, error) {
	err := send(conn, protocol.PacketRegister, protocol.RegisterPayload{
		PublicKey: c.id.PublicKeyHex(),
		Port:      c.port,
		LANIPs:    c.lan,
	})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	var challenge protocol.ChallengePayload
	if err := expect(r, protocol.PacketChallenge, &challenge); err != nil {
		return "", err
	}
	err = send(conn, protocol.PacketProof, protocol.ProofPayload{Signature: signHex(c.id.Sign, challenge.Nonce)})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	var reg protocol.RegisteredPayload
	if err := expect(r, protocol.PacketRegistered, &reg); err != nil {
		return "", err
	}
	if !strings.EqualFold(reg.PeerID, c.id.PeerID) {
		return "", errors.New("tracker registered another PeerID")
	}
	return reg.Address, nil
}

func (c *Client) handleIncoming(p *protocol.Packet) {
	var in protocol.IncomingPayload
	if protocol.DecodePayload(p.Payload, &in) != nil || in.Token == "" || c.incoming == nil {
		return
	}
	go c.incoming(in.Token, strings.ToLower(in.LookupID))
}
