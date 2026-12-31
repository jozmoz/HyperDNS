package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	mdns "github.com/miekg/dns"

	"jozmozdns/internal/core/cache"
	"jozmozdns/internal/core/dns"
	"jozmozdns/internal/core/matcher"
	"jozmozdns/internal/core/proxy"
	"jozmozdns/internal/core/upstream"
	"jozmozdns/internal/crypto"
	"jozmozdns/internal/database"
	"jozmozdns/internal/game"
	"jozmozdns/internal/service"
	internalWeb "jozmozdns/internal/web"
	webAssets "jozmozdns/web"
)

// generateTestCAAndLeaf creates a real temporary test CA certificate and a
// CA-signed leaf certificate for domain. Both LoadOrGenerateTLSConfig and
// web.ValidatePanelCertificate require a non-self-signed certificate when a
// panel domain is configured; using a real test CA exercises the exact
// production TLS verification code paths without touching the internet.
func generateTestCAAndLeaf(t *testing.T, dir, domain string) (certPath, keyPath string, rootPool *x509.CertPool) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ca key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "HyperDNS Test Root CA", Organization: []string{"HyperDNS Test CA"}},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("ca cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse ca: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: domain, Organization: []string{"HyperDNS E2E"}},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(48 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{domain},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("leaf cert: %v", err)
	}

	certPath = filepath.Join(dir, domain+".crt")
	keyPath = filepath.Join(dir, domain+".key")
	certBuf := &bytes.Buffer{}
	_ = pem.Encode(certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	_ = pem.Encode(certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	if err := os.WriteFile(certPath, certBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	rootPool = x509.NewCertPool()
	rootPool.AddCert(caCert)
	return certPath, keyPath, rootPool
}

func reserveFreeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve tcp port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func reserveFreeUDPTCPPort(t *testing.T) int {
	t.Helper()
	for range 30 {
		pc, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		port := pc.LocalAddr().(*net.UDPAddr).Port
		ln, tcpErr := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		_ = pc.Close()
		if tcpErr == nil {
			_ = ln.Close()
			return port
		}
	}
	t.Fatal("could not reserve paired UDP+TCP port")
	return 0
}

// TestAWSNAT_FullStackUpgradeAndRestart proves end-to-end that:
//  1. A server behind AWS NAT (PublicIP 203.0.113.50 not on any local NIC),
//     even when upgrading from a legacy DB that persisted BindHost=203.0.113.50
//     or receiving a legacy -bind 203.0.113.50 flag, automatically selects a
//     valid local bind address ("0.0.0.0") while advertising PublicIP 203.0.113.50.
//  2. DNS (UDP+TCP), DoT (TLS), DoH (HTTPS), SNI Proxy, and the HTTPS Web
//     Dashboard all start cleanly with verified CA-signed TLS certificates.
//  3. Verified FACEIT domains resolve to the advertised PublicIP 203.0.113.50
//     across UDP DNS, TCP DNS, DoT, and DoH.
//  4. Existing settings (admin path, hashed password, API key, TLS domain,
//     whitelisted client, custom rules) survive an upgrade/restart cycle and
//     continue serving identically after restart.
func TestAWSNAT_FullStackUpgradeAndRestart(t *testing.T) {
	const (
		awsPublicIP = "203.0.113.50" // RFC 5737 TEST-NET-3, never on a local NIC
		panelDomain = "dns.nat-test.example"
		adminPass   = "Str0ng-AWS-NAT-Test-Pass!"
		customHost  = "custom-survivor.example"
	)

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "data.db")
	keyPath := filepath.Join(dir, "master.key")
	certPath, privPath, rootPool := generateTestCAAndLeaf(t, dir, panelDomain)

	dnsPort := reserveFreeUDPTCPPort(t)
	dotPort := reserveFreeTCPPort(t)
	dohPort := reserveFreeTCPPort(t)
	webPort := reserveFreeTCPPort(t)
	httpProxyPort := reserveFreeTCPPort(t)
	httpsProxyPort := reserveFreeTCPPort(t)

	// 1. Seed a "pre-upgrade" database reproducing the exact legacy AWS NAT bug:
	//    PublicIP and BindHost were both persisted to the non-local Elastic IP.
	cipher, err := crypto.LoadOrGenerateMasterKey(keyPath)
	if err != nil {
		t.Fatalf("LoadOrGenerateMasterKey: %v", err)
	}
	seedDB, err := database.Create(dbPath, cipher)
	if err != nil {
		t.Fatalf("Create seed DB: %v", err)
	}
	hashedPass, err := crypto.HashPassword(adminPass)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	seedAdminPath := "0123456789abcdef"
	seedAPIKey := "hdns_live_aws_nat_test_key_0001"
	if err := seedDB.SetSetting("server", &database.ServerSettings{
		PublicIP:      awsPublicIP,
		BindHost:      awsPublicIP, // Broken pre-fix state!
		WebPort:       webPort,
		AdminUsername: "admin",
		AdminPassword: hashedPass,
		AdminPath:     seedAdminPath,
		APIKey:        seedAPIKey,
		APIBind:       "127.0.0.1",
	}); err != nil {
		t.Fatalf("seed server setting: %v", err)
	}
	if err := seedDB.SetSetting("dns", &database.DNSSettings{
		Enabled:       true,
		Port:          dnsPort,
		DoTPort:       dotPort,
		DoHPort:       dohPort,
		Upstreams:     []string{"127.0.0.1:1"}, // unreachable upstream proves proxied domains answer locally
		CacheSize:     1000,
		CacheMinTTL:   60,
		CacheMaxTTL:   3600,
		QueryTimeout:  500 * time.Millisecond,
		FastestRacing: false,
	}); err != nil {
		t.Fatalf("seed dns setting: %v", err)
	}
	if err := seedDB.SetSetting("sniproxy", &database.SNIProxySettings{
		Enabled:         true,
		HTTPPort:        httpProxyPort,
		HTTPSPort:       httpsProxyPort,
		GameChatTLSPort: 0, GameChatXMPPPort: 0, RiotRTMPort: 0, RiotPatcherPort: 0,
		Timeout: 10 * time.Second,
	}); err != nil {
		t.Fatalf("seed sniproxy setting: %v", err)
	}
	if err := seedDB.SetSetting("tls", &database.TLSSettings{
		Domain:     panelDomain,
		CertPath:   certPath,
		KeyPath:    privPath,
		PanelHTTPS: true,
	}); err != nil {
		t.Fatalf("seed tls setting: %v", err)
	}
	if err := seedDB.SetSetting("allow_all", false); err != nil {
		t.Fatalf("seed allow_all: %v", err)
	}
	if err := seedDB.SaveClient(database.Client{
		ID:         "client-aws-nat-1",
		UUID:       database.GenerateUUID(),
		Name:       "NAT Test Subscriber",
		Token:      "tok-aws-nat-test-0001",
		AllowedIPs: []string{"127.0.0.1", "::1"},
		Enabled:    true,
		CreatedAt:  time.Now(),
		ExpiresAt:  time.Now().Add(24 * time.Hour),
	}); err != nil {
		t.Fatalf("seed client: %v", err)
	}
	if err := seedDB.SavePolicy(database.Policy{
		Key:           "custom_proxied",
		Category:      "custom",
		CustomDomains: []string{customHost},
		Enabled:       true,
	}); err != nil {
		t.Fatalf("seed custom policy: %v", err)
	}
	if err := seedDB.Close(); err != nil {
		t.Fatalf("close seed DB: %v", err)
	}

	// Helper to boot the full daemon stack (Boot #1 simulates upgrade from
	// broken legacy DB + bad -bind flag; Boot #2 simulates normal restart).
	bootAndVerify := func(t *testing.T, phase string, explicitBindFlag string) {
		t.Helper()

		ciph, err := crypto.LoadOrGenerateMasterKey(keyPath)
		if err != nil {
			t.Fatalf("%s: load key: %v", phase, err)
		}
		db, err := database.OpenExisting(dbPath, ciph)
		if err != nil {
			t.Fatalf("%s: OpenExisting: %v", phase, err)
		}
		defer db.Close()

		serverSettings := &database.ServerSettings{}
		dnsSettings := &database.DNSSettings{}
		sniSettings := &database.SNIProxySettings{}
		tlsSettings := &database.TLSSettings{}
		var allowAll bool
		if err := db.GetSetting("server", serverSettings); err != nil {
			t.Fatalf("%s: get server: %v", phase, err)
		}
		if err := db.GetSetting("dns", dnsSettings); err != nil {
			t.Fatalf("%s: get dns: %v", phase, err)
		}
		if err := db.GetSetting("sniproxy", sniSettings); err != nil {
			t.Fatalf("%s: get sniproxy: %v", phase, err)
		}
		if err := db.GetSetting("tls", tlsSettings); err != nil {
			t.Fatalf("%s: get tls: %v", phase, err)
		}
		_ = db.GetSetting("allow_all", &allowAll)

		// Apply our real bind resolution against real OS network interfaces.
		localIPs, err := localInterfaceIPs()
		if err != nil {
			t.Fatalf("%s: localInterfaceIPs: %v", phase, err)
		}
		resolvedBind, changed, warn := resolveBindHost(explicitBindFlag, serverSettings.BindHost, serverSettings.PublicIP, func(ip string) bool {
			return localIPs[ip]
		})
		if resolvedBind != "0.0.0.0" {
			t.Fatalf("%s: resolvedBind = %q, want 0.0.0.0 (warn=%q)", phase, resolvedBind, warn)
		}
		if serverSettings.PublicIP != awsPublicIP {
			t.Fatalf("%s: PublicIP = %q, want %q", phase, serverSettings.PublicIP, awsPublicIP)
		}
		if changed {
			serverSettings.BindHost = resolvedBind
			if err := db.SetSetting("server", serverSettings); err != nil {
				t.Fatalf("%s: persist repaired BindHost: %v", phase, err)
			}
		}

		// Verify existing configuration survived intact.
		if serverSettings.AdminPath != seedAdminPath {
			t.Fatalf("%s: AdminPath = %q, want %q", phase, serverSettings.AdminPath, seedAdminPath)
		}
		if serverSettings.APIKey != seedAPIKey {
			t.Fatalf("%s: APIKey = %q, want %q", phase, serverSettings.APIKey, seedAPIKey)
		}
		if !crypto.VerifyPassword(serverSettings.AdminPassword, adminPass) {
			t.Fatalf("%s: persisted admin password no longer verifies", phase)
		}

		c := cache.NewCache(dnsSettings.CacheSize, dnsSettings.CacheMinTTL, dnsSettings.CacheMaxTTL)
		defer c.Close()
		m := matcher.NewMatcher()
		loadPersistedRules(db, m)
		u := upstream.NewUpstreamPool(dnsSettings.Upstreams, dnsSettings.QueryTimeout, dnsSettings.FastestRacing, "")
		clientSvc := service.NewClientService(db, allowAll)
		sniSrv := proxy.NewServer(*sniSettings, serverSettings.BindHost, tlsSettings.Domain, clientSvc)
		statsSvc := service.NewStatsService(db, sniSrv.GetStats, c.GetStats)
		defer statsSvc.Close()
		dnsHandler := dns.NewHandler(clientSvc, c, m, u, statsSvc, serverSettings.PublicIP)
		dohHandler := dns.NewDoHHandler(dnsHandler)
		sessions := service.NewSessionManager(time.Hour)
		webSrv := internalWeb.NewWebServer(db, clientSvc, statsSvc, c, m, u, dohHandler, serverSettings, tlsSettings, dnsSettings, sessions, webAssets.StaticFS)
		hgi, err := game.NewEngine(db, m)
		if err != nil {
			t.Fatalf("%s: game.NewEngine: %v", phase, err)
		}
		defer hgi.Close()

		// Start SNI proxy
		if err := sniSrv.Start(); err != nil {
			t.Fatalf("%s: SNI proxy Start failed: %v", phase, err)
		}
		defer sniSrv.Stop()

		// Load TLS config (strict non-self-signed domain verification)
		tlsCfg, err := service.LoadOrGenerateTLSConfig(tlsSettings)
		if err != nil {
			t.Fatalf("%s: LoadOrGenerateTLSConfig failed: %v", phase, err)
		}

		// Start DNS (UDP + TCP + DoT + DoH)
		dnsSrv := dns.NewServer(dnsHandler, tlsCfg, webSrv.BuildDoHHandler(), serverSettings.BindHost, dnsSettings.Port, dnsSettings.DoTPort, dnsSettings.DoHPort)
		if err := dnsSrv.Start(); err != nil {
			t.Fatalf("%s: DNS server Start failed: %v", phase, err)
		}
		defer dnsSrv.Stop()

		// Start HTTPS Web Dashboard
		if err := webSrv.Start(); err != nil {
			t.Fatalf("%s: Web dashboard Start failed: %v", phase, err)
		}
		defer webSrv.Stop()

		// Give listener goroutines a moment to enter Accept loops.
		time.Sleep(80 * time.Millisecond)

		assertARecord := func(proto, qname string, resp *mdns.Msg) {
			t.Helper()
			if resp == nil || resp.Rcode != mdns.RcodeSuccess {
				t.Fatalf("%s [%s %s]: bad response: %v", phase, proto, qname, resp)
			}
			for _, ans := range resp.Answer {
				if a, ok := ans.(*mdns.A); ok && a.A.String() == awsPublicIP {
					return
				}
			}
			t.Fatalf("%s [%s %s]: expected A %s, got %v", phase, proto, qname, awsPublicIP, resp.Answer)
		}

		// 1. Live UDP DNS check (FACEIT AC WSS + persisted custom rule)
		udpClient := &mdns.Client{Net: "udp", Timeout: 2 * time.Second}
		for _, q := range []string{"ac-client-ws.faceit.com.", customHost + "."} {
			req := new(mdns.Msg)
			req.SetQuestion(q, mdns.TypeA)
			resp, _, err := udpClient.Exchange(req, net.JoinHostPort("127.0.0.1", strconv.Itoa(dnsPort)))
			if err != nil {
				t.Fatalf("%s: UDP DNS exchange(%s): %v", phase, q, err)
			}
			assertARecord("UDP", q, resp)
		}

		// 2. Live TCP DNS check (FACEIT CDN)
		tcpClient := &mdns.Client{Net: "tcp", Timeout: 2 * time.Second}
		tcpReq := new(mdns.Msg)
		tcpReq.SetQuestion("assets.faceit-cdn.net.", mdns.TypeA)
		tcpResp, _, err := tcpClient.Exchange(tcpReq, net.JoinHostPort("127.0.0.1", strconv.Itoa(dnsPort)))
		if err != nil {
			t.Fatalf("%s: TCP DNS exchange: %v", phase, err)
		}
		assertARecord("TCP", "assets.faceit-cdn.net.", tcpResp)

		// 3. Live DoT check (strict TLS verification against test Root CA + ALPN "dot")
		dotClient := &mdns.Client{
			Net:     "tcp-tls",
			Timeout: 2 * time.Second,
			TLSConfig: &tls.Config{
				RootCAs:    rootPool,
				ServerName: panelDomain,
				NextProtos: []string{"dot"},
				MinVersion: tls.VersionTLS12,
			},
		}
		dotReq := new(mdns.Msg)
		dotReq.SetQuestion("api.faceit.com.", mdns.TypeA)
		dotResp, _, err := dotClient.Exchange(dotReq, net.JoinHostPort("127.0.0.1", strconv.Itoa(dotPort)))
		if err != nil {
			t.Fatalf("%s: DoT exchange: %v", phase, err)
		}
		assertARecord("DoT", "api.faceit.com.", dotResp)

		// 4. Live DoH check (strict TLS verification against test Root CA)
		dohQuery := new(mdns.Msg)
		dohQuery.SetQuestion("faceitstatus.com.", mdns.TypeA)
		wireQ, err := dohQuery.Pack()
		if err != nil {
			t.Fatalf("%s: pack doh query: %v", phase, err)
		}
		dohClient := &http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs:    rootPool,
					ServerName: panelDomain,
					MinVersion: tls.VersionTLS12,
				},
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", strconv.Itoa(dohPort)))
				},
			},
		}
		dohHTTPReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("https://%s:%d/dns-query", panelDomain, dohPort), bytes.NewReader(wireQ))
		dohHTTPReq.Header.Set("Content-Type", "application/dns-message")
		dohHTTPReq.Header.Set("Accept", "application/dns-message")
		dohHTTPResp, err := dohClient.Do(dohHTTPReq)
		if err != nil {
			t.Fatalf("%s: DoH POST: %v", phase, err)
		}
		dohBody, _ := io.ReadAll(dohHTTPResp.Body)
		_ = dohHTTPResp.Body.Close()
		if dohHTTPResp.StatusCode != http.StatusOK {
			t.Fatalf("%s: DoH HTTP status = %d, body = %q", phase, dohHTTPResp.StatusCode, string(dohBody))
		}
		dohAns := new(mdns.Msg)
		if err := dohAns.Unpack(dohBody); err != nil {
			t.Fatalf("%s: unpack DoH response: %v", phase, err)
		}
		assertARecord("DoH", "faceitstatus.com.", dohAns)

		// 5. Live HTTPS Web Dashboard check (strict TLS verification)
		dashClient := &http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs:    rootPool,
					ServerName: panelDomain,
					MinVersion: tls.VersionTLS12,
				},
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", strconv.Itoa(webPort)))
				},
			},
		}
		loginURL := fmt.Sprintf("https://%s:%d/%s/login", panelDomain, webPort, seedAdminPath)
		dashResp, err := dashClient.Get(loginURL)
		if err != nil {
			t.Fatalf("%s: HTTPS Dashboard GET %s: %v", phase, loginURL, err)
		}
		_, _ = io.ReadAll(dashResp.Body)
		_ = dashResp.Body.Close()
		if dashResp.StatusCode != http.StatusOK {
			t.Fatalf("%s: HTTPS Dashboard GET %s status = %d, want 200", phase, loginURL, dashResp.StatusCode)
		}

		// Authenticate to dashboard and confirm live /api/config reflects NAT separation
		loginPayload, _ := json.Marshal(map[string]string{"username": "admin", "password": adminPass})
		authResp, err := dashClient.Post(
			fmt.Sprintf("https://%s:%d/%s/api/auth/login", panelDomain, webPort, seedAdminPath),
			"application/json",
			bytes.NewReader(loginPayload),
		)
		if err != nil {
			t.Fatalf("%s: Dashboard login: %v", phase, err)
		}
		var loginJSON struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(authResp.Body).Decode(&loginJSON); err != nil {
			t.Fatalf("%s: decode login response: %v", phase, err)
		}
		_ = authResp.Body.Close()
		if authResp.StatusCode != http.StatusOK || loginJSON.Token == "" {
			t.Fatalf("%s: Dashboard login status = %d token = %q", phase, authResp.StatusCode, loginJSON.Token)
		}

		cfgReq, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("https://%s:%d/%s/api/config", panelDomain, webPort, seedAdminPath), nil)
		cfgReq.Header.Set("Authorization", "Bearer "+loginJSON.Token)
		cfgResp, err := dashClient.Do(cfgReq)
		if err != nil {
			t.Fatalf("%s: GET /api/config: %v", phase, err)
		}
		if cfgResp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(cfgResp.Body)
			_ = cfgResp.Body.Close()
			t.Fatalf("%s: GET /api/config status = %d body = %q", phase, cfgResp.StatusCode, string(body))
		}
		var cfgJSON struct {
			Server struct {
				PublicIP string `json:"public_ip"`
				BindHost string `json:"bind_host"`
			} `json:"server"`
		}
		if err := json.NewDecoder(cfgResp.Body).Decode(&cfgJSON); err != nil {
			t.Fatalf("%s: decode /api/config: %v", phase, err)
		}
		_ = cfgResp.Body.Close()
		if cfgJSON.Server.PublicIP != awsPublicIP || cfgJSON.Server.BindHost != "0.0.0.0" {
			t.Fatalf("%s: /api/config server = %+v, want PublicIP=%s BindHost=0.0.0.0", phase, cfgJSON.Server, awsPublicIP)
		}
	}

	// Phase 1: Upgrade boot from broken legacy DB + legacy -bind <public-ip> flag.
	bootAndVerify(t, "upgrade-from-broken-aws-nat", awsPublicIP)

	// Phase 2: Full clean restart after persistence; no explicit -bind flag.
	bootAndVerify(t, "restart-after-repair", "")
}
