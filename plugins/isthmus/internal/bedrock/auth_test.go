package bedrock

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/df-mc/go-nethernet"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

func testKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func sign(t *testing.T, key any, alg jose.SignatureAlgorithm, body any) string {
	t.Helper()
	s, err := jose.NewSigner(jose.SigningKey{Key: key, Algorithm: alg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := jwt.Signed(s).Claims(body).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestVerifiedIdentity(t *testing.T) {
	key, other := testKey(t), testKey(t)
	issuer, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const service = "https://issuer.invalid/"
	var auth authenticator
	auth.verifier.Store(oidc.NewVerifier(service, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{issuer.Public()}}, &oidc.Config{ClientID: audience}))
	now := time.Now()
	valid := claims{Claims: jwt.Claims{Issuer: service, Audience: jwt.Audience{audience}, Expiry: jwt.NewNumericDate(now.Add(time.Hour)), IssuedAt: jwt.NewNumericDate(now)}, Key: login.MarshalPublicKey(&key.PublicKey), XUID: "2535400000000001", Name: "Local Test"}
	request := func(token string, client *ecdsa.PrivateKey) []byte {
		header, err := json.Marshal(map[string]string{"Token": token})
		if err != nil {
			t.Fatal(err)
		}
		body := sign(t, client, jose.ES384, login.ClientData{LanguageCode: "pl_PL", CurrentInputMode: 2, DeviceOS: 1, MaxViewDistance: 32})
		data := binary.LittleEndian.AppendUint32(nil, uint32(len(header)))
		data = append(data, header...)
		data = binary.LittleEndian.AppendUint32(data, uint32(len(body)))
		return append(data, body...)
	}
	for name, change := range map[string]func(*claims){
		"expired":              func(c *claims) { c.Expiry = jwt.NewNumericDate(now.Add(-time.Second)) },
		"not yet valid":        func(c *claims) { c.NotBefore = jwt.NewNumericDate(now.Add(2 * time.Minute)) },
		"future issue":         func(c *claims) { c.IssuedAt = jwt.NewNumericDate(now.Add(2 * time.Minute)) },
		"missing expiry":       func(c *claims) { c.Expiry = nil },
		"wrong audience":       func(c *claims) { c.Audience = jwt.Audience{"other"} },
		"wrong issuer":         func(c *claims) { c.Issuer = "https://other.invalid/" },
		"zero XUID":            func(c *claims) { c.XUID = "0" },
		"missing XUID":         func(c *claims) { c.XUID = "" },
		"negative XUID":        func(c *claims) { c.XUID = "-1" },
		"wrong connection key": func(c *claims) { c.Key = login.MarshalPublicKey(&other.PublicKey) },
	} {
		t.Run(name, func(t *testing.T) {
			c := valid
			change(&c)
			if _, _, err := auth.login(t.Context(), request(sign(t, issuer, jose.RS256, c), key), &key.PublicKey, "127.0.0.1"); err == nil {
				t.Fatal("unexpected success")
			}
		})
	}
	token := sign(t, issuer, jose.RS256, valid)
	forged := sign(t, key, jose.ES384, valid)
	for name, b := range map[string][]byte{
		"self signed":      request(forged, key),
		"wrong client key": request(token, other),
		"missing token":    request("", key),
		"legacy":           login.EncodeOffline(login.IdentityData{DisplayName: "Local Test", XUID: valid.XUID}, login.ClientData{}, key, true),
		"bad length":       {255, 255, 255, 127, 0, 0, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := auth.login(t.Context(), b, &key.PublicKey, ""); err == nil {
				t.Fatal("unexpected success")
			}
		})
	}
	remote := &nethernet.RemoteIdentity{Assertion: nethernet.IdentityAssertion{Token: forged}}
	if _, err := auth.verifyOffer(t.Context(), remote); err == nil {
		t.Fatal("accepted self-signed offer")
	}
	remote.Assertion.Token = token
	state, err := auth.verifyOffer(t.Context(), remote)
	if err != nil || state.xuid != 2535400000000001 || !state.key.Equal(&key.PublicKey) || !state.issued.Equal(valid.IssuedAt.Time()) {
		t.Fatal("valid offer rejected", err)
	}
	peer := state.key
	data := request(token, key)
	id, client, err := auth.login(t.Context(), data, peer, "127.0.0.1")
	if err != nil || !id.Verified || id.XUID != 2535400000000001 || id.Name != ".Local_Test" || client.LanguageCode != "pl_PL" || client.MaxViewDistance != 32 || client.DeviceOS != 1 || client.CurrentInputMode != 2 {
		t.Fatal(id, client, err)
	}
	if again, _, err := auth.login(t.Context(), data, peer, "127.0.0.1"); err != nil || !reflect.DeepEqual(id, again) {
		t.Fatal("failed to rejoin with the same login data", err)
	}
	if _, _, err := auth.login(t.Context(), data, &other.PublicKey, ""); err == nil {
		t.Fatal("accepted a replay on another connection key")
	}
	valid.IssuedAt = jwt.NewNumericDate(now.Add(55 * time.Second))
	valid.NotBefore = valid.IssuedAt
	if _, _, err := auth.login(t.Context(), request(sign(t, issuer, jose.RS256, valid), key), peer, ""); err != nil {
		t.Fatal("rejected clock skew", err)
	}
}

func TestFloodgate(t *testing.T) {
	for name, want := range map[string]string{
		"12345678901234𐐀": ".12345678901234?", "A B": ".A_B", "a.b#%名": ".a.b#%名", "1234567890123456": ".123456789012345", "a𐐀bcdefghijklmno": ".a𐐀bcdefghijklm",
	} {
		id, err := profile(claims{XUID: "123456789", Name: name}, "127.0.0.1")
		if err != nil || id.Name != want || id.UUID.String() != "00000000-0000-0000-0000-0000075bcd15" || id.Gamertag != name {
			t.Errorf("%q: %+v %v", name, id, err)
		}
	}
}
