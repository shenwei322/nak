//go:build !full

package socks

import "net"

// udpSupported tells the relay whether this build accepts UDP ASSOCIATE.
func udpSupported() bool { return false }

// serveUDPAssociate refuses the command. The lite build keeps the ADR-001 scope,
// which has no datagram path at all, so the refusal is a SOCKS5 reply code rather
// than an association that silently drops every packet.
func (s *Server) serveUDPAssociate(control net.Conn, _ string) {
	_ = writeReply(control, 0x07)
}
