package signature

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"github.com/Matbe34/lankir/internal/signature/types"
)

type ecdsaTestSigner struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
}

func (s ecdsaTestSigner) Public() crypto.PublicKey { return s.key.Public() }
func (s ecdsaTestSigner) Sign(r io.Reader, d []byte, o crypto.SignerOpts) ([]byte, error) {
	return s.key.Sign(r, d, o)
}
func (s ecdsaTestSigner) Certificate() *x509.Certificate { return s.cert }

func newECDSATestSigner(t *testing.T, curve elliptic.Curve) ecdsaTestSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "Test ECDSA Signer"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return ecdsaTestSigner{key, cert}
}

func TestSignECDSAPDF(t *testing.T) {
	for _, curve := range []elliptic.Curve{
		elliptic.P256(),
		elliptic.P384(),
		elliptic.P521(),
	} {
		t.Run(curve.Params().Name, func(t *testing.T) {
			s := NewSignatureService(nil)
			signer := newECDSATestSigner(t, curve)
			cert := &types.Certificate{Name: "Test ECDSA Signer"}
			out := filepath.Join(t.TempDir(), "signed.pdf")

			if err := s.signPDFWithSigner(plainTestPDF(t), out, signer, cert, DefaultInvisibleProfile(), "", ""); err != nil {
				t.Fatalf("sign: %v", err)
			}
			sigs, err := s.VerifySignatures(out)
			if err != nil || len(sigs) != 1 || !sigs[0].IsValid {
				t.Fatalf("verify: %v %+v", err, sigs)
			}
		})
	}
}
