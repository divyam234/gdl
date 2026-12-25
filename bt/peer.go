package bt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	msgChoke         byte = 0
	msgUnchoke       byte = 1
	msgInterested    byte = 2
	msgNotInterested byte = 3
	msgHave          byte = 4
	msgBitfield      byte = 5
	msgRequest       byte = 6
	msgPiece         byte = 7
	msgCancel        byte = 8
	msgPort          byte = 9
	// BEP 6 Fast Extension
	msgSuggestPiece  byte = 13
	msgHaveAll       byte = 14
	msgHaveNone      byte = 15
	msgRejectRequest byte = 16
	msgAllowedFast   byte = 17
	// BEP 10 Extension Protocol
	msgExtended byte = 20

	extIDHandshake byte = 0
	extIDMetadata  byte = 1
	extIDPEX       byte = 2

	metadataPieceSize = 16384
)

var btProtocolHeader = [20]byte{
	19, 'B', 'i', 't', 'T', 'o', 'r', 'r', 'e', 'n', 't', ' ', 'p', 'r', 'o', 't', 'o', 'c', 'o', 'l',
}

// PeerInfo is a read-only snapshot of a connected peer (matches aria2.getPeers).
type PeerInfo struct {
	PeerID        string `json:"peerId"`
	IP            string `json:"ip"`
	Port          string `json:"port"`
	Bitfield      string `json:"bitfield"`
	AmChoking     bool   `json:"amChoking"`
	PeerChoking   bool   `json:"peerChoking"`
	DownloadSpeed int64  `json:"downloadSpeed"`
	UploadSpeed   int64  `json:"uploadSpeed"`
	Seeder        bool   `json:"seeder"`
	Client        string `json:"client,omitempty"`
}

type peerConn struct {
	session *Session
	key     string
	ip      string
	port    uint16
	conn    net.Conn
	br      *bufio.Reader
	bw      *bufio.Writer
	sendMu  sync.Mutex

	remotePeerID [20]byte
	remoteClient string
	supportsExt  bool
	supportsFast bool
	remoteUTMeta byte
	remoteUTPEX  byte
	metaSize     int
	remoteReqq   int

	mu            sync.Mutex
	amChoking     bool
	amInterested  bool
	peerChoking   bool
	peerInterested bool
	has            []uint64
	hasLen         int
	hasCount       int
	bfSnap         []uint64
	reqScratch     []BlockRequest
	pendingBF      []byte
	pendingHaveAll bool
	pendingHaves   []int
	inFlight       int
	maxInFlight    int
	closed         bool

	// Speed accounting (lock-free atomics).
	dlBytes          atomic.Int64
	ulBytes          atomic.Int64
	lastDlBytes      int64
	lastUlBytes      int64
	dlSpeed          atomic.Int64
	ulSpeed          atomic.Int64
	sendSeq          atomic.Uint64
	lastKeepAliveSeq uint64
	lastTick         time.Time
	connectedAt      time.Time
	lastPieceAt      time.Time
	seeder           atomic.Bool
}

var (
	peerReaderPool = sync.Pool{
		New: func() any {
			return bufio.NewReaderSize(nil, 32*1024)
		},
	}
	peerWriterPool = sync.Pool{
		New: func() any {
			return bufio.NewWriterSize(nil, 8*1024)
		},
	}
	peerMsgBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, BlockSize+16)
			return &b
		},
	}
)

func newPeerConn(s *Session, conn net.Conn, ip string, port uint16) *peerConn {
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	br := peerReaderPool.Get().(*bufio.Reader)
	br.Reset(conn)
	bw := peerWriterPool.Get().(*bufio.Writer)
	bw.Reset(conn)
	return &peerConn{
		session:     s,
		key:         net.JoinHostPort(ip, strconv.Itoa(int(port))),
		ip:          ip,
		port:        port,
		conn:        conn,
		br:          br,
		bw:          bw,
		amChoking:   true,
		peerChoking: true,
		maxInFlight: 96,
		remoteReqq:  250,
		lastTick:    time.Now(),
		connectedAt: time.Now(),
		lastPieceAt: time.Now(),
	}
}

func (p *peerConn) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	_ = p.conn.Close()
	p.sendMu.Lock()
	if p.bw != nil {
		p.bw.Reset(nil)
		peerWriterPool.Put(p.bw)
		p.bw = nil
	}
	p.sendMu.Unlock()
}

func (p *peerConn) handshake(infoHash InfoHash, peerID [20]byte, incoming bool) error {
	_ = p.conn.SetDeadline(time.Now().Add(10 * time.Second))
	defer p.conn.SetDeadline(time.Time{})

	var out [68]byte
	copy(out[0:20], btProtocolHeader[:])
	out[25] |= 0x10 // BEP 10 Extension Protocol
	out[27] |= 0x04 // BEP 6 Fast Extension
	out[27] |= 0x01 // BEP 5 DHT
	copy(out[28:48], infoHash[:])
	copy(out[48:68], peerID[:])

	if !incoming {
		if _, err := p.conn.Write(out[:]); err != nil {
			return err
		}
	}

	var in [68]byte
	if _, err := io.ReadFull(p.br, in[:]); err != nil {
		return err
	}
	if !bytes.Equal(in[0:20], btProtocolHeader[:]) {
		return errors.New("bt: invalid protocol header")
	}
	if !bytes.Equal(in[28:48], infoHash[:]) {
		return errors.New("bt: info hash mismatch")
	}
	copy(p.remotePeerID[:], in[48:68])
	if p.remotePeerID == peerID {
		return errors.New("bt: connected to self")
	}
	p.supportsExt = (in[25] & 0x10) != 0
	p.supportsFast = (in[27] & 0x04) != 0

	if incoming {
		if _, err := p.conn.Write(out[:]); err != nil {
			return err
		}
	}
	return nil
}

func (p *peerConn) sendExtendedHandshake() error {
	if !p.supportsExt {
		return nil
	}
	m := map[string]any{
		"ut_metadata": int64(extIDMetadata),
	}
	if p.session.cfg.EnablePEX && !p.session.isPrivate() {
		m["ut_pex"] = int64(extIDPEX)
	}
	agent := strings.TrimSpace(p.session.cfg.PeerAgent)
	if agent == "" {
		agent = "gdl 1.2"
	}
	hs := map[string]any{
		"m":    m,
		"v":    agent,
		"reqq": int64(256),
	}
	if lp := p.session.ListenPort(); lp > 0 {
		hs["p"] = int64(lp)
	}
	if raw := p.session.rawInfoBytes(); len(raw) > 0 {
		hs["metadata_size"] = int64(len(raw))
	}
	payload, err := Encode(hs)
	if err != nil {
		return err
	}
	return p.writeExtended(extIDHandshake, payload)
}

func (p *peerConn) sendInitialBitfield() error {
	st := p.session.getStorage()
	if st == nil {
		return nil
	}
	bf := st.BitfieldBytes()
	if len(bf) == 0 {
		return nil
	}
	// If peer supports BEP 6 and we have all or none, send compact message.
	_, _, haveCount, _ := st.Progress()
	numPieces := st.meta.NumPieces()
	if p.supportsFast {
		if haveCount == 0 {
			return p.writeSimple(msgHaveNone)
		}
		if haveCount == numPieces {
			return p.writeSimple(msgHaveAll)
		}
	}
	if haveCount == 0 {
		return nil
	}
	return p.writeMsg(msgBitfield, bf)
}

func (p *peerConn) writeSimple(id byte) error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.bw == nil {
		return net.ErrClosed
	}
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[0:4], 1)
	hdr[4] = id
	if _, err := p.bw.Write(hdr[:]); err != nil {
		return err
	}
	p.sendSeq.Add(1)
	return p.bw.Flush()
}

func (p *peerConn) writeMsg(id byte, payload []byte) error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.bw == nil {
		return net.ErrClosed
	}
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(1+len(payload)))
	hdr[4] = id
	if _, err := p.bw.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := p.bw.Write(payload); err != nil {
			return err
		}
	}
	p.sendSeq.Add(1)
	return p.bw.Flush()
}

func (p *peerConn) writeExtended(extID byte, payload []byte) error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.bw == nil {
		return net.ErrClosed
	}
	var hdr [6]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(2+len(payload)))
	hdr[4] = msgExtended
	hdr[5] = extID
	if _, err := p.bw.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := p.bw.Write(payload); err != nil {
			return err
		}
	}
	p.sendSeq.Add(1)
	return p.bw.Flush()
}

func (p *peerConn) sendHave(index int) error {
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], uint32(index))
	return p.writeMsg(msgHave, buf[:])
}

func (p *peerConn) sendCancel(index, begin, length int) error {
	var buf [12]byte
	binary.BigEndian.PutUint32(buf[0:4], uint32(index))
	binary.BigEndian.PutUint32(buf[4:8], uint32(begin))
	binary.BigEndian.PutUint32(buf[8:12], uint32(length))
	return p.writeMsg(msgCancel, buf[:])
}

func (p *peerConn) sendRequestsBatch(reqs []BlockRequest) error {
	if len(reqs) == 0 {
		return nil
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.bw == nil {
		return net.ErrClosed
	}
	var frame [17]byte
	binary.BigEndian.PutUint32(frame[0:4], 13)
	frame[4] = msgRequest
	for _, r := range reqs {
		binary.BigEndian.PutUint32(frame[5:9], uint32(r.Index))
		binary.BigEndian.PutUint32(frame[9:13], uint32(r.Begin))
		binary.BigEndian.PutUint32(frame[13:17], uint32(r.Length))
		if _, err := p.bw.Write(frame[:]); err != nil {
			return err
		}
	}
	p.sendSeq.Add(1)
	return p.bw.Flush()
}

func (p *peerConn) sendPiece(index, begin int, data []byte) error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.bw == nil {
		return net.ErrClosed
	}
	var hdr [13]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(9+len(data)))
	hdr[4] = msgPiece
	binary.BigEndian.PutUint32(hdr[5:9], uint32(index))
	binary.BigEndian.PutUint32(hdr[9:13], uint32(begin))
	if _, err := p.bw.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := p.bw.Write(data); err != nil {
		return err
	}
	p.sendSeq.Add(1)
	return p.bw.Flush()
}

func (p *peerConn) sendKeepAlive() error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.bw == nil {
		return net.ErrClosed
	}
	var z [4]byte
	if _, err := p.bw.Write(z[:]); err != nil {
		return err
	}
	p.sendSeq.Add(1)
	return p.bw.Flush()
}

func (p *peerConn) ensureBitfieldLen(numPieces int) {
	words := (numPieces + 63) / 64
	if len(p.has) < words {
		grown := make([]uint64, words)
		copy(grown, p.has)
		p.has = grown
	}
	if p.hasLen < numPieces {
		p.hasLen = numPieces
	}
}

func (p *peerConn) hasBitLocked(idx int) bool {
	return bitsetHas(p.has, idx)
}

func (p *peerConn) setBitLocked(idx int) bool {
	w := idx >> 6
	mask := uint64(1) << uint(idx&63)
	if (p.has[w] & mask) != 0 {
		return false
	}
	p.has[w] |= mask
	return true
}

func (p *peerConn) isSeeder() bool {
	return p.seeder.Load()
}

func (p *peerConn) snapshotInfo() PeerInfo {
	p.mu.Lock()
	amChoke := p.amChoking
	peerChoke := p.peerChoking
	bfBytes := make([]byte, (p.hasLen+7)/8)
	if p.seeder.Load() {
		for i := 0; i < p.hasLen; i++ {
			bfBytes[i/8] |= 1 << (7 - uint(i%8))
		}
	} else {
		for i := 0; i < p.hasLen; i++ {
			if p.hasBitLocked(i) {
				bfBytes[i/8] |= 1 << (7 - uint(i%8))
			}
		}
	}
	hasCount := p.hasCount
	client := p.remoteClient
	p.mu.Unlock()

	seeder := false
	if st := p.session.getStorage(); st != nil && st.meta.NumPieces() > 0 {
		seeder = hasCount >= st.meta.NumPieces()
	}

	return PeerInfo{
		PeerID:        hex.EncodeToString(p.remotePeerID[:]),
		IP:            p.ip,
		Port:          strconv.Itoa(int(p.port)),
		Bitfield:      hex.EncodeToString(bfBytes),
		AmChoking:     amChoke,
		PeerChoking:   peerChoke,
		DownloadSpeed: p.dlSpeed.Load(),
		UploadSpeed:   p.ulSpeed.Load(),
		Seeder:        seeder,
		Client:        client,
	}
}

func (p *peerConn) updateSpeeds(now time.Time) {
	p.mu.Lock()
	dt := now.Sub(p.lastTick).Seconds()
	if dt < 0.2 {
		p.mu.Unlock()
		return
	}
	dl := p.dlBytes.Load()
	ul := p.ulBytes.Load()
	dlRate := int64(float64(dl-p.lastDlBytes) / dt)
	ulRate := int64(float64(ul-p.lastUlBytes) / dt)
	p.lastDlBytes = dl
	p.lastUlBytes = ul
	p.lastTick = now

	// Adaptive pipeline depth: keep high-BDP WAN pipes saturated (up to remoteReqq, capped at 384).
	capReq := p.remoteReqq
	if capReq < 64 {
		capReq = 64
	}
	if capReq > 384 {
		capReq = 384
	}
	var target int
	if dlRate > 16*1024*1024 {
		target = 384
	} else if dlRate > 8*1024*1024 {
		target = 256
	} else if dlRate > 2*1024*1024 {
		target = 160
	} else if dlRate > 512*1024 {
		target = 96
	} else {
		target = 64
	}
	if target > capReq {
		target = capReq
	}
	p.maxInFlight = target

	// Recover from silently dropped requests on WAN peers so pipeline never stalls.
	stalled := !p.closed && !p.peerChoking && p.inFlight > 0 && now.Sub(p.lastPieceAt) >= 2500*time.Millisecond
	if stalled {
		p.inFlight = 0
		p.lastPieceAt = now
	}
	p.mu.Unlock()

	p.dlSpeed.Store(dlRate)
	p.ulSpeed.Store(ulRate)
	if stalled {
		go func() {
			if sched := p.session.getScheduler(); sched != nil {
				sched.ReleasePeerRequests(p.key)
			}
			_ = p.fillPipeline()
		}()
	}
}

func (p *peerConn) run(ctx context.Context) {
	defer func() {
		p.Close()
		p.session.removePeer(p)
		if p.br != nil {
			p.br.Reset(nil)
			peerReaderPool.Put(p.br)
			p.br = nil
		}
	}()

	if err := p.sendExtendedHandshake(); err != nil {
		return
	}
	if err := p.sendInitialBitfield(); err != nil {
		return
	}
	// Unchoke peers right away so seeding & tit-for-tat start immediately.
	p.mu.Lock()
	p.amChoking = false
	p.mu.Unlock()
	if err := p.writeSimple(msgUnchoke); err != nil {
		return
	}

	var lenBuf [4]byte
	// Pooled 16 KiB + 16 B message buffer for zero-alloc msgPiece reads; oversized messages use a temp buffer.
	mbp := peerMsgBufPool.Get().(*[]byte)
	defer peerMsgBufPool.Put(mbp)
	msgBuf := *mbp

	lastDeadline := time.Now()
	_ = p.conn.SetReadDeadline(lastDeadline.Add(2 * time.Minute))

	for {
		if ctx.Err() != nil {
			return
		}
		if now := time.Now(); now.Sub(lastDeadline) >= 15*time.Second {
			lastDeadline = now
			_ = p.conn.SetReadDeadline(now.Add(2 * time.Minute))
		}
		if _, err := io.ReadFull(p.br, lenBuf[:]); err != nil {
			return
		}
		msgLen := binary.BigEndian.Uint32(lenBuf[:])
		if msgLen == 0 {
			continue // keep-alive
		}
		if msgLen > 4*1024*1024 {
			return // sanity cap
		}
		var payload []byte
		if int(msgLen) <= len(msgBuf) {
			payload = msgBuf[:msgLen]
		} else {
			payload = make([]byte, msgLen)
		}
		if _, err := io.ReadFull(p.br, payload); err != nil {
			return
		}
		msgID := payload[0]
		body := payload[1:]

		if err := p.handleMessage(ctx, msgID, body); err != nil {
			return
		}
	}
}

func (p *peerConn) handleMessage(ctx context.Context, msgID byte, body []byte) error {
	switch msgID {
	case msgChoke:
		p.mu.Lock()
		p.peerChoking = true
		p.inFlight = 0
		p.mu.Unlock()
		if sched := p.session.getScheduler(); sched != nil {
			sched.ReleasePeerRequests(p.key)
		}

	case msgUnchoke:
		p.mu.Lock()
		p.peerChoking = false
		p.mu.Unlock()
		return p.fillPipeline()

	case msgInterested:
		p.mu.Lock()
		p.peerInterested = true
		wasChoking := p.amChoking
		if wasChoking {
			p.amChoking = false
		}
		p.mu.Unlock()
		if wasChoking {
			return p.writeSimple(msgUnchoke)
		}

	case msgNotInterested:
		p.mu.Lock()
		p.peerInterested = false
		p.mu.Unlock()

	case msgHave:
		if len(body) < 4 {
			return nil
		}
		idx := int(binary.BigEndian.Uint32(body[0:4]))
		st := p.session.getStorage()
		if st == nil {
			p.mu.Lock()
			p.pendingHaves = append(p.pendingHaves, idx)
			p.mu.Unlock()
			return nil
		}
		if idx < 0 || idx >= st.meta.NumPieces() {
			return nil
		}
		p.mu.Lock()
		p.ensureBitfieldLen(st.meta.NumPieces())
		if p.setBitLocked(idx) {
			p.hasCount++
			if p.hasCount >= st.meta.NumPieces() {
				p.seeder.Store(true)
			}
		}
		p.mu.Unlock()
		if sched := p.session.getScheduler(); sched != nil {
			sched.PeerHasPiece(idx)
		}
		return p.maybeInterestedAndRequest()

	case msgBitfield:
		st := p.session.getStorage()
		if st == nil {
			p.mu.Lock()
			p.pendingBF = append([]byte(nil), body...)
			p.mu.Unlock()
			return nil
		}
		numPieces := st.meta.NumPieces()
		p.mu.Lock()
		p.has = make([]uint64, (numPieces+63)/64)
		p.hasLen = numPieces
		p.hasCount = 0
		for i := 0; i < numPieces; i++ {
			byteIdx := i / 8
			if byteIdx < len(body) && body[byteIdx]&(1<<(7-uint(i%8))) != 0 {
				p.has[i>>6] |= 1 << uint(i&63)
				p.hasCount++
			}
		}
		isSeed := p.hasCount >= numPieces
		if isSeed {
			p.seeder.Store(true)
		}
		var bfCopy []uint64
		if !isSeed {
			bfCopy = append([]uint64(nil), p.has...)
		}
		p.mu.Unlock()
		if sched := p.session.getScheduler(); sched != nil {
			sched.addPeerBitset(isSeed, bfCopy)
		}
		return p.maybeInterestedAndRequest()

	case msgHaveAll:
		st := p.session.getStorage()
		if st == nil {
			p.mu.Lock()
			p.pendingHaveAll = true
			p.mu.Unlock()
			return nil
		}
		numPieces := st.meta.NumPieces()
		p.mu.Lock()
		p.has = nil
		p.hasLen = numPieces
		p.hasCount = numPieces
		p.seeder.Store(true)
		p.mu.Unlock()
		if sched := p.session.getScheduler(); sched != nil {
			sched.addPeerBitset(true, nil)
		}
		return p.maybeInterestedAndRequest()

	case msgHaveNone:
		st := p.session.getStorage()
		if st != nil {
			p.mu.Lock()
			p.has = make([]uint64, (st.meta.NumPieces()+63)/64)
			p.hasLen = st.meta.NumPieces()
			p.hasCount = 0
			p.mu.Unlock()
		}

	case msgRequest:
		if len(body) < 12 {
			return nil
		}
		p.mu.Lock()
		choking := p.amChoking
		p.mu.Unlock()
		if choking {
			return nil
		}
		index := int(binary.BigEndian.Uint32(body[0:4]))
		begin := int(binary.BigEndian.Uint32(body[4:8]))
		length := int(binary.BigEndian.Uint32(body[8:12]))
		if length <= 0 || length > 128*1024 {
			return nil
		}
		st := p.session.getStorage()
		if st == nil {
			return nil
		}
		data, err := st.ReadBlock(index, begin, length)
		if err != nil {
			if p.supportsFast {
				var rej [12]byte
				binary.BigEndian.PutUint32(rej[0:4], uint32(index))
				binary.BigEndian.PutUint32(rej[4:8], uint32(begin))
				binary.BigEndian.PutUint32(rej[8:12], uint32(length))
				_ = p.writeMsg(msgRejectRequest, rej[:])
			}
			return nil
		}
		p.session.waitUploadRate(ctx, len(data))
		if err := p.sendPiece(index, begin, data); err != nil {
			return err
		}
		p.ulBytes.Add(int64(len(data)))
		p.session.uploadedBytes.Add(int64(len(data)))

	case msgPiece:
		if len(body) < 8 {
			return nil
		}
		index := int(binary.BigEndian.Uint32(body[0:4]))
		begin := int(binary.BigEndian.Uint32(body[4:8]))
		blockData := body[8:]
		n := len(blockData)
		p.dlBytes.Add(int64(n))
		p.session.downloadedWire.Add(int64(n))
		p.session.waitDownloadRate(ctx, n)

		p.mu.Lock()
		if p.inFlight > 0 {
			p.inFlight--
		}
		p.lastPieceAt = time.Now()
		p.mu.Unlock()

		sched := p.session.getScheduler()
		if sched != nil {
			res := sched.SubmitBlock(p.key, index, begin, blockData)
			if len(res.CancelPeers) > 0 {
				p.session.cancelBlockOnPeers(res.CancelPeers, index, begin, n)
			}
			if res.PieceCompleted {
				p.session.submitVerifiedPieceWrite(res.PieceIndex, res.PieceData)
			}
		}
		return p.fillPipeline()

	case msgRejectRequest:
		if len(body) < 12 {
			return nil
		}
		index := int(binary.BigEndian.Uint32(body[0:4]))
		begin := int(binary.BigEndian.Uint32(body[4:8]))
		p.mu.Lock()
		if p.inFlight > 0 {
			p.inFlight--
		}
		p.mu.Unlock()
		if sched := p.session.getScheduler(); sched != nil {
			sched.ReleaseBlock(p.key, index, begin)
		}

	case msgExtended:
		if len(body) < 1 {
			return nil
		}
		return p.handleExtended(body[0], body[1:])
	}
	return nil
}

func (p *peerConn) handleExtended(extID byte, body []byte) error {
	switch extID {
	case extIDHandshake:
		val, err := Decode(body)
		if err != nil {
			return nil
		}
		d := asDict(val)
		if d == nil {
			return nil
		}
		if v := asString(d["v"]); v != "" {
			p.mu.Lock()
			p.remoteClient = v
			p.mu.Unlock()
		}
		if ms, ok := asInt64(d["metadata_size"]); ok && ms > 0 {
			p.metaSize = int(ms)
		}
		if reqq, ok := asInt64(d["reqq"]); ok && reqq >= 32 {
			p.mu.Lock()
			p.remoteReqq = int(min(reqq, 512))
			p.mu.Unlock()
		}
		if m := asDict(d["m"]); m != nil {
			if id, ok := asInt64(m["ut_metadata"]); ok && id > 0 && id < 256 {
				p.remoteUTMeta = byte(id)
			}
			if id, ok := asInt64(m["ut_pex"]); ok && id > 0 && id < 256 {
				p.remoteUTPEX = byte(id)
			}
		}
		// If we are fetching magnet metadata and this peer supports ut_metadata, request pieces!
		if p.session.needsMetadata() && p.remoteUTMeta != 0 && p.metaSize > 0 {
			p.requestMetadataPieces()
		}

	case extIDMetadata:
		val, consumed, err := DecodePrefix(body)
		if err != nil {
			return nil
		}
		d := asDict(val)
		if d == nil {
			return nil
		}
		msgType, _ := asInt64(d["msg_type"])
		piece, _ := asInt64(d["piece"])
		switch msgType {
		case 0: // request from peer
			raw := p.session.rawInfoBytes()
			if len(raw) == 0 || p.remoteUTMeta == 0 {
				return nil
			}
			start := int(piece) * metadataPieceSize
			if start < 0 || start >= len(raw) {
				resp, _ := Encode(map[string]any{"msg_type": int64(2), "piece": piece})
				return p.writeExtended(p.remoteUTMeta, resp)
			}
			end := min(start+metadataPieceSize, len(raw))
			hdr, _ := Encode(map[string]any{
				"msg_type":   int64(1),
				"piece":      piece,
				"total_size": int64(len(raw)),
			})
			msg := make([]byte, len(hdr)+(end-start))
			copy(msg, hdr)
			copy(msg[len(hdr):], raw[start:end])
			return p.writeExtended(p.remoteUTMeta, msg)

		case 1: // data received for magnet metadata
			totalSize, _ := asInt64(d["total_size"])
			if totalSize <= 0 {
				totalSize = int64(p.metaSize)
			}
			dataSlice := body[consumed:]
			p.session.onMetadataPiece(int(piece), int(totalSize), dataSlice)
		}

	case extIDPEX:
		if !p.session.cfg.EnablePEX || p.session.isPrivate() {
			return nil
		}
		val, err := Decode(body)
		if err != nil {
			return nil
		}
		d := asDict(val)
		if d == nil {
			return nil
		}
		var discovered []PeerAddr
		if added := asString(d["added"]); len(added) >= 6 {
			discovered = append(discovered, parseCompactPeers4([]byte(added))...)
		}
		if added6 := asString(d["added6"]); len(added6) >= 18 {
			discovered = append(discovered, parseCompactPeers6([]byte(added6))...)
		}
		if len(discovered) > 0 {
			p.session.addPeers(discovered)
		}
	}
	return nil
}

func (p *peerConn) requestMetadataPieces() {
	if p.remoteUTMeta == 0 || p.metaSize <= 0 || p.metaSize > 16*1024*1024 {
		return
	}
	numPieces := (p.metaSize + metadataPieceSize - 1) / metadataPieceSize
	for i := 0; i < numPieces; i++ {
		req, err := Encode(map[string]any{
			"msg_type": int64(0),
			"piece":    int64(i),
		})
		if err == nil {
			_ = p.writeExtended(p.remoteUTMeta, req)
		}
	}
}

func (p *peerConn) maybeInterestedAndRequest() error {
	st := p.session.getStorage()
	if st == nil || st.IsComplete() {
		return nil
	}
	p.mu.Lock()
	interested := p.seeder.Load()
	if !interested {
		for i := 0; i < p.hasLen; i++ {
			if p.hasBitLocked(i) && st.WantPiece(i) {
				interested = true
				break
			}
		}
	}
	sendInt := interested && !p.amInterested
	if sendInt {
		p.amInterested = true
	}
	p.mu.Unlock()

	if sendInt {
		if err := p.writeSimple(msgInterested); err != nil {
			return err
		}
	}
	return p.fillPipeline()
}

func (p *peerConn) fillPipeline() error {
	sched := p.session.getScheduler()
	if sched == nil {
		return nil
	}
	p.mu.Lock()
	if p.peerChoking || p.closed {
		p.mu.Unlock()
		return nil
	}
	need := p.maxInFlight - p.inFlight
	if need <= 0 {
		p.mu.Unlock()
		return nil
	}
	// Refill in batches once pipeline drops below 75% to minimize lock contention and flush syscalls.
	if p.inFlight > 0 && need < max(8, p.maxInFlight/4) && p.inFlight >= 16 {
		p.mu.Unlock()
		return nil
	}
	hasAll := p.seeder.Load()
	var bfBits []uint64
	if !hasAll {
		if cap(p.bfSnap) < len(p.has) {
			p.bfSnap = make([]uint64, len(p.has))
		} else {
			p.bfSnap = p.bfSnap[:len(p.has)]
		}
		copy(p.bfSnap, p.has)
		bfBits = p.bfSnap
	}
	p.mu.Unlock()

	reqs := sched.nextBlocksBitset(p.key, hasAll, bfBits, need, p.reqScratch[:0])
	p.reqScratch = reqs
	if len(reqs) == 0 {
		return nil
	}
	p.mu.Lock()
	p.inFlight += len(reqs)
	p.mu.Unlock()

	if err := p.sendRequestsBatch(reqs); err != nil {
		// Release blocks on send failure.
		for _, r := range reqs {
			sched.ReleaseBlock(p.key, r.Index, r.Begin)
		}
		return err
	}
	return nil
}

func (p *peerConn) applyPendingBitfield() {
	st := p.session.getStorage()
	if st == nil {
		return
	}
	numPieces := st.meta.NumPieces()
	p.mu.Lock()
	var bfCopy []uint64
	isSeed := false
	hasUpdate := false
	if p.pendingHaveAll {
		p.has = nil
		p.hasLen = numPieces
		p.hasCount = numPieces
		p.seeder.Store(true)
		p.pendingHaveAll = false
		isSeed = true
		hasUpdate = true
	} else if len(p.pendingBF) > 0 {
		p.has = make([]uint64, (numPieces+63)/64)
		p.hasLen = numPieces
		p.hasCount = 0
		for i := 0; i < numPieces; i++ {
			byteIdx := i / 8
			if byteIdx < len(p.pendingBF) && p.pendingBF[byteIdx]&(1<<(7-uint(i%8))) != 0 {
				p.has[i>>6] |= 1 << uint(i&63)
				p.hasCount++
			}
		}
		if p.hasCount >= numPieces {
			p.seeder.Store(true)
			isSeed = true
		} else {
			bfCopy = append([]uint64(nil), p.has...)
		}
		p.pendingBF = nil
		hasUpdate = true
	}
	if len(p.pendingHaves) > 0 {
		if !p.seeder.Load() {
			p.ensureBitfieldLen(numPieces)
			for _, idx := range p.pendingHaves {
				if idx >= 0 && idx < numPieces && p.setBitLocked(idx) {
					p.hasCount++
				}
			}
			if p.hasCount >= numPieces {
				p.seeder.Store(true)
				isSeed = true
				bfCopy = nil
			} else {
				bfCopy = append([]uint64(nil), p.has...)
			}
			hasUpdate = true
		}
		p.pendingHaves = nil
	}
	p.mu.Unlock()
	if hasUpdate {
		if sched := p.session.getScheduler(); sched != nil {
			sched.addPeerBitset(isSeed, bfCopy)
		}
	}
}

// String returns a human-readable peer label.
func (p *peerConn) String() string {
	return fmt.Sprintf("%s:%d", p.ip, p.port)
}
