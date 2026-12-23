package compat

import (
	"testing"
	"time"
)

func TestAuditNoDummyFlagsAllWired(t *testing.T) {
	args := []string{
		"--no-conf=true",
		// BitTorrent flags
		"--bt-tracker=http://t1.example/announce,udp://t2.example:6969",
		"--bt-exclude-tracker=http://bad.example/announce",
		"--bt-prioritize-piece=head=1M,tail=512K",
		"--bt-metadata-only=true",
		"--bt-save-metadata=true",
		"--bt-load-saved-metadata=true",
		"--bt-remove-unselected-file=true",
		"--bt-stop-timeout=45",
		"--bt-detach-seed-only=true",
		"--bt-hash-check-seed=false",
		"--bt-seed-unverified=true",
		"--bt-max-open-files=250",
		"--bt-request-peer-speed-limit=500K",
		"--bt-external-ip=203.0.113.10",
		"--bt-lpd-interface=eth0",
		"--bt-enable-hook-after-hash-check=false",
		"--bt-force-encryption=true",
		"--bt-require-crypto=true",
		"--bt-min-crypto-level=arc4",
		"--enable-dht6=true",
		"--dht-entry-point=router.bittorrent.com:6881",
		"--dht-entry-point6=dht.transmissionbt.com:6881",
		"--dht-file-path=/tmp/dht.dat",
		"--dht-file-path6=/tmp/dht6.dat",
		"--dht-listen-port=6900-6910",
		"--dht-listen-addr6=::1",
		"--dht-message-timeout=15",
		"--peer-id-prefix=-UT3550-",
		"--peer-agent=uTorrent/3.5.5",
		"--hash-check-only=true",
		"--pause-metadata=true",
		"--index-out=1=custom/renamed.bin",
		"--follow-torrent=false",
		"--on-bt-download-complete=/bin/true",
		// Metalink flags
		"--follow-metalink=mem",
		"--metalink-base-uri=https://mirror.example/base/",
		"--metalink-preferred-protocol=https",
		"--metalink-location=us,de",
		"--metalink-language=en-US",
		"--metalink-os=linux",
		"--metalink-version=2.0",
		"--metalink-enable-unique-protocol=false",
		// HTTP / Engine / Transport flags
		"--always-resume=false",
		"--max-resume-failure-tries=4",
		"--force-save=true",
		"--save-not-found=false",
		"--auto-save-interval=15",
		"--disk-cache=32M",
		"--piece-length=2M",
		"--allow-piece-length-change=true",
		"--stream-piece-selector=inorder",
		"--enable-http-pipelining=true",
		"--reuse-uri=false",
		"--http-auth-challenge=true",
		"--http-want-digest=false",
		"--content-disposition-default-utf8=true",
		"--realtime-chunk-checksum=false",
		"--ftp-pasv=false",
		"--ftp-type=ascii",
		"--ftp-reuse-connection=false",
		"--ftp-proxy=http://ftpproxy:8080",
		"--ftp-proxy-user=fuser",
		"--ftp-proxy-passwd=fpass",
		"--ssh-host-key-md=sha-256=deadbeef",
		"--max-download-result=42",
		"--keep-unfinished-download-result=false",
		"--async-dns=false",
		"--async-dns-server=1.1.1.1",
		"--enable-async-dns6=true",
		"--enable-mmap=true",
		"--max-mmap-limit=64M",
		"--multiple-interface=eth0,eth1",
		"--proxy-method=tunnel",
		"--dscp=46",
		"--server-stat-if=/tmp/stat.in",
		"--server-stat-of=/tmp/stat.out",
		"--server-stat-timeout=3600",
		"--rpc-save-upload-metadata=false",
		// CLI display & process flags
		"-S",
		"-D",
		"--enable-color=false",
		"--truncate-console-readout=false",
		"--download-result=full",
		"--deferred-input=true",
		"--rlimit-nofile=4096",
		"https://example.com/file.bin",
	}

	p, err := ParseArgs(args)
	if err != nil {
		t.Fatalf("ParseArgs failed: %v", err)
	}
	c := p.Config

	// BitTorrent checks
	if len(c.BTTracker) != 2 || c.BTTracker[0] != "http://t1.example/announce" {
		t.Errorf("BTTracker = %v", c.BTTracker)
	}
	if len(c.BTExcludeTracker) != 1 || c.BTExcludeTracker[0] != "http://bad.example/announce" {
		t.Errorf("BTExcludeTracker = %v", c.BTExcludeTracker)
	}
	if c.BTPrioritizePiece != "head=1M,tail=512K" {
		t.Errorf("BTPrioritizePiece = %q", c.BTPrioritizePiece)
	}
	if !c.BTMetadataOnly || !c.BTSaveMetadata || !c.BTLoadSavedMetadata || !c.BTRemoveUnselectedFile {
		t.Errorf("BT metadata/unselected bools not set")
	}
	if c.BTStopTimeout != 45*time.Second || !c.BTDetachSeedOnly || c.BTHashCheckSeed || !c.BTSeedUnverified {
		t.Errorf("BT lifecycle flags mismatch")
	}
	if c.BTMaxOpenFiles != 250 || c.BTRequestPeerSpeedLimit != 500*1024 || c.BTExternalIP != "203.0.113.10" || c.BTLPDInterface != "eth0" {
		t.Errorf("BT network/file flags mismatch")
	}
	if c.BTEnableHookAfterHashCheck || !c.BTForceEncryption || !c.BTRequireCrypto || c.BTMinCryptoLevel != "arc4" {
		t.Errorf("BT crypto/hook flags mismatch")
	}
	if !c.EnableDHT6 || c.DHTEntryPoint != "router.bittorrent.com:6881" || c.DHTEntryPoint6 != "dht.transmissionbt.com:6881" ||
		c.DHTFilePath != "/tmp/dht.dat" || c.DHTFilePath6 != "/tmp/dht6.dat" || c.DHTListenPort != "6900-6910" ||
		c.DHTListenAddr6 != "::1" || c.DHTMessageTimeout != 15*time.Second {
		t.Errorf("DHT flags mismatch")
	}
	if c.PeerIDPrefix != "-UT3550-" || c.PeerAgent != "uTorrent/3.5.5" || !c.HashCheckOnly || !c.PauseMetadata || c.FollowTorrent {
		t.Errorf("Peer/HashCheck/FollowTorrent flags mismatch")
	}
	if p.Hooks.OnBTComplete != "/bin/true" {
		t.Errorf("OnBTComplete = %q", p.Hooks.OnBTComplete)
	}
	if len(p.Requests) != 1 || p.Requests[0].IndexOut[1] != "custom/renamed.bin" {
		t.Errorf("IndexOut = %v", p.Requests[0].IndexOut)
	}

	// Metalink checks
	if c.FollowMetalink != "mem" || c.MetalinkBaseURI != "https://mirror.example/base/" ||
		c.MetalinkPreferredProtocol != "https" || c.MetalinkLocation != "us,de" ||
		c.MetalinkLanguage != "en-US" || c.MetalinkOS != "linux" || c.MetalinkVersion != "2.0" ||
		c.MetalinkEnableUniqueProtocol {
		t.Errorf("Metalink flags mismatch")
	}

	// HTTP / Engine / Transport checks
	if c.AlwaysResume || c.MaxResumeFailureTries != 4 || !c.ForceSave || c.SaveNotFound ||
		c.AutoSaveInterval != 15*time.Second || c.DiskCache != 32<<20 || c.PieceLength != 2<<20 ||
		!c.AllowPieceLengthChange || c.StreamPieceSelector != "inorder" || !c.EnableHTTPPipelining ||
		c.ReuseURI || !c.HTTPAuthChallenge || c.HTTPWantDigest || !c.ContentDispUTF8 ||
		c.RealtimeChunkChecksum {
		t.Errorf("HTTP/Engine flags mismatch")
	}
	if c.FTPPasv || c.FTPType != "ascii" || c.FTPReuseConnection ||
		c.FTPProxy != "http://ftpproxy:8080" || c.FTPProxyUser != "fuser" || c.FTPProxyPasswd != "fpass" ||
		c.SSHHostKeyMD != "sha-256=deadbeef" {
		t.Errorf("FTP/SSH flags mismatch")
	}
	if c.MaxDownloadResult != 42 || c.KeepUnfinishedDownloadResult || c.AsyncDNS ||
		c.AsyncDNSServer != "1.1.1.1" || !c.EnableAsyncDNS6 || !c.EnableMmap ||
		c.MaxMmapLimit != 64<<20 || c.MultipleInterface != "eth0,eth1" || c.ProxyMethod != "tunnel" ||
		c.DSCP != 46 || c.ServerStatIf != "/tmp/stat.in" || c.ServerStatOf != "/tmp/stat.out" ||
		c.ServerStatTimeout != 3600*time.Second || c.RPCSaveUploadMetadata {
		t.Errorf("Transport/Manager/RPC flags mismatch")
	}

	// CLI flags
	if !p.ShowFiles || !p.Daemon || p.EnableColor || p.TruncateConsoleReadout ||
		p.DownloadResult != "full" || !p.DeferredInput || p.RLimitNoFile != 4096 {
		t.Errorf("CLI flags mismatch")
	}
}
