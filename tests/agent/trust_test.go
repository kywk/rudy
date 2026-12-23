// RU-10：名片摘要、簽章、介面選擇、越界網址與必要擴充（A09）。
package agent_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acrypto"

	"github.com/kywk/rudy"
)

func digestOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ---- 合成金鑰 ----

type keys struct {
	ec, other *ecdsa.PrivateKey
	ed        ed25519.PrivateKey
	rsa       *rsa.PrivateKey
}

var testKeys = sync.OnceValue(func() keys {
	var k keys
	var err error
	if k.ec, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		panic(err)
	}
	if k.other, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		panic(err)
	}
	if _, k.ed, err = ed25519.GenerateKey(rand.Reader); err != nil {
		panic(err)
	}
	if k.rsa, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		panic(err)
	}
	return k
})

func publicPEM(t *testing.T, signers ...crypto.Signer) string {
	t.Helper()
	var out []byte
	for _, s := range signers {
		der, err := x509.MarshalPKIXPublicKey(s.Public())
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})...)
	}
	return string(out)
}

func signature(t *testing.T, key crypto.Signer, kid, jku string, raw []byte) a2a.AgentCardSignature {
	t.Helper()
	signer, err := a2acrypto.NewSigner(a2acrypto.SignerConfig{PrivateKey: key, KeyID: kid, JWKSURL: jku})
	if err != nil {
		t.Fatal(err)
	}
	s, err := signer.Sign(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return *s
}

// signed 以各把金鑰簽署 doc，回傳附上 signatures 的名片位元組。
func signed(t *testing.T, doc map[string]any, signers ...crypto.Signer) []byte {
	t.Helper()
	raw := marshal(doc)
	var sigs []a2a.AgentCardSignature
	for i, k := range signers {
		sigs = append(sigs, signature(t, k, "synthetic-kid-"+string(rune('a'+i)), "", raw))
	}
	return withSignatures(doc, sigs...)
}

func withSignatures(doc map[string]any, sigs ...a2a.AgentCardSignature) []byte {
	doc["signatures"] = sigs
	defer delete(doc, "signatures")
	return marshal(doc)
}

func signedSource(t *testing.T, f *fake, publicKeys string) rudy.Source {
	t.Helper()
	source := f.source()
	source.CardTrust.SigningKeyRef = cardKeyRef
	creds(source).set(cardKeyRef, publicKeys)
	return source
}

// acceptCard 要求名片通過並回報指定的核對結果，且能送件一次。
func acceptCard(t *testing.T, f *fake, source rudy.Source, signedTrust, digestTrust bool) {
	t.Helper()
	client := newClient(t, source)
	ctx := testContext(t)
	card, err := client.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if card.Trust.Signed != signedTrust || card.Trust.Digest != digestTrust {
		t.Errorf("Trust = %+v，預期 Signed=%v Digest=%v", card.Trust, signedTrust, digestTrust)
	}
	res, err := client.Send(ctx, newRequest())
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	assertStatus(t, res.Status, rudy.StatusAccepted)
	if n := len(f.ops(opSend)); n != 1 {
		t.Errorf("送件 %d 次", n)
	}
}

// ---- 簽章 ----

func TestValidSignature(t *testing.T) {
	t.Parallel()
	k := testKeys()
	for name, key := range map[string]crypto.Signer{"ES256": k.ec, "EdDSA": k.ed, "RS256": k.rsa} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, httpJSON)
			f.setCard(signed(t, f.cardDoc(), key))
			acceptCard(t, f, signedSource(t, f, publicPEM(t, key)), true, false)
		})
	}
}

// 簽章採 RFC 8785 正規化，名片重新排版不影響結果。
func TestSignatureIgnoresFormatting(t *testing.T) {
	t.Parallel()
	f := newFake(t, jsonRPC)
	var doc any
	unmarshal(t, signed(t, f.cardDoc(), testKeys().ec), &doc)
	indented, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	f.setCard(indented)
	acceptCard(t, f, signedSource(t, f, publicPEM(t, testKeys().ec)), true, false)
}

func TestMultipleKeysAndSignatures(t *testing.T) {
	t.Parallel()
	k := testKeys()
	cases := map[string]struct {
		configured, signers []crypto.Signer
	}{
		"第二把金鑰驗過": {[]crypto.Signer{k.other, k.ec}, []crypto.Signer{k.ec}},
		"第二個簽章驗過": {[]crypto.Signer{k.ec}, []crypto.Signer{k.other, k.ec}},
		"混合演算法皆可": {[]crypto.Signer{k.other, k.ed, k.rsa}, []crypto.Signer{k.ec, k.rsa}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, httpJSON)
			f.setCard(signed(t, f.cardDoc(), c.signers...))
			acceptCard(t, f, signedSource(t, f, publicPEM(t, c.configured...)), true, false)
		})
	}
}

func TestSignatureFailures(t *testing.T) {
	t.Parallel()
	k := testKeys()
	cases := map[string]func(t *testing.T, f *fake) []byte{
		"沒有 signatures": func(t *testing.T, f *fake) []byte { return marshal(f.cardDoc()) },
		"空的 signatures": func(t *testing.T, f *fake) []byte { return withSignatures(f.cardDoc(), []a2a.AgentCardSignature{}...) },
		"錯誤金鑰":          func(t *testing.T, f *fake) []byte { return signed(t, f.cardDoc(), k.other) },
		"簽後改名稱": func(t *testing.T, f *fake) []byte {
			doc := f.cardDoc()
			sig := signature(t, k.ec, "kid", "", marshal(doc))
			doc["name"] = secretEcho
			return withSignatures(doc, sig)
		},
		"簽後新增欄位": func(t *testing.T, f *fake) []byte {
			doc := f.cardDoc()
			sig := signature(t, k.ec, "kid", "", marshal(doc))
			doc["capabilities"] = map[string]any{"streaming": true}
			return withSignatures(doc, sig)
		},
		"簽章位元翻轉": func(t *testing.T, f *fake) []byte {
			doc := f.cardDoc()
			sig := signature(t, k.ec, "kid", "", marshal(doc))
			b, err := base64.RawURLEncoding.DecodeString(sig.Signature)
			if err != nil {
				t.Fatal(err)
			}
			b[len(b)/2] ^= 1
			sig.Signature = base64.RawURLEncoding.EncodeToString(b)
			return withSignatures(doc, sig)
		},
		"alg none": func(t *testing.T, f *fake) []byte {
			protected := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","kid":"kid","typ":"JOSE"}`))
			return withSignatures(f.cardDoc(), a2a.AgentCardSignature{Protected: protected})
		},
		"簽章格式毀損": func(t *testing.T, f *fake) []byte {
			return withSignatures(f.cardDoc(), a2a.AgentCardSignature{Protected: "!!!", Signature: "!!!"})
		},
	}
	for name, card := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, httpJSON)
			f.setCard(card(t, f))
			discoverFails(t, f, signedSource(t, f, publicPEM(t, k.ec)), rudy.VerificationFailed)
		})
	}
}

// jku 指向的金鑰一律不採用，也不連線。
func TestJKUIsIgnored(t *testing.T) {
	t.Parallel()
	k := testKeys()
	point, err := k.other.PublicKey.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	xy := point.Bytes()[1:]
	encode := base64.RawURLEncoding.EncodeToString
	jwks := marshal(map[string]any{"keys": []any{map[string]any{
		"kty": "EC", "crv": "P-256", "kid": "kid", "alg": "ES256", "use": "sig",
		"x": encode(xy[:32]), "y": encode(xy[32:]),
	}}})
	serve := func(t *testing.T) *fake {
		trap := &fake{}
		trap.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/sentinel" {
				writeJSON(w, 200, jwks)
			}
		}))
		trap.server.Config.ConnState = func(_ net.Conn, s http.ConnState) { trap.count(nil, s) }
		trap.server.Start()
		t.Cleanup(trap.server.Close)
		return trap
	}
	run := func(t *testing.T, signer crypto.Signer, jku func(trap, f *fake) string, ok bool) {
		trap, f := serve(t), newFake(t, httpJSON)
		doc := f.cardDoc()
		sig := signature(t, signer, "kid", jku(trap, f), marshal(doc))
		f.setCard(withSignatures(doc, sig))
		source := signedSource(t, f, publicPEM(t, k.ec))
		source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, trap.server.URL+"/jwks.json")
		if ok {
			acceptCard(t, f, source, true, false)
		} else {
			discoverFails(t, f, source, rudy.VerificationFailed)
		}
		trap.assertNoConnections(t)
	}
	external := func(trap, _ *fake) string { return trap.server.URL + "/jwks.json" }
	t.Run("以 jku 金鑰簽署", func(t *testing.T) {
		t.Parallel()
		run(t, k.other, external, false)
	})
	t.Run("金鑰正確但附 jku", func(t *testing.T) {
		t.Parallel()
		run(t, k.ec, external, true)
	})
}

// 沒有指定簽章金鑰時不核對簽章，也不得宣稱已簽署。
func TestSignatureWithoutKeyRefIsNotTrusted(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	f.setCard(signed(t, f.cardDoc(), testKeys().other))
	source := needCard(f.source())
	creds(source).set(cardKeyRef, publicPEM(t, testKeys().ec))
	acceptCard(t, f, source, false, false)
}

func TestSigningKeyProblems(t *testing.T) {
	t.Parallel()
	private, err := x509.MarshalPKCS8PrivateKey(testKeys().ed)
	if err != nil {
		t.Fatal(err)
	}
	block := func(kind string, b []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: b}))
	}
	cases := map[string]struct {
		setup func(r *resolver)
		want  rudy.ErrorKind
	}{
		"解析器失敗":  {func(r *resolver) { r.revoke(cardKeyRef) }, rudy.AuthenticationFailed},
		"金鑰空白":   {func(r *resolver) { r.set(cardKeyRef, "") }, rudy.AuthenticationFailed},
		"不是 PEM": {func(r *resolver) { r.set(cardKeyRef, "synthetic-not-a-pem") }, rudy.InvalidConfig},
		"私鑰":     {func(r *resolver) { r.set(cardKeyRef, block("PRIVATE KEY", private)) }, rudy.InvalidConfig},
		"公鑰內容毀損": {func(r *resolver) { r.set(cardKeyRef, block("PUBLIC KEY", []byte("synthetic"))) }, rudy.InvalidConfig},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, httpJSON)
			f.setCard(signed(t, f.cardDoc(), testKeys().ed))
			source := signedSource(t, f, "")
			c.setup(creds(source))
			discoverFails(t, f, source, c.want)
		})
	}
}

// ---- 摘要 ----

func TestDigest(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	var doc any
	unmarshal(t, marshal(f.cardDoc()), &doc)
	indented, err := json.MarshalIndent(doc, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	raw := append([]byte("\r\n"), append(indented, '\n', ' ')...)

	cases := []struct {
		name   string
		digest string
		ok     bool
	}{
		{"原始位元組", digestOf(raw), true},
		{"重新序列化後的位元組", digestOf(marshal(doc)), false},
		{"去除空白後的位元組", digestOf([]byte(strings.TrimSpace(string(raw)))), false},
		{"全零", "sha256:" + strings.Repeat("0", 64), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, httpJSON)
			// 網址隨伺服器而異，改以固定的位元組提供，介面網址另行對齊。
			body := []byte(strings.ReplaceAll(string(raw), strings.TrimSuffix(firstURL(t, raw), basePath), f.server.URL))
			digest := c.digest
			if c.ok {
				digest = digestOf(body)
			}
			f.setCard(body)
			source := f.source()
			source.CardTrust.Digest = digest
			if c.ok {
				acceptCard(t, f, source, false, true)
			} else {
				discoverFails(t, f, source, rudy.VerificationFailed)
			}
		})
	}
}

func firstURL(t *testing.T, raw []byte) string {
	t.Helper()
	var card struct {
		SupportedInterfaces []struct {
			URL string `json:"url"`
		} `json:"supportedInterfaces"`
	}
	unmarshal(t, raw, &card)
	return card.SupportedInterfaces[0].URL
}

// 摘要與簽章同時指定時兩者都要通過。
func TestDigestAndSignature(t *testing.T) {
	t.Parallel()
	k := testKeys()
	cases := []struct {
		name            string
		signer          crypto.Signer
		digestOK, allOK bool
	}{
		{"兩者通過", k.ec, true, true},
		{"只有摘要通過", k.other, true, false},
		{"只有簽章通過", k.ec, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFake(t, jsonRPC)
			raw := signed(t, f.cardDoc(), c.signer)
			f.setCard(raw)
			source := signedSource(t, f, publicPEM(t, k.ec))
			source.CardTrust.Digest = digestOf(raw)
			if !c.digestOK {
				source.CardTrust.Digest = digestOf([]byte("other"))
			}
			if c.allOK {
				acceptCard(t, f, source, true, true)
			} else {
				discoverFails(t, f, source, rudy.VerificationFailed)
			}
		})
	}
}

// ---- 介面選擇 ----

func tenantIface(url, protocolBinding, tenant string) map[string]any {
	m := iface(url, protocolBinding)
	m["tenant"] = tenant
	return m
}

func versioned(url, protocolBinding, version string) map[string]any {
	m := iface(url, protocolBinding)
	m["protocolVersion"] = version
	return m
}

// 依名片順序取第一個符合的介面，並沿用其租戶。
func TestInterfaceSelection(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		configured rudy.Protocol
		interfaces func(endpoint, trap string) []any
		chosen     binding
		tenant     string
	}{
		{"空白取第一個", "", func(e, x string) []any {
			return []any{tenantIface(x, "HTTP+JSON", "t-trap"), tenantIface(e, "JSONRPC", "t-first"), tenantIface(e, "HTTP+JSON", "t-second")}
		}, jsonRPC, "t-first"},
		{"空白且 HTTP+JSON 在前", "", func(e, x string) []any {
			return []any{tenantIface(e, "HTTP+JSON", "t-first"), tenantIface(e, "JSONRPC", "t-second")}
		}, httpJSON, "t-first"},
		{"指定 HTTP+JSON", rudy.A2AHTTPJSON, func(e, x string) []any {
			return []any{tenantIface(e, "JSONRPC", "t-first"), tenantIface(e, "HTTP+JSON", "t-second"), tenantIface(e, "HTTP+JSON", "t-third")}
		}, httpJSON, "t-second"},
		{"指定 JSON-RPC", rudy.A2AJSONRPC, func(e, x string) []any {
			return []any{tenantIface(e, "HTTP+JSON", "t-first"), tenantIface(e, "JSONRPC", "t-second")}
		}, jsonRPC, "t-second"},
		{"略過舊版本", "", func(e, x string) []any {
			return []any{versioned(e, "HTTP+JSON", "0.3"), tenantIface(e, "JSONRPC", "t-second")}
		}, jsonRPC, "t-second"},
		{"略過其他繫結", "", func(e, x string) []any {
			return []any{iface(e, "GRPC"), tenantIface(e, "HTTP+JSON", "t-second")}
		}, httpJSON, "t-second"},
		{"沒有租戶", "", func(e, x string) []any {
			return []any{iface(x, "JSONRPC"), iface(e, "JSONRPC")}
		}, jsonRPC, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			trap, f := newFake(t, httpJSON), newFake(t, c.chosen)
			f.editCard(func(doc map[string]any) { doc["supportedInterfaces"] = c.interfaces(f.endpoint(), trap.endpoint()) })
			source := f.source()
			source.Protocol = c.configured
			source.CardTrust.URL = f.cardURL()
			source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, trap.endpoint(), trap.cardURL())
			client := newClient(t, source)
			ctx := testContext(t)
			card, err := client.Discover(ctx)
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			if card.Protocol != c.chosen.protocol || card.Tenant != c.tenant {
				t.Errorf("選到 %q／%q，預期 %q／%q", card.Protocol, card.Tenant, c.chosen.protocol, c.tenant)
			}
			res, err := client.Send(ctx, newRequest())
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			assertRecord(t, res, wantRecord(source, newRequest(), taskID, c.tenant, c.chosen.protocol, rudy.StatusAccepted))
			sent := f.last(t, opSend)
			if sent.rpc != (c.chosen.protocol == rudy.A2AJSONRPC) || sent.tenant != c.tenant {
				t.Errorf("送件 rpc=%v tenant=%q path=%s", sent.rpc, sent.tenant, sent.path)
			}
			trap.assertNoConnections(t)
		})
	}
}

func TestNoUsableInterface(t *testing.T) {
	t.Parallel()
	type listing func(f *fake, trap string) []any
	only := func(url func(f *fake) string) listing {
		return func(f *fake, _ string) []any { return []any{iface(url(f), "HTTP+JSON")} }
	}
	cases := []struct {
		name       string
		configured rudy.Protocol
		interfaces listing
		want       rudy.ErrorKind
	}{
		{"沒有介面", "", func(*fake, string) []any { return []any{} }, rudy.EndpointDenied},
		{"只有其他主機", "", func(_ *fake, x string) []any { return []any{iface(x, "HTTP+JSON"), iface(x, "JSONRPC")} }, rudy.EndpointDenied},
		{"路徑大小寫不同", "", only(func(f *fake) string { return f.server.URL + "/Deploy/A2A" }), rudy.EndpointDenied},
		{"多一段路徑", "", only(func(f *fake) string { return f.endpoint() + "/v1" }), rudy.EndpointDenied},
		{"少一段路徑", "", only(func(f *fake) string { return f.server.URL + "/deploy" }), rudy.EndpointDenied},
		{"scheme 不同", "", only(func(f *fake) string { return "https" + strings.TrimPrefix(f.endpoint(), "http") }), rudy.EndpointDenied},
		{"附查詢字串", "", only(func(f *fake) string { return f.endpoint() + "?v=1" }), rudy.EndpointDenied},
		{"附使用者資訊", "", only(func(f *fake) string { return strings.Replace(f.endpoint(), "://", "://u@", 1) }), rudy.EndpointDenied},
		{"版本不符", "", func(f *fake, x string) []any {
			return []any{versioned(f.endpoint(), "HTTP+JSON", "0.3"), iface(x, "HTTP+JSON")}
		}, rudy.UnsupportedCapability},
		{"版本空白", "", func(f *fake, _ string) []any { return []any{versioned(f.endpoint(), "HTTP+JSON", "")} }, rudy.UnsupportedCapability},
		{"繫結不支援", "", func(f *fake, x string) []any {
			return []any{iface(f.endpoint(), "GRPC"), iface(x, "HTTP+JSON")}
		}, rudy.UnsupportedCapability},
		{"指定繫結未列出", rudy.A2AJSONRPC, func(f *fake, x string) []any {
			return []any{iface(f.endpoint(), "HTTP+JSON"), iface(x, "JSONRPC")}
		}, rudy.UnsupportedCapability},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			trap, f := newFake(t, httpJSON), newFake(t, httpJSON)
			f.editCard(func(doc map[string]any) { doc["supportedInterfaces"] = c.interfaces(f, trap.endpoint()) })
			source := f.source()
			source.Protocol = c.configured
			source.CardTrust.URL = f.cardURL() // 指定繫結時也走需要名片的路徑。
			source.Network.PrivateHTTPEndpoints = append(source.Network.PrivateHTTPEndpoints, trap.endpoint(), trap.cardURL())
			discoverFails(t, f, source, c.want)
			trap.assertNoConnections(t)
		})
	}
}

// ---- 必要擴充 ----

func TestRequiredExtension(t *testing.T) {
	t.Parallel()
	extensions := func(required ...bool) func(map[string]any) {
		return func(doc map[string]any) {
			var list []any
			for i, r := range required {
				list = append(list, map[string]any{"uri": "https://example.invalid/ext/" + string(rune('a'+i)), "required": r})
			}
			doc["capabilities"] = map[string]any{"streaming": true, "extensions": list}
		}
	}
	t.Run("必要", func(t *testing.T) {
		t.Parallel()
		each(t, func(t *testing.T, b binding) {
			f := newFake(t, b)
			f.editCard(extensions(false, true))
			client := newClient(t, needCard(f.source()))
			// 必要擴充不影響探索與連線檢查。
			if _, err := client.Discover(testContext(t)); err != nil {
				t.Errorf("Discover: %v", err)
			}
			if err := client.CheckConnection(testContext(t)); err != nil {
				t.Errorf("CheckConnection: %v", err)
			}
			sendFailsOnCard(t, f, client, rudy.UnsupportedCapability)

			// 繫結已指定的 Client 探索後同樣套用。
			client = newClient(t, f.source())
			if _, err := client.Discover(testContext(t)); err != nil {
				t.Errorf("Discover: %v", err)
			}
			sendFailsOnCard(t, f, client, rudy.UnsupportedCapability)
		})
	})
	t.Run("選用", func(t *testing.T) {
		t.Parallel()
		f := newFake(t, httpJSON)
		f.editCard(extensions(false, false))
		acceptCard(t, f, needCard(f.source()), false, false)
	})
}

// ---- 附件與名片輸入類型 ----

func TestAttachmentAgainstInputModes(t *testing.T) {
	t.Parallel()
	modes := func(defaults []string, skills ...[]string) func(map[string]any) {
		return func(doc map[string]any) {
			doc["defaultInputModes"] = defaults
			var list []any
			for i, s := range skills {
				list = append(list, map[string]any{"id": "s" + string(rune('a'+i)), "name": "n", "description": "d", "tags": []any{"t"}, "inputModes": s})
			}
			doc["skills"] = list
		}
	}
	text := []string{"text/plain", "application/json"}
	cases := []struct {
		name string
		edit func(map[string]any)
		ok   bool
	}{
		{"不含附件類型", modes(text), false},
		{"各技能也不含", modes(text, []string{"text/plain"}, []string{"application/pdf"}), false},
		{"預設含附件類型", modes(append([]string{"image/png"}, text...)), true},
		{"僅某技能含", modes(text, []string{"text/plain"}, []string{"image/png"}), true},
		{"預設空白僅技能含", modes([]string{}, []string{"image/png"}), true},
		{"未宣告任何類型", modes([]string{}), true},
	}
	request := newRequest()
	request.Attachments = []rudy.Attachment{{Name: "合成.png", MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			each(t, func(t *testing.T, b binding) {
				f := newFake(t, b)
				f.editCard(c.edit)
				res, err := newClient(t, needCard(f.source())).Send(testContext(t), request)
				if c.ok {
					if err != nil {
						t.Fatalf("Send: %v", err)
					}
					f.assertCounts(t, 1, 1, 0, 0)
					return
				}
				assertKinds(t, err, rudy.UnsupportedCapability)
				assertStatus(t, res.Status, rudy.StatusNotSent)
				if res.Task != nil {
					t.Error("not_sent 不得附任務紀錄")
				}
				f.assertCounts(t, 1, 0, 0, 0)
			})
		})
	}
}

func TestInputModesIncludeDefaults(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	f.editCard(func(doc map[string]any) { doc["defaultInputModes"] = []any{"application/x-synthetic"} })
	card, err := newClient(t, f.source()).Discover(testContext(t))
	if err != nil || !slices.Contains(card.InputModes, "application/x-synthetic") {
		t.Errorf("InputModes=%v err=%v", card.InputModes, err)
	}
}

// InputModes 為預設值加各技能類型，去除重複。
func TestInputModesUnion(t *testing.T) {
	t.Parallel()
	f := newFake(t, httpJSON)
	f.editCard(func(doc map[string]any) {
		skill := func(id string, modes ...string) map[string]any {
			return map[string]any{"id": id, "name": "n", "description": "d", "tags": []any{"t"}, "inputModes": modes}
		}
		doc["defaultInputModes"] = []any{"text/plain", "application/json"}
		doc["skills"] = []any{skill("a", "image/png", "text/plain"), skill("b", "image/png", "application/pdf")}
	})
	card, err := newClient(t, f.source()).Discover(testContext(t))
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	got := slices.Clone(card.InputModes)
	slices.Sort(got)
	want := []string{"application/json", "application/pdf", "image/png", "text/plain"}
	if !slices.Equal(got, want) {
		t.Errorf("InputModes = %v，預期 %v", card.InputModes, want)
	}
}
