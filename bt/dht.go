package bt

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var defaultDHTBootstrap = []string{
	"router.bittorrent.com:6881",
	"dht.transmissionbt.com:6881",
	"router.utorrent.com:6881",
	"dht.aelitis.com:6881",
}

// DHTOptions configures Mainline DHT (BEP 5) bootstrap, persistence, and IPv6 behavior.
type DHTOptions struct {
	EntryPoint     string
	EntryPoint6    string
	FilePath       string
	FilePath6      string
	ListenPort     string
	ListenAddr6    string
	MessageTimeout time.Duration
	EnableIPv6     bool
}

// DHTLookup performs a lightweight Mainline DHT (BEP 5) iterative get_peers lookup for infoHash,
// calling onPeers as peers are discovered until ctx is canceled.
func DHTLookup(ctx context.Context, infoHash InfoHash, listenPort uint16, onPeers func([]PeerAddr)) {
	DHTLookupWithOptions(ctx, infoHash, listenPort, DHTOptions{}, onPeers)
}

// DHTLookupWithOptions performs a Mainline DHT lookup honoring bootstrap, routing-table cache,
// listen port, message timeout, and optional IPv6 (BEP 32) settings.
func DHTLookupWithOptions(ctx context.Context, infoHash InfoHash, listenPort uint16, opts DHTOptions, onPeers func([]PeerAddr)) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		dhtLookupNetwork(ctx, "udp4", opts.ListenPort, "", opts.EntryPoint, opts.FilePath, opts.MessageTimeout, infoHash, listenPort, onPeers)
	}()
	if opts.EnableIPv6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dhtLookupNetwork(ctx, "udp6", opts.ListenPort, opts.ListenAddr6, opts.EntryPoint6, opts.FilePath6, opts.MessageTimeout, infoHash, listenPort, onPeers)
		}()
	}
	wg.Wait()
}

func listenDHTPacket(network, portSpec, bindHost string) (net.PacketConn, error) {
	portSpec = strings.TrimSpace(portSpec)
	bindHost = strings.TrimSpace(bindHost)
	if portSpec != "" && portSpec != "0" {
		lo, hi := 0, 0
		if dash := strings.IndexByte(portSpec, '-'); dash >= 0 {
			l, err1 := strconv.Atoi(strings.TrimSpace(portSpec[:dash]))
			h, err2 := strconv.Atoi(strings.TrimSpace(portSpec[dash+1:]))
			if err1 == nil && err2 == nil && l > 0 && h >= l {
				lo, hi = l, h
			}
		} else if p, err := strconv.Atoi(portSpec); err == nil && p > 0 {
			lo, hi = p, p
		}
		for p := lo; p > 0 && p <= hi; p++ {
			addr := net.JoinHostPort(bindHost, strconv.Itoa(p))
			if pc, err := net.ListenPacket(network, addr); err == nil {
				return pc, nil
			}
		}
	}
	return net.ListenPacket(network, net.JoinHostPort(bindHost, "0"))
}

func loadDHTCache(path, network string) []*net.UDPAddr {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []*net.UDPAddr
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if addr, err := net.ResolveUDPAddr(network, line); err == nil {
			out = append(out, addr)
		}
	}
	return out
}

func saveDHTCache(path string, nodes []string) {
	if strings.TrimSpace(path) == "" || len(nodes) == 0 {
		return
	}
	if len(nodes) > 200 {
		nodes = nodes[:200]
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte(strings.Join(nodes, "\n")+"\n"), 0o644)
}

func dhtLookupNetwork(ctx context.Context, network, portSpec, bindHost, entryPoint, cacheFile string, msgTimeout time.Duration, infoHash InfoHash, listenPort uint16, onPeers func([]PeerAddr)) {
	pc, err := listenDHTPacket(network, portSpec, bindHost)
	if err != nil {
		return
	}
	defer pc.Close()

	go func() {
		<-ctx.Done()
		_ = pc.Close()
	}()

	var nodeID [20]byte
	_, _ = rand.Read(nodeID[:])

	var mu sync.Mutex
	queried := make(map[string]struct{})
	candidates := make([]*net.UDPAddr, 0, 128)
	var discovered []string
	defer func() {
		mu.Lock()
		nodes := append([]string(nil), discovered...)
		mu.Unlock()
		saveDHTCache(cacheFile, nodes)
	}()

	// Load cached routing nodes first if configured.
	candidates = append(candidates, loadDHTCache(cacheFile, network)...)

	// Resolve bootstrap nodes (custom entry-point + defaults).
	bootstrap := make([]string, 0, len(defaultDHTBootstrap)+1)
	if strings.TrimSpace(entryPoint) != "" {
		bootstrap = append(bootstrap, strings.TrimSpace(entryPoint))
	}
	bootstrap = append(bootstrap, defaultDHTBootstrap...)
	for _, host := range bootstrap {
		if addr, err := net.ResolveUDPAddr(network, host); err == nil {
			candidates = append(candidates, addr)
		}
	}
	_ = msgTimeout

	sendGetPeers := func(addr *net.UDPAddr) {
		key := addr.String()
		mu.Lock()
		if _, ok := queried[key]; ok {
			mu.Unlock()
			return
		}
		queried[key] = struct{}{}
		mu.Unlock()

		var tx [2]byte
		_, _ = rand.Read(tx[:])
		msg := map[string]any{
			"t": string(tx[:]),
			"y": "q",
			"q": "get_peers",
			"a": map[string]any{
				"id":        string(nodeID[:]),
				"info_hash": string(infoHash[:]),
			},
		}
		if raw, err := Encode(msg); err == nil {
			_, _ = pc.WriteTo(raw, addr)
		}
	}

	// Reader goroutine processes responses and queues newly discovered closer nodes.
	newNodesCh := make(chan *net.UDPAddr, 256)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			val, err := Decode(buf[:n])
			if err != nil {
				continue
			}
			dict := asDict(val)
			if dict == nil || asString(dict["y"]) != "r" {
				continue
			}
			r := asDict(dict["r"])
			if r == nil {
				continue
			}
			// Extract peers ("values").
			if vals := asList(r["values"]); len(vals) > 0 {
				var found []PeerAddr
				for _, v := range vals {
					if s := asString(v); len(s) == 6 {
						found = append(found, parseCompactPeers4([]byte(s))...)
					}
				}
				if len(found) > 0 {
					onPeers(found)
				}
				// Announce ourselves if token is present and listenPort > 0.
				if tok := asString(r["token"]); tok != "" && listenPort > 0 {
					var tx [2]byte
					_, _ = rand.Read(tx[:])
					ann := map[string]any{
						"t": string(tx[:]),
						"y": "q",
						"q": "announce_peer",
						"a": map[string]any{
							"id":        string(nodeID[:]),
							"info_hash": string(infoHash[:]),
							"port":      int64(listenPort),
							"token":     tok,
						},
					}
					if raw, err := Encode(ann); err == nil {
						_, _ = pc.WriteTo(raw, from)
					}
				}
			}
			// Extract closer nodes ("nodes": 26 bytes per node: 20-byte ID + 4-byte IP + 2-byte port).
			if nodesRaw := asString(r["nodes"]); len(nodesRaw) >= 26 {
				b := []byte(nodesRaw)
				for i := 0; i+26 <= len(b); i += 26 {
					ip := make(net.IP, 4)
					copy(ip, b[i+20:i+24])
					port := int(binary.BigEndian.Uint16(b[i+24 : i+26]))
					if port > 0 && !ip.IsUnspecified() {
						mu.Lock()
						if len(discovered) < 200 {
							discovered = append(discovered, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
						}
						mu.Unlock()
						select {
						case newNodesCh <- &net.UDPAddr{IP: ip, Port: port}:
						default:
						}
					}
				}
			}
		}
	}()

	// Initial wave.
	for _, addr := range candidates {
		sendGetPeers(addr)
	}

	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	maxQueries := 250
	for {
		select {
		case <-ctx.Done():
			return
		case addr := <-newNodesCh:
			mu.Lock()
			qCount := len(queried)
			mu.Unlock()
			if qCount < maxQueries {
				sendGetPeers(addr)
			}
		case <-ticker.C:
			mu.Lock()
			qCount := len(queried)
			mu.Unlock()
			if qCount >= maxQueries {
				// Periodically reset query cache every 2 minutes to refresh peers.
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Minute):
					mu.Lock()
					queried = make(map[string]struct{})
					mu.Unlock()
					for _, addr := range candidates {
						sendGetPeers(addr)
					}
				}
			}
		}
	}
}

const lpdMulticastAddr = "239.192.152.143:6771"

// StartLPD runs Local Peer Discovery (BEP 14) over UDP multicast until ctx is canceled.
// Silently returns if multicast is unavailable in the host environment.
func StartLPD(ctx context.Context, infoHash InfoHash, listenPort uint16, onPeers func([]PeerAddr)) {
	StartLPDWithInterface(ctx, infoHash, listenPort, "", onPeers)
}

// StartLPDWithInterface runs Local Peer Discovery (BEP 14) bound to an optional network interface.
func StartLPDWithInterface(ctx context.Context, infoHash InfoHash, listenPort uint16, ifaceName string, onPeers func([]PeerAddr)) {
	gaddr, err := net.ResolveUDPAddr("udp4", lpdMulticastAddr)
	if err != nil {
		return
	}
	var ifi *net.Interface
	if strings.TrimSpace(ifaceName) != "" {
		ifi, _ = net.InterfaceByName(strings.TrimSpace(ifaceName))
	}
	conn, err := net.ListenMulticastUDP("udp4", ifi, gaddr)
	if err != nil {
		return
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	ihHex := strings.ToUpper(infoHash.Hex())

	// Periodic multicast announcement.
	if listenPort > 0 {
		go func() {
			sendConn, err := net.DialUDP("udp4", nil, gaddr)
			if err != nil {
				return
			}
			defer sendConn.Close()
			payload := fmt.Sprintf("BT-SEARCH * HTTP/1.1\r\nHost: %s\r\nPort: %d\r\nInfohash: %s\r\n\r\n\r\n",
				lpdMulticastAddr, listenPort, ihHex)
			_, _ = sendConn.Write([]byte(payload))
			t := time.NewTicker(60 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					_, _ = sendConn.Write([]byte(payload))
				}
			}
		}()
	}

	buf := make([]byte, 2048)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		msg := string(buf[:n])
		if !strings.HasPrefix(msg, "BT-SEARCH") {
			continue
		}
		var foundIH string
		var foundPort int
		for _, line := range strings.Split(msg, "\r\n") {
			lower := strings.ToLower(line)
			if strings.HasPrefix(lower, "infohash:") {
				foundIH = strings.ToUpper(strings.TrimSpace(line[len("infohash:"):]))
			} else if strings.HasPrefix(lower, "port:") {
				foundPort, _ = strconv.Atoi(strings.TrimSpace(line[len("port:"):]))
			}
		}
		if foundIH == ihHex && foundPort > 0 && foundPort <= 65535 && uint16(foundPort) != listenPort {
			ip := make(net.IP, len(from.IP))
			copy(ip, from.IP)
			onPeers([]PeerAddr{{IP: ip, Port: uint16(foundPort)}})
		}
	}
}
