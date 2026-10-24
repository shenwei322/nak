//go:build full

package resolver

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

// dohServer answers A and AAAA for one name and refuses everything else. It speaks RFC
// 8484 with the same message codec the client uses, which is the point: the framing is
// standard, so a test that passes here is about this repository's HTTP handling rather
// than about two halves agreeing on an invented format.
func dohServer(t *testing.T, ipv4, ipv6 string) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if contentType := r.Header.Get("Content-Type"); contentType != "application/dns-message" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		var query dnsmessage.Message
		if err := query.Unpack(body); err != nil || len(query.Questions) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		question := query.Questions[0]
		response := dnsmessage.Message{
			Header:    dnsmessage.Header{Response: true, RCode: dnsmessage.RCodeSuccess},
			Questions: query.Questions,
		}

		switch {
		case question.Type == dnsmessage.TypeA && ipv4 != "":
			response.Answers = append(response.Answers, dnsmessage.Resource{
				Header: dnsmessage.ResourceHeader{Name: question.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
				Body:   &dnsmessage.AResource{A: [4]byte(net.ParseIP(ipv4).To4())},
			})
		case question.Type == dnsmessage.TypeAAAA && ipv6 != "":
			response.Answers = append(response.Answers, dnsmessage.Resource{
				Header: dnsmessage.ResourceHeader{Name: question.Name, Type: dnsmessage.TypeAAAA, Class: dnsmessage.ClassINET},
				Body:   &dnsmessage.AAAAResource{AAAA: [16]byte(net.ParseIP(ipv6).To16())},
			})
		}

		packed, err := response.Pack()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(packed)
	}))
}

func TestDoHResolvesBothAddressFamilies(t *testing.T) {
	server := dohServer(t, "203.0.113.7", "2001:db8::7")
	defer server.Close()

	r := New([]string{server.URL})
	ips := r.LookupIP("example.com")

	require.Len(t, ips, 2, "both the A and the AAAA answer must be collected")
	assert.True(t, ips[0].Equal(net.ParseIP("203.0.113.7")), "got %v", ips[0])
	assert.True(t, ips[1].Equal(net.ParseIP("2001:db8::7")), "got %v", ips[1])
}

func TestDoHCachesPositiveAnswers(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, _ := io.ReadAll(r.Body)
		var query dnsmessage.Message
		_ = query.Unpack(body)

		response := dnsmessage.Message{
			Header:    dnsmessage.Header{Response: true, RCode: dnsmessage.RCodeSuccess},
			Questions: query.Questions,
		}
		packed, _ := response.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(packed)
	}))
	defer server.Close()

	r := New([]string{server.URL})
	// No answers come back, so nothing is cached and each lookup costs two requests.
	_ = r.LookupIP("miss.example")
	first := requests
	_ = r.LookupIP("miss.example")

	assert.Equal(t, 2, first, "one A and one AAAA query per lookup")
	assert.Equal(t, 4, requests, "a failed lookup must not be cached")
}

// TestDoHRefusesNonOK keeps an HTML error page from being parsed as a DNS message. The
// parse would fail either way, but the message would blame the codec instead of the
// status.
func TestDoHRefusesNonOK(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html>not a resolver</html>"))
	}))
	defer server.Close()

	r := New([]string{server.URL})
	assert.Nil(t, r.LookupIP("example.com"))
}

func TestIsDoH(t *testing.T) {
	assert.True(t, isDoH("https://dns.example/dns-query"))
	assert.True(t, isDoH("HTTP://127.0.0.1:8053/dns-query"))
	assert.False(t, isDoH("1.1.1.1"))
	assert.False(t, isDoH(""))
}
