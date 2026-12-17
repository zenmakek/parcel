package transfer

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"

	"github.com/zenmakek/parcel/client/logx"
	"github.com/zenmakek/parcel/client/utils"
	"github.com/zenmakek/parcel/shared/protocol"
)

func SendFile(conn net.Conn, meta *Metadata) error {
	reader := bufio.NewReader(conn)

	hello, err := protocol.Encode(protocol.PacketHello, protocol.HelloPayload{
		Version: "1.0.0",
		Role:    "sender",
	})
	if err != nil {
		return fmt.Errorf("failed to encode hello: %w", err)
	}

	if _, err := fmt.Fprint(conn, hello); err != nil {
		return fmt.Errorf("failed to send hello: %w", err)
	}

	ackRaw, err := protocol.ReadLine(reader, protocol.MaxServerLine)
	if err != nil {
		return fmt.Errorf("failed to read OTP ack: %w", err)
	}

	ackPacket, err := protocol.Decode(ackRaw)
	if err != nil {
		return fmt.Errorf("failed to decode OTP ack: %w", err)
	}

	var ackPayload protocol.AckPayload
	if err := protocol.DecodePayload(ackPacket.Payload, &ackPayload); err != nil {
		return fmt.Errorf("failed to decode ack payload: %w", err)
	}

	otp := ackPayload.Message

	// logged because the TUI cannot show it yet
	logx.Printf("[transfer] OTP %s issued, waiting for receiver", otp)

	transferInit, err := protocol.Encode(protocol.PacketTransferInit, protocol.TransferInitPayload{
		OTP:       otp,
		Filename:  meta.Filename,
		Size:      meta.Size,
		IsArchive: meta.IsArchive,
	})
	if err != nil {
		return fmt.Errorf("failed to encode transfer init: %w", err)
	}

	if _, err := fmt.Fprint(conn, transferInit); err != nil {
		return fmt.Errorf("failed to send transfer init: %w", err)
	}

	readyRaw, err := protocol.ReadLine(reader, protocol.MaxServerLine)
	if err != nil {
		return fmt.Errorf("failed to read transfer ready: %w", err)
	}

	readyPacket, err := protocol.Decode(readyRaw)
	if err != nil {
		return fmt.Errorf("failed to decode transfer ready: %w", err)
	}

	switch readyPacket.Type {
	case protocol.PacketOTPExpired:
		return fmt.Errorf("OTP expired before receiver joined")
	case protocol.PacketTransferError:
		var errPayload protocol.TransferErrorPayload
		protocol.DecodePayload(readyPacket.Payload, &errPayload)
		return fmt.Errorf("relay error: %s", errPayload.Message)
	case protocol.PacketTransferReady:
		// continue
	default:
		return fmt.Errorf("unexpected packet type: %s", readyPacket.Type)
	}

	logx.Printf("[transfer] receiver connected, sending %s", meta.Filename)

	file, err := os.Open(meta.OriginalPath)
	if err != nil {
		return fmt.Errorf("failed to open file: %w", err)
	}
	defer file.Close()

	progress := utils.NewProgressReader(file, meta.Size, nil)

	written, err := io.Copy(conn, progress)
	if err != nil {
		return fmt.Errorf("failed to stream file: %w", err)
	}

	logx.Printf("[transfer] sent %d bytes", written)
	return nil
}
