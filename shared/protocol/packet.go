package protocol

// v1 transfers through the relay, by one-time code
const (
	PacketHello            = "HELLO"
	PacketAck              = "ACK"
	PacketTransferInit     = "TRANSFER_INIT"
	PacketTransferReady    = "TRANSFER_READY"
	PacketTransferBegin    = "TRANSFER_BEGIN"
	PacketTransferComplete = "TRANSFER_COMPLETE"
	PacketTransferError    = "TRANSFER_ERROR"
	PacketOTPExpired       = "OTP_EXPIRED"
	PacketOTPJoin          = "OTP_JOIN"
	PacketOTPInvalid       = "OTP_INVALID"
)

// tracker, and relayed peer connections
const (
	PacketRegister    = "REGISTER"
	PacketChallenge   = "CHALLENGE"
	PacketProof       = "PROOF"
	PacketRegistered  = "REGISTERED"
	PacketAnnounce    = "ANNOUNCE"
	PacketWithdraw    = "WITHDRAW"
	PacketIncoming    = "INCOMING"
	PacketPing        = "PING"
	PacketPong        = "PONG"
	PacketLookup      = "LOOKUP"
	PacketPeerList    = "PEER_LIST"
	PacketError       = "ERROR"
	PacketRelayDial   = "RELAY_DIAL"
	PacketRelayAccept = "RELAY_ACCEPT"
	PacketRelayReady  = "RELAY_READY"
)

// between peers, inside the encrypted session
const (
	PacketManifestRequest  = "MANIFEST_REQUEST"
	PacketManifestResponse = "MANIFEST_RESPONSE"
	PacketChunkRequest     = "CHUNK_REQUEST"
	PacketChunkResponse    = "CHUNK_RESPONSE"
)

// STUN and hole punching, not used yet
const (
	PacketSTUNRequest      = "STUN_REQUEST"
	PacketSTUNResponse     = "STUN_RESPONSE"
	PacketHolePunchReady   = "HOLE_PUNCH_READY"
	PacketHolePunchConnect = "HOLE_PUNCH_CONNECT"
)
