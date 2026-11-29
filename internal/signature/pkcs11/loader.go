package pkcs11

import (
	"crypto/x509"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/Matbe34/lankir/internal/signature/certutil"
	"github.com/Matbe34/lankir/internal/signature/platform"
	"github.com/Matbe34/lankir/internal/signature/types"
	"github.com/miekg/pkcs11"
)

// DefaultModules uses platform-specific PKCS#11 module paths
var DefaultModules = platform.DefaultPKCS11Modules

// LoadCertificatesFromModules loads certificates from a list of PKCS#11 module paths.
func LoadCertificatesFromModules(modulePaths []string) ([]types.Certificate, error) {
	var certs []types.Certificate

	for _, modulePath := range modulePaths {
		if err := validatePKCS11Module(modulePath); err != nil {
			slog.Debug("skipping PKCS#11 module",
				"module", modulePath,
				"error", err)
			continue
		}

		moduleCerts, err := loadCertificatesFromModule(modulePath)
		if err != nil {
			slog.Warn("failed to enumerate PKCS#11 certificates",
				"module", modulePath,
				"error", err)
			continue
		}

		slog.Debug("PKCS#11 certificates loaded",
			"module", modulePath,
			"count", len(moduleCerts))

		certs = append(certs, moduleCerts...)
	}

	return certs, nil
}

// validatePKCS11Module checks if a module file is safe to load.
func validatePKCS11Module(modulePath string) error {
	fileInfo, err := os.Stat(modulePath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("module does not exist")
		}
		return fmt.Errorf("failed to stat module: %w", err)
	}

	if !fileInfo.Mode().IsRegular() {
		return fmt.Errorf("module is not a regular file (mode: %s)", fileInfo.Mode())
	}

	file, err := os.Open(modulePath)
	if err != nil {
		return fmt.Errorf("module is not readable: %w", err)
	}
	file.Close()

	const minModuleSize = 1024              // 1KB minimum
	const maxModuleSize = 200 * 1024 * 1024 // 200MB maximum

	if fileInfo.Size() < minModuleSize {
		return fmt.Errorf("module file too small (%d bytes, expected at least %d)",
			fileInfo.Size(), minModuleSize)
	}

	if fileInfo.Size() > maxModuleSize {
		return fmt.Errorf("module file too large (%d bytes, maximum %d)",
			fileInfo.Size(), maxModuleSize)
	}

	return nil
}

// loadCertificatesFromModule loads certificates from a specific PKCS#11 module
func loadCertificatesFromModule(modulePath string) ([]types.Certificate, error) {
	var certs []types.Certificate

	p := pkcs11.New(modulePath)
	if p == nil {
		return certs, fmt.Errorf("failed to load PKCS#11 module: %s", modulePath)
	}
	defer p.Destroy()

	switch err := p.Initialize(); err {
	case nil:
		defer p.Finalize()
	case pkcs11.Error(pkcs11.CKR_CRYPTOKI_ALREADY_INITIALIZED):
		slog.Debug("PKCS#11 module already initialized",
			"module", modulePath)
	default:
		return certs, fmt.Errorf("failed to initialize PKCS#11 module: %w", err)
	}

	slots, err := p.GetSlotList(true)
	if err != nil {
		return certs, fmt.Errorf("failed to get slot list: %w", err)
	}

	for _, slot := range slots {
		tokenInfo, err := p.GetTokenInfo(slot)
		if err != nil {
			continue
		}

		session, err := p.OpenSession(slot, pkcs11.CKF_SERIAL_SESSION)
		if err != nil {
			continue
		}

		if err := p.FindObjectsInit(session, []*pkcs11.Attribute{
			pkcs11.NewAttribute(pkcs11.CKA_CLASS, pkcs11.CKO_CERTIFICATE),
		}); err != nil {
			p.CloseSession(session)
			continue
		}

		objs, _, err := p.FindObjects(session, 100)
		if err != nil {
			p.FindObjectsFinal(session)
			p.CloseSession(session)
			continue
		}
		p.FindObjectsFinal(session)

		for _, obj := range objs {
			attrs, err := p.GetAttributeValue(session, obj, []*pkcs11.Attribute{
				pkcs11.NewAttribute(pkcs11.CKA_VALUE, nil),
				pkcs11.NewAttribute(pkcs11.CKA_LABEL, nil),
			})
			if err != nil {
				continue
			}

			var certDER []byte
			var labelBytes []byte

			for _, attr := range attrs {
				switch attr.Type {
				case pkcs11.CKA_VALUE:
					certDER = attr.Value
				case pkcs11.CKA_LABEL:
					labelBytes = attr.Value
				}
			}

			if len(certDER) == 0 {
				continue
			}

			cert, err := x509.ParseCertificate(certDER)
			if err != nil {
				continue
			}

			if certutil.IsCertificateValidForSigning(cert) {
				label := strings.TrimRight(string(labelBytes), "\x00")

				c := certutil.ConvertX509Certificate(cert, "pkcs11", label)
				c.PKCS11Module = modulePath
				c.PKCS11URL = fmt.Sprintf("pkcs11:token=%s;object=%s",
					strings.TrimSpace(tokenInfo.Label), label)

				// PKCS#11 tokens usually require a PIN
				c.RequiresPin = true
				c.PinOptional = false

				certs = append(certs, c)
			}
		}

		p.CloseSession(session)
	}

	return certs, nil
}
