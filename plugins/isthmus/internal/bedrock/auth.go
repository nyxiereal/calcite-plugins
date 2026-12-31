package bedrock

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/df-mc/go-nethernet"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/model"
	"github.com/nyxiereal/calcite-plugins/plugins/isthmus/internal/skin"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

const audience = "api://auth-minecraft-services/multiplayer"

var errLogin = errors.New("invalid Bedrock login")

type authenticator struct {
	verifier atomic.Pointer[oidc.IDTokenVerifier]
	test     bool
}

type claims struct {
	jwt.Claims
	Key  string `json:"cpk"`
	XUID string `json:"xid"`
	Name string `json:"xname"`
}

func (a *authenticator) verifyOffer(ctx context.Context, remote *nethernet.RemoteIdentity) (*offerState, error) {
	if a.test {
		key, err := remote.PublicKey(true)
		return &offerState{key: key}, err
	}
	c, key, err := a.verify(ctx, remote.Assertion.Token, nil)
	if err != nil {
		return nil, err
	}
	issued := c.IssuedAt
	if issued == nil {
		issued = c.NotBefore
	}
	xuid, _ := strconv.ParseUint(c.XUID, 10, 63)
	return &offerState{xuid: xuid, key: key, issued: issued.Time()}, nil
}

func (a *authenticator) verify(ctx context.Context, token string, peer *ecdsa.PublicKey) (claims, *ecdsa.PublicKey, error) {
	var c claims
	if token == "" || len(token) > 16384 {
		return c, nil, errLogin
	}
	if a.test {
		signed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.ES384})
		if err != nil || peer == nil || signed.Claims(peer, &c) != nil {
			return c, nil, errLogin
		}
		// Offline clients normally send zero or omit the XUID.
		if c.XUID == "" || c.XUID == "0" {
			digest := sha256.Sum256([]byte("test:" + c.Name))
			c.XUID = strconv.FormatUint(binary.BigEndian.Uint64(digest[:])>>1, 10)
		}
	} else {
		verifier := a.verifier.Load()
		if verifier == nil {
			return c, nil, errLogin
		}
		id, err := verifier.Verify(ctx, token)
		if err != nil || id.Claims(&c) != nil {
			return c, nil, errLogin
		}
	}
	now := time.Now()
	if c.Expiry == nil || !now.Before(c.Expiry.Time()) || (c.IssuedAt == nil && c.NotBefore == nil) ||
		c.ValidateWithLeeway(jwt.Expected{Time: now, AnyAudience: jwt.Audience{audience}}, time.Minute) != nil {
		return c, nil, errLogin
	}
	var key ecdsa.PublicKey
	if login.ParsePublicKey(c.Key, &key) != nil || key.Curve != elliptic.P384() || (peer != nil && !peer.Equal(&key)) {
		return c, nil, errLogin
	}
	if _, err := profile(c, ""); err != nil {
		return c, nil, err
	}
	return c, &key, nil
}

// Protocol 2259 uses an OIDC token. Never fall back to a certificate chain or
// let an identityPublicKey in client data replace the service's key.
func (a *authenticator) login(ctx context.Context, request []byte, peer *ecdsa.PublicKey, address string) (model.Identity, ClientData, error) {
	var id model.Identity
	var client ClientData
	if peer == nil || len(request) < 8 {
		return id, client, errLogin
	}
	n := int(binary.LittleEndian.Uint32(request))
	if n < 1 || n > 65536 || n > len(request)-8 {
		return id, client, errLogin
	}
	var header struct {
		Token              string
		AuthenticationType uint8
	}
	if json.Unmarshal(request[4:4+n], &header) != nil || header.AuthenticationType == 1 {
		return id, client, errLogin
	}
	raw := request[8+n:]
	if int(binary.LittleEndian.Uint32(request[4+n:])) != len(raw) {
		return id, client, errLogin
	}
	c, key, err := a.verify(ctx, header.Token, peer)
	if err != nil {
		return id, client, err
	}
	signed, err := jose.ParseSignedCompact(string(raw), []jose.SignatureAlgorithm{jose.ES384})
	if err != nil {
		return id, client, errLogin
	}
	payload, err := signed.Verify(key)
	if err != nil || json.Unmarshal(payload, &client) != nil ||
		len(client.LanguageCode) > 32 || len(client.DeviceModel) > 256 ||
		client.CurrentInputMode < 0 || client.CurrentInputMode > 4 || client.DeviceOS < 0 || client.DeviceOS > 15 ||
		client.MaxViewDistance < 0 || client.MaxViewDistance > 1024 {
		return id, client, errLogin
	}
	// DTLS proves possession on every connection. A client may reuse its login data.
	id, err = profile(c, address)
	id.Verified = !a.test && err == nil
	client.Skin = skin.FromLogin(payload)
	return id, client, err
}

func profile(c claims, address string) (model.Identity, error) {
	x, err := strconv.ParseUint(c.XUID, 10, 63)
	if err != nil || x == 0 || strings.TrimSpace(c.Name) == "" || len(c.Name) > 128 || !utf8.ValidString(c.Name) || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 {
		return model.Identity{}, errLogin
	}
	// Floodgate HandshakeDataImpl counts UTF-16 units including the prefix.
	units := utf16.Encode([]rune("." + strings.ReplaceAll(c.Name, " ", "_")))
	if len(units) > 16 {
		units = units[:16]
		// Java's UTF-8 encoder replaces a split surrogate with a question mark.
		if units[15] >= 0xd800 && units[15] <= 0xdbff {
			units[15] = '?'
		}
	}
	name := string(utf16.Decode(units))
	id := model.Identity{XUID: x, Gamertag: c.Name, Name: name, Address: address}
	binary.BigEndian.PutUint64(id.UUID[8:], x)
	return id, nil
}
