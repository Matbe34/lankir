package pkcs11

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"strings"
	"sync"

	"github.com/Matbe34/lankir/internal/signature/types"
	"github.com/miekg/pkcs11"
)

var errPINLocked = errors.New("the token's PIN is locked")

type Signer struct {
	cert               *x509.Certificate
	keyHandle          pkcs11.ObjectHandle
	session            pkcs11.SessionHandle
	p                  *pkcs11.Ctx
	modulePath         string
	ownsInitialization bool
	mu                 sync.Mutex
	closed             bool
}

func (ps *Signer) Public() crypto.PublicKey {
	return ps.cert.PublicKey
}

func (ps *Signer) Sign(rand io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	if ps.closed {
		return nil, fmt.Errorf("signer is closed")
	}

	var mechanism []*pkcs11.Mechanism
	var dataToSign []byte

	switch key := ps.cert.PublicKey.(type) {
	case *rsa.PublicKey:
		var digestInfo struct {
			AlgorithmIdentifier struct {
				Algorithm  asn1.ObjectIdentifier
				Parameters asn1.RawValue
			}
			Digest []byte
		}

		digestInfo.AlgorithmIdentifier.Algorithm = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
		digestInfo.AlgorithmIdentifier.Parameters = asn1.RawValue{Tag: 5}
		digestInfo.Digest = digest

		var err error
		dataToSign, err = asn1.Marshal(digestInfo)
		if err != nil {
			return nil, fmt.Errorf("failed to create DigestInfo: %w", err)
		}

		mechanism = []*pkcs11.Mechanism{
			pkcs11.NewMechanism(pkcs11.CKM_RSA_PKCS, nil),
		}
	case *ecdsa.PublicKey:
		mechanism = []*pkcs11.Mechanism{
			pkcs11.NewMechanism(pkcs11.CKM_ECDSA, nil),
		}

		if err := ps.p.SignInit(ps.session, mechanism, ps.keyHandle); err != nil {
			return nil, fmt.Errorf("SignInit failed: %w", err)
		}

		signature, err := ps.p.Sign(ps.session, digest)
		if err != nil {
			return nil, fmt.Errorf("Sign failed: %w", err)
		}

		width := (key.Curve.Params().N.BitLen() + 7) / 8
		if len(signature) != 2*width {
			return nil, fmt.Errorf("invalid ECDSA signature length: got %d, want %d", len(signature), 2*width)
		}
		r := new(big.Int).SetBytes(signature[:width])
		s := new(big.Int).SetBytes(signature[width:])

		return asn1.Marshal(struct{ R, S *big.Int }{r, s})
	default:
		return nil, fmt.Errorf("unsupported PKCS#11 public key type: %T", ps.cert.PublicKey)
	}

	err := ps.p.SignInit(ps.session, mechanism, ps.keyHandle)
	if err != nil {
		return nil, fmt.Errorf("SignInit failed: %w", err)
	}

	signature, err := ps.p.Sign(ps.session, dataToSign)
	if err != nil {
		return nil, fmt.Errorf("Sign failed: %w", err)
	}

	return signature, nil
}

func (ps *Signer) Certificate() *x509.Certificate {
	return ps.cert
}

func (ps *Signer) Close() error {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	if ps.closed {
		return nil
	}
	ps.closed = true

	var errs []error

	if ps.p != nil && ps.session != 0 {
		if err := ps.p.CloseSession(ps.session); err != nil {
			errs = append(errs, fmt.Errorf("close session: %w", err))
		}
		if ps.ownsInitialization {
			if err := ps.p.Finalize(); err != nil {
				errs = append(errs, fmt.Errorf("finalize: %w", err))
			}
		}
		ps.p.Destroy()
	}

	if len(errs) > 0 {
		return fmt.Errorf("cleanup errors: %v", errs)
	}
	return nil
}

// GetSignerFromCertificate retrieves a PKCS#11 signer for the given certificate
func GetSignerFromCertificate(modulePath, fingerprint string, pin string) (*Signer, error) {
	p := pkcs11.New(modulePath)
	if p == nil {
		return nil, fmt.Errorf("failed to load PKCS#11 module: %s", modulePath)
	}

	var ownsInitialization bool
	var returnedSigner *Signer

	defer func() {
		if returnedSigner != nil {
			return
		}
		if ownsInitialization {
			p.Finalize()
		}
		p.Destroy()
	}()

	switch err := p.Initialize(); err {
	case nil:
		ownsInitialization = true
	case pkcs11.Error(pkcs11.CKR_CRYPTOKI_ALREADY_INITIALIZED):
		slog.Debug("PKCS#11 module already initialized",
			"module", modulePath)
	default:
		return nil, fmt.Errorf("failed to initialize PKCS#11: %w", err)
	}

	slots, err := p.GetSlotList(true)
	if err != nil {
		return nil, fmt.Errorf("failed to get slot list: %w", err)
	}

	if len(slots) == 0 {
		return nil, errors.New("no token present: connect your smart card or token and try again")
	}

	// A slot that fails (expired PIN, device error) is skipped, but its error
	// beats "not found" when no other slot has the certificate.
	var lastErr error
	for _, slot := range slots {
		session, err := p.OpenSession(slot, pkcs11.CKF_SERIAL_SESSION|pkcs11.CKF_RW_SESSION)
		if err != nil {
			lastErr = err
			continue
		}

		signer, err := tryFindSignerInSlot(p, session, fingerprint, pin)
		if err != nil {
			p.CloseSession(session)
			if errors.Is(err, types.ErrIncorrectPIN) || errors.Is(err, errPINLocked) {
				return nil, err
			}
			lastErr = err
			continue
		}

		if signer != nil {
			signer.modulePath = modulePath
			signer.ownsInitialization = ownsInitialization
			returnedSigner = signer
			return signer, nil
		}

		p.CloseSession(session)
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("certificate not found in any PKCS#11 token")
}

// tryFindSignerInSlot attempts to find and create a signer for the given certificate in a specific slot
// Returns (signer, nil) on success, (nil, nil) if cert not found, or (nil, error) on errors
func tryFindSignerInSlot(p *pkcs11.Ctx, session pkcs11.SessionHandle, fingerprint, pin string) (*Signer, error) {
	if err := p.FindObjectsInit(session, []*pkcs11.Attribute{
		pkcs11.NewAttribute(pkcs11.CKA_CLASS, pkcs11.CKO_CERTIFICATE),
	}); err != nil {
		return nil, err
	}

	certObjs, _, err := p.FindObjects(session, 100)
	p.FindObjectsFinal(session)
	if err != nil {
		return nil, err
	}

	var x509Cert *x509.Certificate
	var certLabel string
	var certID []byte

	for _, obj := range certObjs {
		attrs, err := p.GetAttributeValue(session, obj, []*pkcs11.Attribute{
			pkcs11.NewAttribute(pkcs11.CKA_VALUE, nil),
			pkcs11.NewAttribute(pkcs11.CKA_LABEL, nil),
			pkcs11.NewAttribute(pkcs11.CKA_ID, nil),
		})
		if err != nil {
			continue
		}

		var certDER []byte
		var label []byte
		var id []byte

		for _, attr := range attrs {
			switch attr.Type {
			case pkcs11.CKA_VALUE:
				certDER = attr.Value
			case pkcs11.CKA_LABEL:
				label = attr.Value
			case pkcs11.CKA_ID:
				id = attr.Value
			}
		}

		if len(certDER) == 0 {
			continue
		}

		parsedCert, err := x509.ParseCertificate(certDER)
		if err != nil {
			continue
		}

		hash := sha256.Sum256(parsedCert.Raw)
		certFingerprint := fmt.Sprintf("%x", hash[:])

		if certFingerprint == fingerprint {
			x509Cert = parsedCert
			certLabel = strings.TrimRight(string(label), "\x00")
			certID = id
			break
		}
	}

	if x509Cert == nil {
		return nil, nil
	}

	if pin != "" {
		switch err := p.Login(session, pkcs11.CKU_USER, pin); err {
		case nil, pkcs11.Error(pkcs11.CKR_USER_ALREADY_LOGGED_IN):
		case pkcs11.Error(pkcs11.CKR_PIN_INCORRECT), pkcs11.Error(pkcs11.CKR_PIN_LEN_RANGE):
			return nil, fmt.Errorf("token login failed: %w", types.ErrIncorrectPIN)
		case pkcs11.Error(pkcs11.CKR_PIN_LOCKED):
			return nil, errPINLocked
		default:
			return nil, fmt.Errorf("failed to login to token: %w", err)
		}
	}

	keyHandle, err := findPrivateKey(p, session, certID, certLabel)
	if err != nil {
		return nil, err
	}

	if keyHandle == 0 {
		return nil, nil
	}

	return &Signer{
		cert:       x509Cert,
		keyHandle:  keyHandle,
		session:    session,
		p:          p,
		modulePath: "",
	}, nil
}

// findPrivateKey attempts to find the private key matching the certificate
// Tries multiple strategies: by ID, by label, or by finding single key
func findPrivateKey(p *pkcs11.Ctx, session pkcs11.SessionHandle, certID []byte, certLabel string) (pkcs11.ObjectHandle, error) {
	if len(certID) > 0 {
		if err := p.FindObjectsInit(session, []*pkcs11.Attribute{
			pkcs11.NewAttribute(pkcs11.CKA_CLASS, pkcs11.CKO_PRIVATE_KEY),
			pkcs11.NewAttribute(pkcs11.CKA_ID, certID),
		}); err == nil {
			keyObjs, _, err := p.FindObjects(session, 1)
			p.FindObjectsFinal(session)
			if err == nil && len(keyObjs) > 0 {
				return keyObjs[0], nil
			}
		}
	}

	if certLabel != "" {
		if err := p.FindObjectsInit(session, []*pkcs11.Attribute{
			pkcs11.NewAttribute(pkcs11.CKA_CLASS, pkcs11.CKO_PRIVATE_KEY),
			pkcs11.NewAttribute(pkcs11.CKA_LABEL, certLabel),
		}); err == nil {
			keyObjs, _, err := p.FindObjects(session, 1)
			p.FindObjectsFinal(session)
			if err == nil && len(keyObjs) > 0 {
				return keyObjs[0], nil
			}
		}
	}

	if err := p.FindObjectsInit(session, []*pkcs11.Attribute{
		pkcs11.NewAttribute(pkcs11.CKA_CLASS, pkcs11.CKO_PRIVATE_KEY),
	}); err == nil {
		keyObjs, _, err := p.FindObjects(session, 10)
		p.FindObjectsFinal(session)
		if err == nil && len(keyObjs) == 1 {
			return keyObjs[0], nil
		}
	}

	return 0, nil
}
