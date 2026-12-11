// Package cleanuptest is a software WebAuthn authenticator for tests. It
// makes ES256 assertions over a challenge, as a passkey does. Do not use
// it outside tests.
package cleanuptest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"

	"github.com/towertail/sampler/pkg/schema"
)

// Authenticator holds one key. Change the fields to make bad assertions.
type Authenticator struct {
	Priv   *ecdsa.PrivateKey
	CredID []byte
	RPID   string
	Origin string
	// Type is the clientDataJSON type. New sets "webauthn.get".
	Type string
	// Flags of the authenticator data. New sets UP and UV.
	Flags   byte
	Counter uint32
	// CrossOrigin sets crossOrigin in clientDataJSON.
	CrossOrigin bool
}

// New makes a P-256 key with a random credential id.
func New(rpID, origin string) *Authenticator {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &Authenticator{Priv: priv, CredID: id, RPID: rpID, Origin: origin, Type: "webauthn.get", Flags: 0x05}
}

// SPKI returns the public key as SPKI DER.
func (a *Authenticator) SPKI() []byte {
	b, err := x509.MarshalPKIXPublicKey(&a.Priv.PublicKey)
	if err != nil {
		panic(err)
	}
	return b
}

// CredentialID returns the credential id in base64url.
func (a *Authenticator) CredentialID() string { return base64.RawURLEncoding.EncodeToString(a.CredID) }

// Sign returns an assertion over challenge.
func (a *Authenticator) Sign(challenge []byte) schema.CleanupApproval {
	cd, _ := json.Marshal(map[string]any{
		"type":        a.Type,
		"challenge":   base64.RawURLEncoding.EncodeToString(challenge),
		"origin":      a.Origin,
		"crossOrigin": a.CrossOrigin,
	})
	rp := sha256.Sum256([]byte(a.RPID))
	ad := append(rp[:], a.Flags, 0, 0, 0, 0)
	binary.BigEndian.PutUint32(ad[33:], a.Counter)
	cdHash := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte(nil), ad...), cdHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.Priv, digest[:])
	if err != nil {
		panic(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	return schema.CleanupApproval{
		CredentialID:      enc(a.CredID),
		AuthenticatorData: enc(ad),
		ClientDataJSON:    enc(cd),
		Signature:         enc(sig),
	}
}
