//go:build full

package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shenwei322/nak/config"
)

// xhttp (Xray calls it splithttp) carries one proxy connection as several ordinary HTTP
// requests: numbered POSTs going up, one long-lived GET coming down. Nothing in a single
// request looks like a tunnel, which is the point — it survives CDNs that would refuse an
// Upgrade.
//
// Only the default mode is implemented: packet-up with stream-down, session and sequence
// in the path, payload in the body. Xray also supports stream-one, stream-up, three
// placements for session and sequence, three for the payload, and a padding system; each
// is a separate wire format and a profile that selects one would be silently mistranslated
// by a client that ignores the setting. Those profiles fail at dial time with the setting
// named, rather than connecting and behaving differently from what the operator asked for.
//
// The tests drive Xray's own ListenXH, so the wire format is checked against the
// implementation that defines it.

const (
	// Xray refuses to build a dialer whose per-post limit is not larger than its buffer
	// size, and its default is 1 MB. Matching the default keeps a profile written for Xray
	// working unchanged.
	xhttpMaxPost = 1 << 20

	// Every request carries padding. Xray's IsPaddingValid returns false for an empty value
	// unconditionally, so a request without it is answered 400 no matter what range the
	// server has configured. Its default range is 100..1000 characters.
	//
	// With obfuscation off — the default — the value travels in the query string of a
	// Referer header, not in the request URL and not in a header called X-Padding. Reading
	// the wrong one yields the same 400 as sending nothing.
	xhttpPaddingMin = 100
	xhttpPaddingMax = 1000

	// The server reaps a session that never opens its download stream after 30 seconds, so
	// the GET has to be in flight before uploads begin to matter.
	xhttpSessionTTL = 30 * time.Second
)

type xhttpDialer struct {
	name    string
	entry   config.ProxyEntry
	baseURL string
	host    string

	mu     sync.Mutex
	client *http.Client
}

func newXHTTPDialer(entry config.ProxyEntry) (Dialer, error) {
	if entry.Server == "" || entry.Port == 0 {
		return nil, fmt.Errorf("xhttp node needs server and port")
	}
	if err := requireXHTTPDefaultShape(entry); err != nil {
		return nil, err
	}

	scheme := "https"
	if !usesTLS(entry) {
		scheme = "http"
	}
	host := net.JoinHostPort(entry.Server, strconv.Itoa(entry.Port))
	// Xray normalises its configured path by appending a slash, then splits what follows it
	// on "/" to read the session and the sequence. A base URL without the trailing slash
	// would make the server's split see one fewer segment than the client wrote.
	path := strings.TrimSuffix(entry.XHTTPPath(), "/") + "/"

	return &xhttpDialer{
		name:    entry.Name,
		entry:   entry,
		host:    host,
		baseURL: scheme + "://" + host + path,
	}, nil
}

// requireXHTTPDefaultShape rejects the configurations this client cannot express, naming
// the key. A client that ignored `mode: stream-one` would still connect to some servers and
// then behave differently from the profile — which is worse than refusing.
func requireXHTTPDefaultShape(entry config.ProxyEntry) error {
	if mode := strings.TrimSpace(entry.XHTTPMode()); mode != "" && !strings.EqualFold(mode, "auto") && !strings.EqualFold(mode, "packet-up") {
		return fmt.Errorf("%w: xhttp mode %q needs a client this kernel does not have; only packet-up is implemented", ErrUnsupported, mode)
	}
	if placement := strings.TrimSpace(entry.XHTTPUplinkDataPlacement()); placement != "" && !strings.EqualFold(placement, "body") {
		return fmt.Errorf("%w: xhttp uplinkDataPlacement %q is not implemented; only body is", ErrUnsupported, placement)
	}
	return nil
}

func (d *xhttpDialer) Name() string { return d.name }

func (d *xhttpDialer) httpClient() *http.Client {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.client != nil {
		return d.client
	}

	// Xray disables keep-alives on HTTP/1.1 because chunked downloads misbehave when the
	// connection is reused. The same applies here: every connection gets its own transport,
	// and the transport dies with it.
	transport := &http.Transport{
		DisableKeepAlives:   true,
		DisableCompression:  true,
		ForceAttemptHTTP2:   false,
		MaxIdleConnsPerHost: -1,
	}
	if tlsClient, err := newNodeTLS(d.entry); err == nil && tlsClient != nil {
		transport.TLSClientConfig = tlsClient.config
	}

	d.client = &http.Client{Transport: transport}
	return d.client
}

// xhttpSessionID is a random 16-byte hex string, the same shape Xray generates. It has to
// be unique per connection: the server keys its upload queue by it.
// xhttpPadding builds the padding value: between 100 and 1000 characters, drawn at random.
// Xray's default method is repeat-x, so the content is irrelevant and only the length is
// checked.
func xhttpPadding() string {
	var one [2]byte
	if _, err := rand.Read(one[:]); err != nil {
		panic("xhttp: no entropy for padding: " + err.Error())
	}
	span := xhttpPaddingMax - xhttpPaddingMin
	length := xhttpPaddingMin + int(one[0])<<8%span
	if span > 0 {
		length = xhttpPaddingMin + (int(one[0])<<8|int(one[1]))%span
	}
	return strings.Repeat("x", length)
}

// addXHTTPPadding puts the padding where the server looks for it by default: the
// `x_padding` parameter inside the query string of the Referer header. The value is a run of
// the same character, which is what the default repeat-x method expects.
func addXHTTPPadding(request *http.Request) {
	request.Header.Set("Referer", "/?x_padding="+xhttpPadding())
}

func xhttpSessionID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand failing is not something a dial can recover from.
		panic("xhttp: no entropy for a session id: " + err.Error())
	}
	return hex.EncodeToString(raw[:])
}

func (d *xhttpDialer) DialContext(ctx context.Context, address string) (net.Conn, error) {
	client := d.httpClient()
	sessionID := xhttpSessionID()

	// The download stream goes first: without it the server has nowhere to write, and it
	// drops the session after 30 seconds.
	downloadCtx, cancelDownload := context.WithCancel(context.WithoutCancel(ctx))
	getURL := d.baseURL + sessionID
	getRequest, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, getURL, nil)
	if err != nil {
		cancelDownload()
		return nil, fmt.Errorf("xhttp download request: %w", err)
	}
	getRequest.Host = d.requestHost()
	addXHTTPPadding(getRequest)

	response, err := client.Do(getRequest)
	if err != nil {
		cancelDownload()
		return nil, fmt.Errorf("xhttp download: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		cancelDownload()
		return nil, fmt.Errorf("xhttp download refused with status %d", response.StatusCode)
	}

	conn := &xhttpConn{
		reader:   response.Body,
		client:   client,
		baseURL:  d.baseURL,
		session:  sessionID,
		host:     d.requestHost(),
		cancel:   cancelDownload,
		writeCtx: context.WithoutCancel(ctx),
	}

	// The destination is the first thing the tunnel carries, exactly as it would be on a raw
	// stream.
	if _, err := conn.Write([]byte(address)); err != nil {
		conn.Close()
		return nil, fmt.Errorf("xhttp write destination: %w", err)
	}
	return conn, nil
}

// requestHost is what goes in the Host header. It follows the TLS server name when there is
// one, because a CDN routes on that and a profile pointing at an IP would otherwise send the
// IP.
func (d *xhttpDialer) requestHost() string {
	if name := strings.TrimSpace(d.entry.TLSServerName()); name != "" {
		return name
	}
	return d.host
}

// xhttpConn is the net.Conn the rest of the kernel sees. Reads come from the download
// stream; each Write becomes one numbered POST.
type xhttpConn struct {
	reader   io.ReadCloser
	client   *http.Client
	baseURL  string
	session  string
	host     string
	cancel   context.CancelFunc
	writeCtx context.Context

	mu     sync.Mutex
	seq    int64
	closed bool
}

func (c *xhttpConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (c *xhttpConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	seq := c.seq
	c.seq++
	closed := c.closed
	c.mu.Unlock()

	if closed {
		return 0, net.ErrClosed
	}

	written := 0
	for written < len(p) {
		end := written + xhttpMaxPost
		if end > len(p) {
			end = len(p)
		}
		if err := c.post(seq, p[written:end]); err != nil {
			return written, err
		}
		seq++
		written = end
	}
	return written, nil
}

func (c *xhttpConn) post(seq int64, payload []byte) error {
	postURL := c.baseURL + c.session + "/" + strconv.FormatInt(seq, 10)
	request, err := http.NewRequestWithContext(c.writeCtx, http.MethodPost, postURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Host = c.host
	request.ContentLength = int64(len(payload))
	request.Header.Set("Content-Type", "application/octet-stream")
	addXHTTPPadding(request)

	response, err := c.client.Do(request)
	if err != nil {
		return err
	}
	// The body has to be drained for the connection to be reusable, but there is nothing in
	// it: an upload POST is acknowledged by its status alone.
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()

	if response.StatusCode >= 300 {
		return fmt.Errorf("xhttp upload refused with status %d", response.StatusCode)
	}
	return nil
}

func (c *xhttpConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	c.cancel()
	return c.reader.Close()
}

func (c *xhttpConn) LocalAddr() net.Addr  { return dummyAddr{} }
func (c *xhttpConn) RemoteAddr() net.Addr { return dummyAddr{} }

func (c *xhttpConn) SetDeadline(t time.Time) error {
	if closer, ok := c.reader.(interface{ SetDeadline(time.Time) error }); ok {
		return closer.SetDeadline(t)
	}
	return nil
}

func (c *xhttpConn) SetReadDeadline(t time.Time) error { return c.SetDeadline(t) }
func (c *xhttpConn) SetWriteDeadline(time.Time) error  { return nil }

var _ net.Conn = (*xhttpConn)(nil)
