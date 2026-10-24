//go:build full

package resolver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// maxDNSMessage bounds what a DoH server may send back. RFC 8484 messages are
	// small; anything larger than this is either a misconfiguration or an attempt to
	// make the kernel allocate on someone else's behalf.
	maxDNSMessage = 64 << 10
	dohTimeout    = 4 * time.Second
)

// isDoH reports whether a nameserver entry names a DoH endpoint. The check is on the
// scheme, because "8.8.8.8" and "https://8.8.8.8/dns-query" are different transports
// and guessing from a hostname would misread a server that serves both.
func isDoH(server string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(server)), "https://") ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(server)), "http://")
}

// dohLookup builds a lookup function that speaks RFC 8484. The wire format comes from
// x/net/dns/dnsmessage rather than from hand-packed bytes: a hand-packed message is the
// kind of thing that works against a server written the same way and breaks against a
// real one.
func dohLookup(server string) func(ctx context.Context, host string) ([]net.IP, error) {
	client := &http.Client{Timeout: dohTimeout}

	return func(ctx context.Context, host string) ([]net.IP, error) {
		var collected []net.IP
		for _, recordType := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
			ips, err := queryDoH(ctx, client, server, host, recordType)
			if err != nil {
				return nil, err
			}
			collected = append(collected, ips...)
		}
		return collected, nil
	}
}

func queryDoH(ctx context.Context, client *http.Client, server, host string, recordType dnsmessage.Type) ([]net.IP, error) {
	name, err := dnsmessage.NewName(strings.TrimSuffix(host, ".") + ".")
	if err != nil {
		return nil, fmt.Errorf("doh name %q: %w", host, err)
	}

	query := dnsmessage.Message{
		Header: dnsmessage.Header{RecursionDesired: true},
		Questions: []dnsmessage.Question{{
			Name:  name,
			Type:  recordType,
			Class: dnsmessage.ClassINET,
		}},
	}
	packed, err := query.Pack()
	if err != nil {
		return nil, fmt.Errorf("doh pack: %w", err)
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server, bytes.NewReader(packed))
	if err != nil {
		return nil, fmt.Errorf("doh request: %w", err)
	}
	request.Header.Set("Content-Type", "application/dns-message")
	request.Header.Set("Accept", "application/dns-message")

	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("doh exchange: %w", err)
	}
	defer response.Body.Close()

	// Only 200 carries a DNS message. A 404 usually means the URL is wrong, and treating
	// its HTML body as a DNS response produces a parse error that hides the real cause.
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("doh %s: status %d", server, response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, maxDNSMessage))
	if err != nil {
		return nil, fmt.Errorf("doh read: %w", err)
	}

	var answer dnsmessage.Message
	if err := answer.Unpack(body); err != nil {
		return nil, fmt.Errorf("doh unpack: %w", err)
	}
	if answer.RCode != dnsmessage.RCodeSuccess {
		// NXDOMAIN is an answer, not a failure, but it yields no addresses; the caller
		// treats an empty list the same way and falls through to its next rule.
		return nil, nil
	}

	var ips []net.IP
	for _, record := range answer.Answers {
		switch body := record.Body.(type) {
		case *dnsmessage.AResource:
			ips = append(ips, net.IP(body.A[:]))
		case *dnsmessage.AAAAResource:
			ips = append(ips, net.IP(body.AAAA[:]))
		}
	}
	return ips, nil
}
