package httpapi

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"maps"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/linqiu919/better-context-engine/internal/config"
	"github.com/linqiu919/better-context-engine/internal/domain"
)

const passkeyOrigin = "https://bce.example.com"

var b64 = base64.RawURLEncoding

// authenticator is a device holding one passkey.
type authenticator struct {
	t          *testing.T
	origin     string
	unverified bool // skips the fingerprint, face or PIN
	key        *ecdsa.PrivateKey
	id         []byte
	userHandle string
	count      uint32
}

func newAuthenticator(t *testing.T) *authenticator {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &authenticator{t: t, origin: passkeyOrigin, key: key, id: id}
}

func (a *authenticator) clientData(kind string, options map[string]any) []byte {
	raw, _ := json.Marshal(map[string]any{"type": kind, "challenge": options["challenge"], "origin": a.origin, "crossOrigin": false})
	return raw
}

func (a *authenticator) authData(flags byte) []byte {
	if !a.unverified {
		flags |= 0x04
	}
	rp := sha256.Sum256([]byte("bce.example.com"))
	return binary.BigEndian.AppendUint32(append(rp[:], flags|0x01), a.count)
}

func (a *authenticator) create(options map[string]any) map[string]any {
	a.t.Helper()
	options = options["publicKey"].(map[string]any)
	a.userHandle = options["user"].(map[string]any)["id"].(string)
	point, err := a.key.PublicKey.Bytes()
	if err != nil {
		a.t.Fatal(err)
	}
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	if err != nil {
		a.t.Fatal(err)
	}
	data := append(a.authData(0x40), make([]byte, 16)...)
	data = binary.BigEndian.AppendUint16(data, uint16(len(a.id)))
	data = append(append(data, a.id...), cose...)
	attestation, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": data})
	if err != nil {
		a.t.Fatal(err)
	}
	return a.answer(map[string]any{
		"clientDataJSON":    b64.EncodeToString(a.clientData("webauthn.create", options)),
		"attestationObject": b64.EncodeToString(attestation),
	})
}

func (a *authenticator) sign(options map[string]any) map[string]any {
	a.t.Helper()
	options = options["publicKey"].(map[string]any)
	client, data := a.clientData("webauthn.get", options), a.authData(0)
	hash := sha256.Sum256(client)
	digest := sha256.Sum256(append(append([]byte{}, data...), hash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		a.t.Fatal(err)
	}
	return a.answer(map[string]any{
		"clientDataJSON":    b64.EncodeToString(client),
		"authenticatorData": b64.EncodeToString(data),
		"signature":         b64.EncodeToString(signature),
		"userHandle":        a.userHandle,
	})
}

func (a *authenticator) answer(response map[string]any) map[string]any {
	id := b64.EncodeToString(a.id)
	return map[string]any{"credential": map[string]any{"id": id, "rawId": id, "type": "public-key", "response": response}}
}

type client func(method, path string, body any) (int, map[string]any)

func addPasskey(t *testing.T, c client, a *authenticator) (int, map[string]any) {
	t.Helper()
	status, options := c("POST", "/api/v1/me/passkeys/options", map[string]string{"password": testPassword})
	expect(t, "start adding", status, options, 200, "")
	body := maps.Clone(a.create(options))
	body["name"] = "laptop"
	return c("POST", "/api/v1/me/passkeys", body)
}

func passkeySignIn(t *testing.T, c client, a *authenticator) (int, map[string]any) {
	t.Helper()
	status, options := c("POST", "/api/v1/auth/passkey/options", nil)
	expect(t, "start signing in", status, options, 200, "")
	return c("POST", "/api/v1/auth/passkey", a.sign(options))
}

func TestPasskeySignIn(t *testing.T) {
	s, st := consoleServer(t, config.Config{PublicURL: passkeyOrigin}, "admin", "alice", "bob")
	alice, bob, visitor := consoleClient(t, s, "alice"), consoleClient(t, s, "bob"), consoleClient(t, s, "")
	if _, body := visitor("GET", "/api/v1/auth/config", nil); body["passkey_origin"] != passkeyOrigin {
		t.Fatalf("config = %v", body)
	}

	status, body := alice("POST", "/api/v1/me/passkeys/options", map[string]string{"password": "nope"})
	expect(t, "wrong password", status, body, 400, "current password is incorrect")
	device := newAuthenticator(t)
	status, body = addPasskey(t, alice, device)
	expect(t, "add", status, body, 201, "")
	id := body["passkey"].(map[string]any)["id"].(string)

	status, body = passkeySignIn(t, visitor, device)
	expect(t, "sign in", status, body, 200, "")
	if user := body["user"].(map[string]any); user["id"] != "alice" || body["csrf_token"] == "" {
		t.Fatalf("signed in as %v", body)
	}
	if keys, _ := st.ListPasskeys(t.Context(), "alice"); len(keys) != 1 || keys[0].LastUsedAt == nil {
		t.Fatalf("passkeys = %+v", keys)
	}

	// One answer signs in once.
	_, options := visitor("POST", "/api/v1/auth/passkey/options", nil)
	answer := device.sign(options)
	status, body = visitor("POST", "/api/v1/auth/passkey", answer)
	expect(t, "first use", status, body, 200, "")
	status, body = visitor("POST", "/api/v1/auth/passkey", answer)
	expect(t, "replay", status, body, 400, "the passkey request has expired, please retry")

	device.origin = "https://evil.example.com"
	status, body = passkeySignIn(t, visitor, device)
	expect(t, "other site", status, body, 401, "this passkey cannot sign in")
	device.origin, device.unverified = passkeyOrigin, true
	status, body = passkeySignIn(t, visitor, device)
	expect(t, "no fingerprint or PIN", status, body, 401, "this passkey cannot sign in")
	device.unverified = false
	stranger := newAuthenticator(t)
	stranger.id, stranger.userHandle = device.id, device.userHandle
	status, body = passkeySignIn(t, visitor, stranger)
	expect(t, "other key", status, body, 401, "this passkey cannot sign in")

	device.count = 5
	status, body = passkeySignIn(t, visitor, device)
	expect(t, "counter grows", status, body, 200, "")
	device.count = 4
	status, body = passkeySignIn(t, visitor, device)
	expect(t, "copied key", status, body, 401, "this passkey cannot sign in")
	device.count = 6

	user, _ := st.UserByID(t.Context(), "alice")
	user.Disabled = true
	_ = st.UpdateUser(t.Context(), user)
	status, body = passkeySignIn(t, visitor, device)
	expect(t, "disabled account", status, body, 401, "this passkey cannot sign in")
	user.Disabled = false
	_ = st.UpdateUser(t.Context(), user)

	status, body = bob("DELETE", "/api/v1/me/passkeys/"+id, nil)
	expect(t, "delete someone else's", status, body, 404, "passkey not found")
	status, body = alice("DELETE", "/api/v1/me/passkeys/"+id, nil)
	expect(t, "delete", status, body, 200, "")
	status, body = passkeySignIn(t, visitor, device)
	expect(t, "deleted passkey", status, body, 401, "this passkey cannot sign in")
}

func TestAddPasskeyLimits(t *testing.T) {
	s, st := consoleServer(t, config.Config{PublicURL: passkeyOrigin}, "admin", "alice", "bob")
	alice, bob := consoleClient(t, s, "alice"), consoleClient(t, s, "bob")

	// A challenge belongs to the account that asked for it.
	_, options := alice("POST", "/api/v1/me/passkeys/options", map[string]string{"password": testPassword})
	body := newAuthenticator(t).create(options)
	body["name"] = "mine"
	status, got := bob("POST", "/api/v1/me/passkeys", body)
	expect(t, "someone else's challenge", status, got, 400, "invalid passkey response")

	for range maxPasskeys {
		status, got = addPasskey(t, alice, newAuthenticator(t))
		expect(t, "add", status, got, 201, "")
	}
	status, got = alice("POST", "/api/v1/me/passkeys/options", map[string]string{"password": testPassword})
	expect(t, "one too many", status, got, 409, "too many passkeys; delete one first")

	if err := st.CreateUser(t.Context(), domain.User{ID: "dan", Username: "dan", LinuxDoID: 7}); err != nil {
		t.Fatal(err)
	}
	status, got = consoleClient(t, s, "dan")("POST", "/api/v1/me/passkeys/options", map[string]string{"password": ""})
	expect(t, "account without a password", status, got, 403, "this account has no password, please contact the administrator")

	status, got = consoleClient(t, s, "admin")("PATCH", "/api/v1/admin/users/alice", map[string]any{"password": "another long password"})
	expect(t, "password reset", status, got, 200, "")
	if keys, _ := st.ListPasskeys(t.Context(), "alice"); len(keys) != 0 {
		t.Fatalf("%d passkeys survived the password reset", len(keys))
	}
}

func TestPasskeyAvailability(t *testing.T) {
	for publicURL, want := range map[string]string{
		"":                             "",
		"http://bce.example.com":       "",
		"https://192.0.2.1":            "",
		"https://intranet":             "",
		"https://BCE.example.com/path": "https://bce.example.com",
		"https://bce.example.com:8443": "https://bce.example.com:8443",
		"http://localhost:8080":        "http://localhost:8080",
	} {
		w := newPasskeys(publicURL)
		if (w == nil) != (want == "") || (w != nil && w.Config.RPOrigins[0] != want) {
			t.Errorf("%q: %+v, want %q", publicURL, w, want)
		}
	}
	s, _ := consoleServer(t, config.Config{}, "alice")
	status, body := consoleClient(t, s, "")("POST", "/api/v1/auth/passkey/options", nil)
	expect(t, "not configured", status, body, 404, "passkeys are not available on this server")
}
