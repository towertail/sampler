package cleanup

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/towertail/sampler/pkg/schema"
)

// Errors of the WebAuthn checks.
var (
	ErrKeyType      = errors.New("the key is not an ECDSA P-256 key")
	ErrClientData   = errors.New("bad client data")
	ErrChallenge    = errors.New("the challenge is not the order hash")
	ErrOrigin       = errors.New("the origin is not allowed")
	ErrRPID         = errors.New("the RP ID hash does not match")
	ErrNoUserVerify = errors.New("the user was not present or not verified")
	ErrBadSignature = errors.New("bad signature")
	ErrUnknownKey   = errors.New("the key is not pinned on this host")
	ErrTooFew       = errors.New("too few approvers")
)

// Flags of the authenticator data.
const (
	flagUP = 0x01
	flagUV = 0x04
)

// authDataMin is rpIdHash (32), flags (1) and the sign count (4).
const authDataMin = 37

// Key is a pinned approver key.
type Key struct {
	Name         string
	CredentialID []byte
	Pub          *ecdsa.PublicKey
	RPID         string
	Origins      []string
	Fingerprint  string
}

// ParseKey parses an SPKI DER key. Only ECDSA P-256 (ES256) is accepted.
func ParseKey(name string, credID []byte, spki []byte, rpID string, origins []string) (Key, error) {
	pub, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return Key{}, fmt.Errorf("%w: %v", ErrKeyType, err)
	}
	ec, ok := pub.(*ecdsa.PublicKey)
	if !ok || ec.Curve != elliptic.P256() {
		return Key{}, ErrKeyType
	}
	return Key{
		Name:         name,
		CredentialID: slices.Clone(credID),
		Pub:          ec,
		RPID:         rpID,
		Origins:      slices.Clone(origins),
		Fingerprint:  Fingerprint(spki),
	}, nil
}

// Fingerprint returns "SHA256:" and the base64 (no padding) of the
// SHA-256 of the SPKI DER, as ssh-keygen -l shows it.
func Fingerprint(spki []byte) string {
	sum := sha256.Sum256(spki)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// clientData is the part of clientDataJSON that the check reads.
type clientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

// decodedApproval is a CleanupApproval with its values decoded.
type decodedApproval struct {
	credID, authData, clientJSON, sig []byte
}

func decodeApproval(a schema.CleanupApproval) (decodedApproval, error) {
	var d decodedApproval
	var err error
	for _, f := range []struct {
		dst *[]byte
		src string
	}{{&d.credID, a.CredentialID}, {&d.authData, a.AuthenticatorData}, {&d.clientJSON, a.ClientDataJSON}, {&d.sig, a.Signature}} {
		if *f.dst, err = base64.RawURLEncoding.Strict().DecodeString(f.src); err != nil {
			return d, fmt.Errorf("%w: base64url: %v", ErrClientData, err)
		}
	}
	return d, nil
}

// VerifyAssertion checks one WebAuthn assertion of k over challenge.
func VerifyAssertion(k Key, challenge []byte, a schema.CleanupApproval) error {
	d, err := decodeApproval(a)
	if err != nil {
		return err
	}
	return k.verify(challenge, d)
}

func (k Key) verify(challenge []byte, d decodedApproval) error {
	if k.Pub == nil {
		return ErrKeyType
	}
	var cd clientData
	if err := json.Unmarshal(d.clientJSON, &cd); err != nil {
		return fmt.Errorf("%w: %v", ErrClientData, err)
	}
	if cd.Type != "webauthn.get" {
		return fmt.Errorf("%w: type %q", ErrClientData, cd.Type)
	}
	if cd.Challenge != base64.RawURLEncoding.EncodeToString(challenge) {
		return ErrChallenge
	}
	if cd.CrossOrigin || !slices.Contains(k.Origins, cd.Origin) {
		return ErrOrigin
	}
	if len(d.authData) < authDataMin {
		return fmt.Errorf("%w: short authenticator data", ErrClientData)
	}
	rp := sha256.Sum256([]byte(k.RPID))
	if !bytes.Equal(d.authData[:32], rp[:]) {
		return ErrRPID
	}
	if flags := d.authData[32]; flags&flagUP == 0 || flags&flagUV == 0 {
		return ErrNoUserVerify
	}
	cdHash := sha256.Sum256(d.clientJSON)
	signed := sha256.Sum256(append(slices.Clone(d.authData), cdHash[:]...))
	if !ecdsa.VerifyASN1(k.Pub, signed[:], d.sig) {
		return ErrBadSignature
	}
	return nil
}

// SignCount returns the signature counter of an assertion. Many
// passkeys that sync always give 0.
func SignCount(a schema.CleanupApproval) (uint32, error) {
	ad, err := base64.RawURLEncoding.Strict().DecodeString(a.AuthenticatorData)
	if err != nil || len(ad) < authDataMin {
		return 0, ErrClientData
	}
	return binary.BigEndian.Uint32(ad[33:37]), nil
}

// VerifyOrder checks each approval over OrderHash(o) with the key of its
// credential id. Each approval must verify. Two approvals of one key
// count as one. It needs min distinct keys (at least 1) and returns them.
func VerifyOrder(o schema.CleanupOrder, approvals []schema.CleanupApproval, keys []Key, min int) ([]Key, error) {
	return verifyApprovals(OrderHash(o), approvals, keys, min)
}

func verifyApprovals(hash [32]byte, approvals []schema.CleanupApproval, keys []Key, min int) ([]Key, error) {
	min = max(min, 1)
	var signed []Key
	for _, a := range approvals {
		d, err := decodeApproval(a)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(keys, func(k Key) bool { return len(k.CredentialID) > 0 && bytes.Equal(k.CredentialID, d.credID) })
		if i < 0 {
			return nil, ErrUnknownKey
		}
		if err := keys[i].verify(hash[:], d); err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(signed, func(k Key) bool { return k.Fingerprint == keys[i].Fingerprint }) {
			signed = append(signed, keys[i])
		}
	}
	if len(signed) < min {
		return nil, ErrTooFew
	}
	return signed, nil
}
