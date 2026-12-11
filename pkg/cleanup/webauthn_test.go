package cleanup

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/towertail/sampler/pkg/cleanup/cleanuptest"
	"github.com/towertail/sampler/pkg/schema"
)

const (
	rpID   = "towertail.com"
	origin = "https://app.towertail.com"
)

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func keyOf(t *testing.T, a *cleanuptest.Authenticator) Key {
	t.Helper()
	k, err := ParseKey("test", a.CredID, a.SPKI(), rpID, []string{origin, "https://towertail.com"})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestVerifyAssertionGood(t *testing.T) {
	a := cleanuptest.New(rpID, origin)
	k := keyOf(t, a)
	h := OrderHash(baseOrder())
	if err := VerifyAssertion(k, h[:], a.Sign(h[:])); err != nil {
		t.Fatal(err)
	}
	if k.Fingerprint != Fingerprint(a.SPKI()) || len(k.Fingerprint) != len("SHA256:")+43 {
		t.Errorf("fingerprint %q", k.Fingerprint)
	}
}

func TestVerifyAssertionBad(t *testing.T) {
	h := OrderHash(baseOrder())
	other := OrderHash(schema.CleanupOrder{ID: "other"})
	cases := []struct {
		name   string
		change func(a *cleanuptest.Authenticator)
		sign   func(a *cleanuptest.Authenticator) schema.CleanupApproval
		want   error
	}{
		{"wrong challenge", nil, func(a *cleanuptest.Authenticator) schema.CleanupApproval { return a.Sign(other[:]) }, ErrChallenge},
		{"wrong origin", func(a *cleanuptest.Authenticator) { a.Origin = "https://evil.example" }, nil, ErrOrigin},
		{"cross origin", func(a *cleanuptest.Authenticator) { a.CrossOrigin = true }, nil, ErrOrigin},
		{"wrong rp id hash", func(a *cleanuptest.Authenticator) { a.RPID = "evil.example" }, nil, ErrRPID},
		{"uv off", func(a *cleanuptest.Authenticator) { a.Flags = 0x01 }, nil, ErrNoUserVerify},
		{"up off", func(a *cleanuptest.Authenticator) { a.Flags = 0x04 }, nil, ErrNoUserVerify},
		{"type create", func(a *cleanuptest.Authenticator) { a.Type = "webauthn.create" }, nil, ErrClientData},
		{"bit flip in signature", nil, func(a *cleanuptest.Authenticator) schema.CleanupApproval {
			ap := a.Sign(h[:])
			sig, _ := base64.RawURLEncoding.DecodeString(ap.Signature)
			sig[len(sig)-1] ^= 1
			ap.Signature = b64url(sig)
			return ap
		}, ErrBadSignature},
		{"bit flip in authenticator data", nil, func(a *cleanuptest.Authenticator) schema.CleanupApproval {
			ap := a.Sign(h[:])
			ad, _ := base64.RawURLEncoding.DecodeString(ap.AuthenticatorData)
			ad[36] ^= 1
			ap.AuthenticatorData = b64url(ad)
			return ap
		}, ErrBadSignature},
		{"other key", nil, func(*cleanuptest.Authenticator) schema.CleanupApproval {
			return cleanuptest.New(rpID, origin).Sign(h[:])
		}, ErrBadSignature},
		{"padded base64", nil, func(a *cleanuptest.Authenticator) schema.CleanupApproval {
			ap := a.Sign(h[:])
			ap.Signature += "=="
			return ap
		}, ErrClientData},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := cleanuptest.New(rpID, origin)
			k := keyOf(t, a)
			if c.change != nil {
				c.change(a)
			}
			var ap schema.CleanupApproval
			if c.sign != nil {
				ap = c.sign(a)
			} else {
				ap = a.Sign(h[:])
			}
			if err := VerifyAssertion(k, h[:], ap); !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}
		})
	}
}

func TestParseKeyP384(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spki, _ := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if _, err := ParseKey("x", []byte{1}, spki, rpID, []string{origin}); !errors.Is(err, ErrKeyType) {
		t.Errorf("err = %v, want ErrKeyType", err)
	}
	if _, err := ParseKey("x", []byte{1}, []byte("junk"), rpID, []string{origin}); !errors.Is(err, ErrKeyType) {
		t.Errorf("junk: err = %v, want ErrKeyType", err)
	}
}

func TestVerifyOrderMin(t *testing.T) {
	o := baseOrder()
	h := OrderHash(o)
	a := cleanuptest.New(rpID, origin)
	b := cleanuptest.New(rpID, origin)
	keys := []Key{keyOf(t, a), keyOf(t, b)}

	got, err := VerifyOrder(o, []schema.CleanupApproval{a.Sign(h[:])}, keys, 0)
	if err != nil || len(got) != 1 || got[0].Fingerprint != keys[0].Fingerprint {
		t.Fatalf("one key: %v, %v", got, err)
	}
	if _, err := VerifyOrder(o, []schema.CleanupApproval{a.Sign(h[:]), a.Sign(h[:])}, keys, 2); !errors.Is(err, ErrTooFew) {
		t.Errorf("same key twice, min 2: err = %v", err)
	}
	if got, err := VerifyOrder(o, []schema.CleanupApproval{a.Sign(h[:]), b.Sign(h[:])}, keys, 2); err != nil || len(got) != 2 {
		t.Errorf("two keys, min 2: %v, %v", got, err)
	}
	if _, err := VerifyOrder(o, nil, keys, 1); !errors.Is(err, ErrTooFew) {
		t.Errorf("no approvals: err = %v", err)
	}
	stranger := cleanuptest.New(rpID, origin)
	if _, err := VerifyOrder(o, []schema.CleanupApproval{a.Sign(h[:]), stranger.Sign(h[:])}, keys, 1); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("unknown key: err = %v", err)
	}
	// The signature covers the order: a change of one item fails.
	o2 := o
	o2.Items = []schema.CleanupItem{{ID: "x/1", Action: schema.ActionDeleteTree, Path: "/"}}
	if _, err := VerifyOrder(o2, []schema.CleanupApproval{a.Sign(h[:])}, keys, 1); !errors.Is(err, ErrChallenge) {
		t.Errorf("changed order: err = %v", err)
	}
}

func TestSignCount(t *testing.T) {
	a := cleanuptest.New(rpID, origin)
	a.Counter = 258
	if n, err := SignCount(a.Sign([]byte("x"))); err != nil || n != 258 {
		t.Errorf("count = %d, %v", n, err)
	}
}
