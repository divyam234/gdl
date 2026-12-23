package bt

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PeerAddr is a discovered peer network endpoint.
type PeerAddr struct {
	IP   net.IP
	Port uint16
}

func (p PeerAddr) String() string {
	return net.JoinHostPort(p.IP.String(), strconv.Itoa(int(p.Port)))
}

// AnnounceRequest holds parameters for a tracker announce.
type AnnounceRequest struct {
	InfoHash   InfoHash
	PeerID     [20]byte
	Port       uint16
	Uploaded   int64
	Downloaded int64
	Left       int64
	Event      string // "", "started", "completed", "stopped"
	NumWant        int
	ExternalIP     string
	UserAgent      string
	ConnectTimeout time.Duration
	Timeout        time.Duration
}

// AnnounceResponse holds the parsed response from a tracker.
type AnnounceResponse struct {
	Interval   time.Duration
	Seeders    int
	Leechers   int
	Peers      []PeerAddr
	WarningMsg string
}

// TrackerStatus tracks the live state of a tracker URL for RPC / UI display.
type TrackerStatus struct {
	URL          string `json:"url"`
	Status       string `json:"status"` // "working", "updating", "error", "idle"
	Seeders      int    `json:"seeders"`
	Leechers     int    `json:"leechers"`
	Peers        int    `json:"peers"`
	LastError    string `json:"lastError,omitempty"`
	NextAnnounce int64  `json:"nextAnnounce,omitempty"`
}

// Announce dispatches an announce to an http://, https://, or udp:// tracker.
func Announce(ctx context.Context, httpClient *http.Client, trackerURL string, req AnnounceRequest) (*AnnounceResponse, error) {
	u, err := url.Parse(strings.TrimSpace(trackerURL))
	if err != nil {
		return nil, fmt.Errorf("bt: invalid tracker URL %q: %w", trackerURL, err)
	}
	if req.NumWant <= 0 {
		req.NumWant = 200
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return announceHTTP(ctx, httpClient, u, req)
	case "udp":
		return announceUDP(ctx, u, req)
	default:
		return nil, fmt.Errorf("bt: unsupported tracker scheme %q", u.Scheme)
	}
}

func announceHTTP(ctx context.Context, httpClient *http.Client, u *url.URL, req AnnounceRequest) (*AnnounceResponse, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 12 * time.Second}
	}
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	// Build query manually to ensure raw binary info_hash and peer_id are percent-encoded properly.
	sep := "?"
	if u.RawQuery != "" {
		sep = "&"
	}
	var sb strings.Builder
	sb.WriteString(u.String())
	sb.WriteString(sep)
	sb.WriteString("info_hash=")
	sb.WriteString(escapeRawBytes(req.InfoHash[:]))
	sb.WriteString("&peer_id=")
	sb.WriteString(escapeRawBytes(req.PeerID[:]))
	sb.WriteString("&port=")
	sb.WriteString(strconv.Itoa(int(req.Port)))
	sb.WriteString("&uploaded=")
	sb.WriteString(strconv.FormatInt(req.Uploaded, 10))
	sb.WriteString("&downloaded=")
	sb.WriteString(strconv.FormatInt(req.Downloaded, 10))
	sb.WriteString("&left=")
	sb.WriteString(strconv.FormatInt(req.Left, 10))
	sb.WriteString("&compact=1&no_peer_id=1&numwant=")
	sb.WriteString(strconv.Itoa(req.NumWant))
	if req.Event != "" {
		sb.WriteString("&event=")
		sb.WriteString(url.QueryEscape(req.Event))
	}
	if req.ExternalIP != "" {
		sb.WriteString("&ip=")
		sb.WriteString(url.QueryEscape(req.ExternalIP))
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, sb.String(), nil)
	if err != nil {
		return nil, err
	}
	ua := strings.TrimSpace(req.UserAgent)
	if ua == "" {
		ua = "gdl/1.2"
	}
	httpReq.Header.Set("User-Agent", ua)

	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("bt: tracker HTTP %d", resp.StatusCode)
	}
	val, err := Decode(body)
	if err != nil {
		return nil, fmt.Errorf("bt: tracker bencode decode: %w", err)
	}
	dict := asDict(val)
	if dict == nil {
		return nil, errors.New("bt: tracker response is not a dictionary")
	}
	if fail := asString(dict["failure reason"]); fail != "" {
		return nil, fmt.Errorf("bt: tracker failure: %s", fail)
	}

	out := &AnnounceResponse{
		Interval:   15 * time.Minute,
		WarningMsg: asString(dict["warning message"]),
	}
	if iv, ok := asInt64(dict["interval"]); ok && iv > 0 {
		out.Interval = time.Duration(iv) * time.Second
	}
	if c, ok := asInt64(dict["complete"]); ok {
		out.Seeders = int(c)
	}
	if ic, ok := asInt64(dict["incomplete"]); ok {
		out.Leechers = int(ic)
	}

	// Parse peers: compact string (BEP 23) or list of dicts (BEP 3).
	switch p := dict["peers"].(type) {
	case string:
		out.Peers = append(out.Peers, parseCompactPeers4([]byte(p))...)
	case []any:
		for _, item := range p {
			pd := asDict(item)
			if pd == nil {
				continue
			}
			ipStr := asString(pd["ip"])
			port, ok := asInt64(pd["port"])
			if !ok || port <= 0 || port > 65535 {
				continue
			}
			if ip := net.ParseIP(ipStr); ip != nil {
				out.Peers = append(out.Peers, PeerAddr{IP: ip, Port: uint16(port)})
			}
		}
	}
	// Parse IPv6 compact peers (BEP 7).
	if p6 := asString(dict["peers6"]); len(p6) >= 18 {
		out.Peers = append(out.Peers, parseCompactPeers6([]byte(p6))...)
	}
	return out, nil
}

const udpProtocolID uint64 = 0x41727101980

func announceUDP(ctx context.Context, u *url.URL, req AnnounceRequest) (*AnnounceResponse, error) {
	host := u.Host
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(host, "80")
	}
	connTimeout := req.ConnectTimeout
	if connTimeout <= 0 {
		connTimeout = 6 * time.Second
	}
	d := net.Dialer{Timeout: connTimeout}
	conn, err := d.DialContext(ctx, "udp", host)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	reqTimeout := req.Timeout
	if reqTimeout <= 0 {
		reqTimeout = 10 * time.Second
	}
	deadline := time.Now().Add(reqTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	// Step 1: Connect (BEP 15).
	txID := randUint32()
	var connectReq [16]byte
	binary.BigEndian.PutUint64(connectReq[0:8], udpProtocolID)
	binary.BigEndian.PutUint32(connectReq[8:12], 0) // action = connect
	binary.BigEndian.PutUint32(connectReq[12:16], txID)

	if _, err := conn.Write(connectReq[:]); err != nil {
		return nil, err
	}
	var connectResp [16]byte
	n, err := conn.Read(connectResp[:])
	if err != nil {
		return nil, err
	}
	if n < 16 {
		return nil, errors.New("bt: short UDP connect response")
	}
	if binary.BigEndian.Uint32(connectResp[0:4]) != 0 || binary.BigEndian.Uint32(connectResp[4:8]) != txID {
		return nil, errors.New("bt: invalid UDP connect response")
	}
	connID := binary.BigEndian.Uint64(connectResp[8:16])

	// Step 2: Announce (BEP 15).
	txID = randUint32()
	var annReq [98]byte
	binary.BigEndian.PutUint64(annReq[0:8], connID)
	binary.BigEndian.PutUint32(annReq[8:12], 1) // action = announce
	binary.BigEndian.PutUint32(annReq[12:16], txID)
	copy(annReq[16:36], req.InfoHash[:])
	copy(annReq[36:56], req.PeerID[:])
	binary.BigEndian.PutUint64(annReq[56:64], uint64(req.Downloaded))
	binary.BigEndian.PutUint64(annReq[64:72], uint64(req.Left))
	binary.BigEndian.PutUint64(annReq[72:80], uint64(req.Uploaded))
	var ev uint32
	switch req.Event {
	case "completed":
		ev = 1
	case "started":
		ev = 2
	case "stopped":
		ev = 3
	}
	binary.BigEndian.PutUint32(annReq[80:84], ev)
	if ip4 := net.ParseIP(strings.TrimSpace(req.ExternalIP)).To4(); ip4 != nil {
		copy(annReq[84:88], ip4)
	} else {
		binary.BigEndian.PutUint32(annReq[84:88], 0) // IP default
	}
	binary.BigEndian.PutUint32(annReq[88:92], randUint32())
	binary.BigEndian.PutUint32(annReq[92:96], uint32(int32(req.NumWant)))
	binary.BigEndian.PutUint16(annReq[96:98], req.Port)

	if _, err := conn.Write(annReq[:]); err != nil {
		return nil, err
	}
	buf := make([]byte, 8192)
	n, err = conn.Read(buf)
	if err != nil {
		return nil, err
	}
	if n < 20 {
		return nil, errors.New("bt: short UDP announce response")
	}
	action := binary.BigEndian.Uint32(buf[0:4])
	respTx := binary.BigEndian.Uint32(buf[4:8])
	if respTx != txID {
		return nil, errors.New("bt: UDP announce transaction ID mismatch")
	}
	if action == 3 {
		return nil, fmt.Errorf("bt: UDP tracker error: %s", string(buf[8:n]))
	}
	if action != 1 {
		return nil, fmt.Errorf("bt: unexpected UDP announce action %d", action)
	}
	interval := binary.BigEndian.Uint32(buf[8:12])
	leechers := binary.BigEndian.Uint32(buf[12:16])
	seeders := binary.BigEndian.Uint32(buf[16:20])

	out := &AnnounceResponse{
		Interval: time.Duration(interval) * time.Second,
		Seeders:  int(seeders),
		Leechers: int(leechers),
	}
	if out.Interval <= 0 {
		out.Interval = 15 * time.Minute
	}
	// Detect IPv6 vs IPv4 by remote address.
	isV6 := false
	if ua, ok := conn.RemoteAddr().(*net.UDPAddr); ok && ua.IP.To4() == nil {
		isV6 = true
	}
	if isV6 {
		out.Peers = parseCompactPeers6(buf[20:n])
	} else {
		out.Peers = parseCompactPeers4(buf[20:n])
	}
	return out, nil
}

func parseCompactPeers4(b []byte) []PeerAddr {
	n := len(b) / 6
	if n == 0 {
		return nil
	}
	out := make([]PeerAddr, 0, n)
	for i := 0; i < n; i++ {
		off := i * 6
		ip := make(net.IP, 4)
		copy(ip, b[off:off+4])
		port := binary.BigEndian.Uint16(b[off+4 : off+6])
		if port > 0 && !ip.IsUnspecified() {
			out = append(out, PeerAddr{IP: ip, Port: port})
		}
	}
	return out
}

func parseCompactPeers6(b []byte) []PeerAddr {
	n := len(b) / 18
	if n == 0 {
		return nil
	}
	out := make([]PeerAddr, 0, n)
	for i := 0; i < n; i++ {
		off := i * 18
		ip := make(net.IP, 16)
		copy(ip, b[off:off+16])
		port := binary.BigEndian.Uint16(b[off+16 : off+18])
		if port > 0 && !ip.IsUnspecified() {
			out = append(out, PeerAddr{IP: ip, Port: port})
		}
	}
	return out
}

func escapeRawBytes(b []byte) string {
	const hexDigits = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(b) * 3)
	for _, c := range b {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexDigits[c>>4])
			sb.WriteByte(hexDigits[c&0x0f])
		}
	}
	return sb.String()
}

func randUint32() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}
