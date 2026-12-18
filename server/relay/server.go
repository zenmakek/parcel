// Package relay passes bytes between two clients that cannot reach each
// other: v1 transfers matched by one-time code, and encrypted peer
// connections matched by a token the tracker hands out.
package relay

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/zenmakek/parcel/server/limit"
	"github.com/zenmakek/parcel/server/otp"
	"github.com/zenmakek/parcel/server/session"
	"github.com/zenmakek/parcel/shared/protocol"
)

const (
	helloTimeout     = 30 * time.Second
	v1Timeout        = 5 * time.Minute
	acceptRetryDelay = 500 * time.Millisecond
	maxWrongCodes    = 10 // per IP per minute
)

type Server struct {
	registry   *session.Registry
	wrongCodes *limit.Failures
	circuits   *circuits
}

// New creates a relay that reaches peers through n.
func New(n Notifier) *Server {
	return &Server{
		registry:   session.NewRegistry(),
		wrongCodes: limit.NewFailures(maxWrongCodes, time.Minute),
		circuits:   newCircuits(n),
	}
}

// Serve handles connections from ln until it is closed.
func (s *Server) Serve(ln net.Listener) error {
	fmt.Printf("[relay] listening on %s\n", ln.Addr())
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			fmt.Printf("[relay] accept error: %v\n", err)
			time.Sleep(acceptRetryDelay)
			continue
		}
		go s.handleConnection(conn)
	}
}

func (s *Server) handleConnection(conn net.Conn) {
	defer conn.Close()

	conn.SetDeadline(time.Now().Add(helloTimeout))
	reader := bufio.NewReader(conn)

	helloRaw, err := protocol.ReadLine(reader, protocol.MaxServerLine)
	if err != nil {
		return
	}

	helloPacket, err := protocol.Decode(strings.TrimSpace(helloRaw))
	if err != nil {
		sendError(conn, "", "malformed hello packet")
		return
	}

	if helloPacket.Type != protocol.PacketHello {
		sendError(conn, "", "expected HELLO packet")
		return
	}

	var helloPayload protocol.HelloPayload
	if err := protocol.DecodePayload(helloPacket.Payload, &helloPayload); err != nil {
		sendError(conn, "", "malformed hello payload")
		return
	}

	switch helloPayload.Role {
	case "sender":
		conn.SetDeadline(time.Now().Add(v1Timeout))
		s.handleSender(conn, reader)
	case "receiver":
		conn.SetDeadline(time.Now().Add(v1Timeout))
		s.handleReceiver(conn, reader)
	case protocol.RoleDial:
		s.circuits.dial(conn, reader)
	case protocol.RoleAccept:
		s.circuits.accept(conn, reader)
	default:
		sendError(conn, "", "unknown role")
	}
}

func (s *Server) handleSender(conn net.Conn, reader *bufio.Reader) {
	generatedOTP, err := otp.Generate()
	if err != nil {
		fmt.Printf("[relay] failed to generate OTP: %v\n", err)
		sendError(conn, "", "server failed to generate OTP")
		return
	}

	sess, err := s.registry.Create(generatedOTP, conn)
	if err != nil {
		fmt.Printf("[relay] failed to create session: %v\n", err)
		sendError(conn, "", "server failed to create session")
		return
	}

	ack, err := protocol.Encode(protocol.PacketAck, protocol.AckPayload{
		Message: generatedOTP,
	})
	if err != nil {
		s.registry.Destroy(generatedOTP)
		return
	}

	if _, err := fmt.Fprint(conn, ack); err != nil {
		s.registry.Destroy(generatedOTP)
		return
	}

	fmt.Printf("[relay] code issued to %s\n", conn.RemoteAddr())

	initRaw, err := protocol.ReadLine(reader, protocol.MaxServerLine)
	if err != nil {
		fmt.Printf("[relay] sender disconnected before transfer init: %v\n", err)
		s.registry.Destroy(generatedOTP)
		return
	}

	initPacket, err := protocol.Decode(strings.TrimSpace(initRaw))
	if err != nil || initPacket.Type != protocol.PacketTransferInit {
		fmt.Printf("[relay] expected TRANSFER_INIT from sender\n")
		s.registry.Destroy(generatedOTP)
		return
	}

	var initPayload protocol.TransferInitPayload
	if err := protocol.DecodePayload(initPacket.Payload, &initPayload); err != nil {
		fmt.Printf("[relay] failed to decode transfer init: %v\n", err)
		s.registry.Destroy(generatedOTP)
		return
	}

	err = s.registry.SetFile(generatedOTP, initPayload.Filename, initPayload.Size, initPayload.IsArchive)
	if err != nil {
		s.registry.Destroy(generatedOTP)
		return
	}

	fmt.Printf("[relay] transfer init: %d bytes\n", initPayload.Size)

	expiry := time.NewTimer(time.Until(sess.ExpiresAt))
	defer expiry.Stop()
	select {
	case <-sess.Joined:
	case <-sess.Done:
		return
	case <-expiry.C:
		fmt.Printf("[relay] code expired waiting for receiver\n")
		expired, _ := protocol.Encode(protocol.PacketOTPExpired, protocol.OTPExpiredPayload{
			OTP: generatedOTP,
		})
		fmt.Fprint(conn, expired)
		s.registry.Destroy(generatedOTP)
		return
	}

	ready, err := protocol.Encode(protocol.PacketTransferReady, protocol.TransferReadyPayload{
		OTP: generatedOTP,
	})
	if err != nil {
		s.registry.Destroy(generatedOTP)
		return
	}

	if _, err := fmt.Fprint(conn, ready); err != nil {
		fmt.Printf("[relay] failed to send transfer ready: %v\n", err)
		s.registry.Destroy(generatedOTP)
		return
	}

	conn.SetDeadline(time.Time{})

	written, err := io.CopyN(sess.ReceiverConn, conn, initPayload.Size)
	if err != nil && err != io.EOF {
		fmt.Printf("[relay] pipe error after %d bytes: %v\n", written, err)
		sendError(sess.ReceiverConn, generatedOTP, "transfer interrupted by sender disconnect")
		s.registry.Destroy(generatedOTP)
		return
	}

	fmt.Printf("[relay] transfer complete: %d bytes piped\n", written)
	s.registry.Destroy(generatedOTP)
}

func (s *Server) handleReceiver(conn net.Conn, reader *bufio.Reader) {
	joinRaw, err := protocol.ReadLine(reader, protocol.MaxServerLine)
	if err != nil {
		return
	}

	joinPacket, err := protocol.Decode(strings.TrimSpace(joinRaw))
	if err != nil {
		sendError(conn, "", "malformed OTP join packet")
		return
	}

	if joinPacket.Type != protocol.PacketOTPJoin {
		sendError(conn, "", "expected OTP_JOIN packet")
		return
	}

	var joinPayload protocol.OTPJoinPayload
	if err := protocol.DecodePayload(joinPacket.Payload, &joinPayload); err != nil {
		sendError(conn, "", "malformed OTP join payload")
		return
	}

	invalid := func() {
		packet, _ := protocol.Encode(protocol.PacketOTPInvalid, protocol.OTPInvalidPayload{
			OTP: joinPayload.OTP,
		})
		fmt.Fprint(conn, packet)
	}

	ip := limit.IP(conn.RemoteAddr())
	if s.wrongCodes.Blocked(ip) {
		fmt.Printf("[relay] %s blocked after %d wrong codes\n", ip, maxWrongCodes)
		invalid()
		return
	}

	sess, err := s.registry.JoinReceiver(joinPayload.OTP, conn)
	if err != nil {
		s.wrongCodes.Add(ip)
		fmt.Printf("[relay] join failed from %s: %v\n", ip, err)
		invalid()
		return
	}

	transferInit, err := protocol.Encode(protocol.PacketTransferInit, protocol.TransferInitPayload{
		OTP:       joinPayload.OTP,
		Filename:  sess.Filename,
		Size:      sess.Size,
		IsArchive: sess.IsArchive,
	})
	if err != nil {
		s.registry.Destroy(joinPayload.OTP)
		return
	}

	if _, err := fmt.Fprint(conn, transferInit); err != nil {
		fmt.Printf("[relay] failed to send transfer init to receiver: %v\n", err)
		s.registry.Destroy(joinPayload.OTP)
		return
	}

	conn.SetDeadline(time.Time{})

	// the sender's goroutine pipes the file; wait until the session ends
	<-sess.Done
}

func sendError(conn net.Conn, otp string, message string) {
	errPacket, err := protocol.Encode(protocol.PacketTransferError, protocol.TransferErrorPayload{
		OTP:     otp,
		Message: message,
	})
	if err != nil {
		return
	}
	fmt.Fprint(conn, errPacket)
}
