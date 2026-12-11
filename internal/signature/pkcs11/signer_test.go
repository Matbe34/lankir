package pkcs11

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/asn1"
	"errors"
	"math/big"
	"testing"

	"github.com/Matbe34/lankir/internal/signature/types"
	"github.com/miekg/pkcs11"
)

// fakeToken has one login state for all sessions, like a real token that
// NSS keeps a session open on.
type fakeToken struct {
	loggedIn bool
	locked   bool
	pin      string
}

func (f *fakeToken) Login(_ pkcs11.SessionHandle, _ uint, pin string) error {
	switch {
	case f.loggedIn:
		return pkcs11.Error(pkcs11.CKR_USER_ALREADY_LOGGED_IN)
	case f.locked:
		return pkcs11.Error(pkcs11.CKR_PIN_LOCKED)
	case pin != f.pin:
		return pkcs11.Error(pkcs11.CKR_PIN_INCORRECT)
	}
	f.loggedIn = true
	return nil
}

func (f *fakeToken) Logout(pkcs11.SessionHandle) error {
	if !f.loggedIn {
		return pkcs11.Error(pkcs11.CKR_USER_NOT_LOGGED_IN)
	}
	f.loggedIn = false
	return nil
}

func TestLoginWithPIN(t *testing.T) {
	for _, tc := range []struct {
		name string
		tok  fakeToken
		pin  string
		want error
	}{
		{"right PIN", fakeToken{pin: "1234"}, "1234", nil},
		{"wrong PIN", fakeToken{pin: "1234"}, "0000", types.ErrIncorrectPIN},
		{"locked", fakeToken{pin: "1234", locked: true}, "1234", errPINLocked},
		{"right PIN, already logged in", fakeToken{pin: "1234", loggedIn: true}, "1234", nil},
		{"wrong PIN, already logged in", fakeToken{pin: "1234", loggedIn: true}, "0000", types.ErrIncorrectPIN},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := loginWithPIN(&tc.tok, 0, tc.pin)
			if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRawECDSAToASN1(t *testing.T) {
	for _, curve := range []elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()} {
		t.Run(curve.Params().Name, func(t *testing.T) {
			key := &ecdsa.PublicKey{Curve: curve}
			width := (curve.Params().N.BitLen() + 7) / 8
			// r = 1 is mostly leading zeros; s has its top bit set.
			raw := make([]byte, 2*width)
			raw[width-1] = 1
			raw[width] = 0x80
			wantS := new(big.Int).SetBytes(raw[width:])

			der, err := rawECDSAToASN1(key, raw)
			if err != nil {
				t.Fatal(err)
			}
			var sig struct{ R, S *big.Int }
			if _, err := asn1.Unmarshal(der, &sig); err != nil {
				t.Fatal(err)
			}
			if sig.R.Cmp(big.NewInt(1)) != 0 || sig.S.Cmp(wantS) != 0 {
				t.Fatalf("got r=%x s=%x", sig.R, sig.S)
			}
			if _, err := rawECDSAToASN1(key, raw[1:]); err == nil {
				t.Fatal("want an error for a signature of the wrong length")
			}
		})
	}
}
